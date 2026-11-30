package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/releases"
)

func (s *Server) enrichRelease(ctx context.Context, r releases.Record) releases.Record {
	job := releaseExecutionJob(r)
	if r.Number < 1 || job == "" || !s.jenkins.Enabled() {
		return r
	}
	r.JenkinsURL = strings.TrimRight(s.jenkins.JobURL(job), "/") + fmt.Sprintf("/%d/", r.Number)
	if r.Branch == "" {
		if detail, err := s.jenkins.Details(ctx, job, r.Number); err == nil {
			r.Parameters = detail.Parameters
			r.Branch = jenkins.Branch(detail.Parameters)
		}
	}
	return r
}

func releaseExecutionJob(r releases.Record) string {
	if r.ExecutionJob != "" {
		return normalizeJobPath(r.ExecutionJob)
	}
	return normalizeJobPath(r.Job)
}

func (s *Server) handleReleaseContext(c *gin.Context) {
	s = s.forRequest(c)
	job, ns := normalizeJobPath(c.Query("job")), c.Query("ns")
	if job == "" || !s.allowedJob(job) {
		Fail(c, 404, "发布任务不存在或无权访问")
		return
	}
	if ns != "" {
		found := false
		for _, target := range s.linkedTargets(job) {
			if target.Namespace == ns {
				found = true
			}
		}
		if !found {
			Fail(c, 404, "任务未关联所选环境")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	if s.releases != nil {
		for _, r := range s.releases.List() {
			if r.Job == job && r.Mode == "deploy" && (ns == "" || r.Namespace == ns) && s.allowedRelease(r) {
				row := s.enrichRelease(ctx, r)
				if row.Branch != "" {
					s.OK(c, gin.H{"parameters": branchParameters(row.Parameters, row.Branch), "branch": row.Branch, "actor": row.Actor, "createdAt": row.CreatedAt, "number": row.Number, "source": "platform"})
					return
				}
			}
		}
	}
	detail, err := s.jenkins.Details(ctx, job, 0)
	if err == nil && (ns == "" || detail.Parameters["TEST_ENV"] == "" && detail.Parameters["TARGET_ENV"] == "" || detail.Parameters["TEST_ENV"] == ns || detail.Parameters["TARGET_ENV"] == ns) {
		s.OK(c, gin.H{"parameters": branchParameters(detail.Parameters, jenkins.Branch(detail.Parameters)), "branch": jenkins.Branch(detail.Parameters), "actor": detail.Actor, "number": detail.Number, "createdAt": time.UnixMilli(detail.Timestamp), "source": "jenkins"})
		return
	}
	s.OK(c, gin.H{"parameters": map[string]string{}, "source": "defaults"})
}
func branchParameters(values map[string]string, branch string) map[string]string {
	out := map[string]string{}
	for _, key := range []string{"GIT_BRANCH", "BRANCH", "SECONDARY_BRANCH"} {
		if value := values[key]; value != "" {
			out[key] = value
		}
	}
	if branch != "" && out["GIT_BRANCH"] == "" && out["BRANCH"] == "" {
		out["GIT_BRANCH"] = branch
	}
	return out
}
func (s *Server) serveConsole(c *gin.Context, job string, number int64) {
	start, err := strconv.ParseInt(c.DefaultQuery("start", "0"), 10, 64)
	if err != nil || start < 0 || start > 64<<20 {
		Fail(c, 400, "日志读取偏移无效；超大日志请在 Jenkins 中查看")
		return
	}
	if number < 1 {
		s.OK(c, gin.H{"text": "", "start": start, "next": start, "more": false, "waiting": true})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	out, err := s.jenkins.Console(ctx, job, number, start)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	out.Text = redactAutomationString(out.Text)
	s.OK(c, out)
}
func (s *Server) handleReleaseConsole(c *gin.Context) {
	s = s.forRequest(c)
	if s.releases == nil {
		Fail(c, 503, "发布历史未初始化")
		return
	}
	r, ok := s.releases.Get(c.Param("id"))
	if !ok || !s.allowedRelease(r) {
		Fail(c, 404, "发布记录不存在或无权访问")
		return
	}
	s.serveConsole(c, releaseExecutionJob(r), r.Number)
}
func (s *Server) handleTaskConsole(c *gin.Context) {
	s = s.forRequest(c)
	j, ok := s.jobs.Get(c.Param("id"))
	if !ok || !s.allowedTask(j) || (j.Type != "application-create" && j.Type != "application-config") {
		Fail(c, 404, "任务不存在或没有 Jenkins 日志")
		return
	}
	job, _ := j.Params["jenkinsJob"].(string)
	if job == "" {
		Fail(c, 404, "任务未关联 Jenkins")
		return
	}
	number, _ := strconv.ParseInt(strings.TrimSuffix(fmt.Sprint(j.Params["number"]), ".0"), 10, 64)
	s.serveConsole(c, job, number)
}
