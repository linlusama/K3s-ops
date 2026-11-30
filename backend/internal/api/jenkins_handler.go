package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jenkins"
)

// ---------- Jenkins 集成（§5.3：Job 状态展示 + 受控触发） ----------

// handleJenkinsStatus GET /clusters/{cid}/jenkins/status
func (s *Server) handleJenkinsStatus(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, gin.H{
		"enabled": s.jenkins.Enabled(),
		"url":     s.cfg.JenkinsURL,
	})
}

// handleJenkinsJobs GET /clusters/{cid}/jenkins/jobs —— 只同步名称含 K8S 的发布 Job。
func (s *Server) handleJenkinsJobs(c *gin.Context) {
	s = s.forRequest(c)
	jobs, err := s.jenkins.Jobs(true)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	out := make([]gin.H, 0, len(jobs))
	for _, j := range jobs {
		if !s.allowedJob(j.FullName) {
			continue
		}
		out = append(out, gin.H{
			"name": j.FullName, "url": j.URL,
			"status": j.StatusText(), "color": j.Color,
			"lastBuild": j.LastBuild,
		})
	}
	s.OK(c, out)
}

type jenkinsTriggerReq struct {
	RequestID string            `json:"requestId"`
	Job       string            `json:"job" binding:"required"` // SHOPAPP/TEST-XXX
	Params    map[string]string `json:"params,omitempty"`       // 构建参数（TARGET_ENV/IMAGE_VERSION…）
	Reason    string            `json:"reason,omitempty"`       // 发布说明（审计）
}

// handleJenkinsTrigger POST /clusters/{cid}/jenkins/trigger —— 触发发布（审计）。
func (s *Server) handleJenkinsTrigger(c *gin.Context) {
	s = s.forRequest(c)
	var req jenkinsTriggerReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "job 必填（Job 完整路径）")
		return
	}
	if !s.authorizeApplicationJob(c.Request.Context(), actor(c), req.Job, "jenkins.trigger") {
		Fail(c, 403, "当前账号没有此环境、业务或应用类型的发布权限")
		return
	}
	if s.deployment != nil {
		s.deployment.mu.Lock()
		defer s.deployment.mu.Unlock()
		for _, active := range s.jobs.List(10000) {
			if !active.State.Terminal() && active.Params["jenkinsJob"] == normalizeJobPath(req.Job) {
				Fail(c, 409, "此应用有进行中的配置或发布任务，请等待完成后再发布")
				return
			}
		}
	}
	if s.releases != nil {
		s.beginTrackedRelease(c, req)
		return
	}
	full := normalizeJobPath(req.Job)
	if full == "" {
		Fail(c, http.StatusBadRequest, "Job 路径无效")
		return
	}
	var queueURL string
	var err error
	if len(req.Params) > 0 {
		queueURL, err = s.jenkins.TriggerWithParams(full, req.Params)
	} else {
		queueURL, err = s.jenkins.Trigger(full)
	}
	if err != nil {
		s.audit.Record(audit.Entry{Actor: actor(c), Action: "jenkins.trigger", Target: full, Result: "failed", SourceIP: audit.ClientIP(c.Request)})
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	s.audit.Record(audit.Entry{
		Actor: actor(c), Action: "jenkins.trigger", Target: full,
		Summary: fmt.Sprintf("提交 Jenkins 发布（%d 项参数，参数值已省略）", len(req.Params)), Result: "ok",
		SourceIP: audit.ClientIP(c.Request),
	})
	s.OK(c, gin.H{"queued": true, "queueUrl": queueURL})
}

// handleJenkinsParams GET /clusters/{cid}/jenkins/params?job=FULL/NAME —— 发布参数定义。
func (s *Server) handleJenkinsParams(c *gin.Context) {
	s = s.forRequest(c)
	job := normalizeJobPath(c.Query("job"))
	if job == "" {
		Fail(c, http.StatusBadRequest, "job 必填")
		return
	}
	params, err := s.jenkins.Params(job)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	visible := []jenkins.ParamDef{}
	for _, p := range params {
		if strings.HasPrefix(p.Name, "OPS_MCP_") || p.Name == "EXPECTED_COMMIT_SHA" {
			continue
		}
		visible = append(visible, p)
	}
	params = visible
	if s.scope != nil {
		targets := s.scope.root.linkedTargets(job)
		allowed := map[string]bool{}
		for _, t := range targets {
			allowed[t.Namespace] = true
		}
		for i := range params {
			p := &params[i]
			key := strings.ToUpper(p.Name)
			if strings.Contains(key, "NAMESPACE") || strings.Contains(key, "ENV") {
				choices := []string{}
				for _, v := range p.Choices {
					if allowed[v] {
						choices = append(choices, v)
					}
				}
				if len(p.Choices) > 0 {
					p.Choices = choices
				}
				if !allowed[p.DefaultValue] {
					p.DefaultValue = ""
					if len(choices) > 0 {
						p.DefaultValue = choices[0]
					}
				}
			}
		}
	}
	s.OK(c, gin.H{"job": job, "params": params})
}

