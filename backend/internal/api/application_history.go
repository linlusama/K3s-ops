package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
	"k8s.io/apimachinery/pkg/util/validation"
)

const applicationHistoryLimit = 100

type applicationPipelineHistory struct {
	State string `json:"state"`
	Job   string `json:"job,omitempty"`
	URL   string `json:"url,omitempty"`
}

type applicationHistoryJob struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Actor     string         `json:"actor"`
	State     jobstore.State `json:"state"`
	CreatedAt time.Time      `json:"createdAt"`
}

type applicationHistory struct {
	Releases     []releases.Record          `json:"releases"`
	Builds       []jenkins.BuildDetails     `json:"builds"`
	Jobs         []applicationHistoryJob    `json:"jobs"`
	Pipeline     applicationPipelineHistory `json:"pipeline"`
	ShowReleases bool                       `json:"showReleases"`
	ShowJobs     bool                       `json:"showJobs"`
	Limited      bool                       `json:"limited"`
}

func (s *Server) applicationHistoryTarget(c *gin.Context) (catalog.Entry, bool) {
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 ||
		kind != "deployment" && kind != "statefulset" && kind != "daemonset" {
		Fail(c, http.StatusBadRequest, "应用标识无效")
		return catalog.Entry{}, false
	}
	return s.cat.Lookup(ns, kind, name), true
}

func (s *Server) historyRoot() *Server {
	if s.scope != nil {
		return s.scope.root
	}
	return s
}

func (s *Server) historyAllowsApp(grant *auth.DataScope, app catalog.Entry) bool {
	return grant.AllowsApplication(app.Namespace, s.business(app.Namespace, app.Kind, app.Name), s.applicationType(app.Namespace, app.Kind, app.Name))
}

func (s *Server) applicationHistoryPipeline(app catalog.Entry, grant *auth.DataScope) (applicationPipelineHistory, []catalog.Entry) {
	job := normalizeJobPath(app.JenkinsJob)
	if job == "" {
		return applicationPipelineHistory{State: "unlinked"}, nil
	}
	root := s.historyRoot()
	targets := root.linkedTargets(job)
	for _, target := range targets {
		if !root.historyAllowsApp(grant, target) {
			return applicationPipelineHistory{State: "restricted"}, nil
		}
	}
	if !s.allowedJob(job) {
		return applicationPipelineHistory{State: "restricted"}, nil
	}
	if !s.jenkins.Enabled() {
		return applicationPipelineHistory{State: "unavailable", Job: job}, nil
	}
	pipeline := applicationPipelineHistory{State: "ready", Job: job, URL: s.jenkins.JobURL(job)}
	sameNamespace := 0
	for _, target := range targets {
		if target.Namespace == app.Namespace {
			sameNamespace++
		}
	}
	if sameNamespace > 1 {
		pipeline.State = "shared"
	}
	return pipeline, targets
}

// A shared Jenkins job needs an explicit environment and a unique application
// in that environment. A build with contradictory parameters has no safe match.
func historyBuildMatches(build jenkins.BuildDetails, app catalog.Entry, targets []catalog.Entry) bool {
	if build.CheckOnly {
		return false
	}
	test, target := build.Parameters["TEST_ENV"], build.Parameters["TARGET_ENV"]
	if test != "" && test != app.Namespace || target != "" && target != app.Namespace {
		return false
	}
	var matched catalog.Entry
	for _, entry := range targets {
		if (test != "" || target != "") && entry.Namespace != app.Namespace {
			continue
		}
		if matched.Name != "" {
			return false
		}
		matched = entry
	}
	return matched.Namespace == app.Namespace && matched.Kind == app.Kind && matched.Name == app.Name
}

func historyReleaseMatches(record releases.Record, app catalog.Entry, boundKinds map[string]string) bool {
	matches := record.Namespace == app.Namespace && record.App == app.Name
	for _, targets := range [][]releases.Target{record.Before, record.After} {
		for _, target := range targets {
			if target.Namespace == app.Namespace && target.Name == app.Name {
				if target.UID != "" {
					// Runtime snapshots in the release store refer to Deployments.
					return app.Kind == "deployment"
				}
				matches = true
			}
		}
	}
	if !matches {
		return false
	}
	if kind, ok := boundKinds[normalizeJobPath(record.Job)]; ok && record.WorkloadImage == "" && record.Mode != "rollback" {
		return kind == app.Kind
	}
	return app.Kind == "deployment"
}