// handleJenkinsReleaseStatus GET /clusters/{cid}/jenkins/release-status?job=&queue=&number=
// 发布跟踪统一端点：排队中（queue）→ 构建中/终态（number）。
func (s *Server) handleJenkinsReleaseStatus(c *gin.Context) {
	s = s.forRequest(c)
	job := normalizeJobPath(c.Query("job"))
	queue := c.Query("queue")
	number := int64(parseIntSafe(c.Query("number")))
	if job == "" {
		Fail(c, http.StatusBadRequest, "job 必填")
		return
	}
	out := gin.H{"job": job, "phase": "unknown", "detail": "缺少队列地址或构建编号，无法定位本次发布"}
	var build *jenkins.BuildInfo
	// 阶段1：排队
	if number == 0 && queue != "" {
		queueID, parseErr := s.jenkins.QueueID(queue)
		if parseErr != nil {
			Fail(c, http.StatusBadRequest, "%s", parseErr.Error())
			return
		}
		blocked, why, n, err := s.jenkins.QueueItem(queue)
		if err == nil {
			if why == "已取消" {
				out["phase"] = "aborted"
				out["detail"] = "排队项被取消"
				s.OK(c, out)
				return
			}
			if n > 0 {
				number = n // 进入构建阶段，继续查构建
			} else {
				out["phase"] = "queued"
				out["detail"] = why
				if blocked {
					out["detail"] = "被阻塞：" + why
				}
				out["number"] = 0
				s.OK(c, out)
				return
			}
		} else {
			// Queue records expire independently of build history.
			var historyErr error
			build, historyErr = s.jenkins.BuildByQueueID(job, queueID)
			if build != nil {
				number = build.Number
			} else if historyErr != nil {
				out["detail"] = "暂时无法同步 Jenkins 构建状态：" + historyErr.Error()
			} else {
				out["detail"] = "队列记录已不可用，尚未在构建历史中找到对应队列；将继续自动核对"
			}
		}
	}
	// 阶段2：构建
	if number > 0 {
		// Preserve the resolved number across transient build API failures.
		out["number"] = number
		var err error
		if build == nil {
			build, err = s.jenkins.Build(job, number)
		}
		if err == nil && build != nil {
			out["duration"] = build.Duration
			switch {
			case build.Building:
				out["phase"] = "building"
				out["detail"] = "构建中"
			case build.Result == "SUCCESS":
				out["phase"] = "success"
				out["detail"] = "构建成功，运行状态请在业务应用中核对"
			case build.Result == "ABORTED":
				out["phase"] = "aborted"
				out["detail"] = "被中止"
			case build.Result == "FAILURE" || build.Result == "UNSTABLE" || build.Result == "NOT_BUILT":
				out["phase"] = "failure"
				out["detail"] = "结果：" + build.Result
			default:
				out["detail"] = "Jenkins 尚未返回构建结果，将继续自动核对"
			}
			s.OK(c, out)
			return
		}
		out["detail"] = fmt.Sprintf("已定位构建 #%d，暂时无法读取结果，将继续自动核对", number)
	}
	s.OK(c, out)
}

// normalizeJobPath: "SHOPAPP/job/TEST-XXX" 或 "SHOPAPP/TEST-XXX" → "SHOPAPP/TEST-XXX"。
func normalizeJobPath(p string) string {
	parts := splitAndClean(p)
	var out []string
	for _, x := range parts {
		if x == "job" || x == "" {
			continue
		}
		out = append(out, x)
	}
	if len(out) == 0 {
		return ""
	}
	full := ""
	for i, x := range out {
		if i > 0 {
			full += "/"
		}
		full += x
	}
	return full
}

func splitAndClean(p string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			if i > start {
				out = append(out, p[start:i])
			}
			start = i + 1
		}
	}
	return out
}

func shortURL(u string) string {
	if len(u) > 60 {
		return "…" + u[len(u)-50:]
	}
	return u
}

// ---------- 审批 API（§8.1） ----------

type approveReq struct {
	Reason string `json:"reason"`
}

// handleJobApprove POST /jobs/{id}/approve —— 双人审批：审批人必须 ≠ 发起人。
func (s *Server) handleJobApprove(c *gin.Context) {
	s = s.forRequest(c)
	if err := s.exec.Approve(c.Param("id"), actor(c)); err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"approved": true})
}

// handleJobReject POST /jobs/{id}/reject
func (s *Server) handleJobReject(c *gin.Context) {
	s = s.forRequest(c)
	var req approveReq
	_ = c.ShouldBindJSON(&req)
	if err := s.exec.Reject(c.Param("id"), actor(c), req.Reason); err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"rejected": true})
}

var _ = jenkins.Client{}