func (s *Server) populateApplicationReleases(ctx context.Context, app catalog.Entry, grant *auth.DataScope, history *applicationHistory) {
	pipeline, targets := s.applicationHistoryPipeline(app, grant)
	history.Pipeline = pipeline
	known := map[int64]int{}
	if s.releases != nil {
		root := s.historyRoot()
		releaseView := *s
		if grant.Restricted() {
			releaseView.scope = root.newRequestScope(grant)
		}
		boundKinds := map[string]string{}
		for _, entry := range root.cat.List() {
			if entry.Namespace != app.Namespace || entry.Name != app.Name || entry.JenkinsJob == "" {
				continue
			}
			job := normalizeJobPath(entry.JenkinsJob)
			if kind, ok := boundKinds[job]; ok && kind != entry.Kind {
				boundKinds[job] = ""
			} else {
				boundKinds[job] = entry.Kind
			}
		}
		for _, record := range s.releases.List() {
			if !historyReleaseMatches(record, app, boundKinds) || !releaseView.allowedRelease(record) {
				continue
			}
			if len(history.Releases) == applicationHistoryLimit {
				history.Limited = true
				break
			}
			if record.Number > 0 && pipeline.Job != "" && releaseExecutionJob(record) == pipeline.Job {
				known[record.Number] = len(history.Releases)
			}
			history.Releases = append(history.Releases, record)
		}
	}
	if pipeline.State != "ready" {
		return
	}
	builds, err := s.jenkins.BuildHistory(ctx, pipeline.Job, applicationHistoryLimit)
	if err != nil {
		history.Pipeline.State = "unavailable"
		return
	}
	history.Limited = history.Limited || len(builds) == applicationHistoryLimit
	for _, build := range builds {
		if !historyBuildMatches(build, app, targets) {
			continue
		}
		if i, exists := known[build.Number]; exists {
			record := &history.Releases[i]
			if record.Branch == "" {
				record.Branch = jenkins.Branch(build.Parameters)
			}
			continue
		}
		history.Builds = append(history.Builds, build)
	}
}

func (s *Server) handleApplicationHistory(c *gin.Context) {
	s = s.forRequest(c)
	app, ok := s.applicationHistoryTarget(c)
	if !ok {
		return
	}
	user, root := actor(c), s.historyRoot()
	jenkinsGrant := s.auth.ScopeForAccess(user, []string{"applications"}, "jenkins.read")
	opsGrant := s.auth.ScopeForAccess(user, []string{"operations"})
	history := applicationHistory{
		Releases: []releases.Record{}, Builds: []jenkins.BuildDetails{}, Jobs: []applicationHistoryJob{},
		ShowReleases: s.auth.Can(user, "jenkins.read") && root.historyAllowsApp(jenkinsGrant, app),
		ShowJobs:     s.auth.Can(user, "page.operations") && root.historyAllowsApp(opsGrant, app),
	}
	if !history.ShowReleases && !history.ShowJobs {
		Fail(c, http.StatusForbidden, "当前应用的变更记录需要发布或任务查看权限")
		return
	}
	if history.ShowJobs {
		jobView := *s
		if opsGrant.Restricted() {
			jobView.scope = root.newRequestScope(opsGrant)
		}
		jobs, _ := s.jobs.ScopedList(applicationHistoryLimit+1, func(job *jobstore.Job) bool {
			kind, name := splitTarget(job.Target)
			renamed, _ := job.Params["newName"].(string)
			return job.Namespace == app.Namespace && kind == app.Kind &&
				(name == app.Name || job.Type == "application-migrate" && renamed == app.Name) && s.allowedTask(job) && jobView.allowedTask(job)
		})
		history.Limited = len(jobs) > applicationHistoryLimit
		for _, job := range jobs[:min(len(jobs), applicationHistoryLimit)] {
			history.Jobs = append(history.Jobs, applicationHistoryJob{job.ID, job.Type, job.Actor, job.State, job.CreatedAt})
		}
	}
	if history.ShowReleases {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		s.populateApplicationReleases(ctx, app, jenkinsGrant, &history)
	}
	s.OK(c, history)
}

func (s *Server) handleApplicationBuildConsole(c *gin.Context) {
	s = s.forRequest(c)
	app, ok := s.applicationHistoryTarget(c)
	if !ok {
		return
	}
	number, err := strconv.ParseInt(c.Param("number"), 10, 64)
	if err != nil || number < 1 {
		Fail(c, http.StatusBadRequest, "构建编号无效")
		return
	}
	grant := s.auth.ScopeForAccess(actor(c), []string{"applications"}, "jenkins.read")
	pipeline, targets := s.applicationHistoryPipeline(app, grant)
	if pipeline.State != "ready" || !s.historyRoot().historyAllowsApp(grant, app) {
		Fail(c, http.StatusNotFound, "此应用暂无可查看的 Jenkins 构建")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	build, err := s.jenkins.Details(ctx, pipeline.Job, number)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "无法读取 Jenkins 构建，请重试")
		return
	}
	if !historyBuildMatches(*build, app, targets) {
		Fail(c, http.StatusNotFound, "构建未关联此应用环境")
		return
	}
	s.serveConsole(c, pipeline.Job, number)
}
