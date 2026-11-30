package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jenkins"
	docs "k3s-ops/backend/internal/releaserecords"
)

var recordBusiness = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
var recordNamespace = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func jobBusinessID(job string) string {
	return map[string]string{"common": "common", "public": "common", "groupaccount": "common", "courseapp": "cyan", "shopapp": "gold", "portalapp": "orange", "supportapp": "red", "educhain": "educhain", "cui": "cui", "learningcenter": "learning", "demo": "study", "distribution": "distribution", "python": "python"}[strings.ToLower(strings.Split(job, "/")[0])]
}
func (s *Server) recordJobAllowed(job, business, namespace string) bool {
	job = normalizeJobPath(job)
	if job == "" {
		return true
	}
	if s.scope == nil {
		return true
	}
	targets := s.scope.root.linkedTargets(job)
	if len(targets) > 0 {
		if !s.allowedJob(job) {
			return false
		}
		for _, target := range targets {
			if namespace != "" && target.Namespace != namespace {
				continue
			}
			if s.scope.root.business(target.Namespace, target.Kind, target.Name) == business {
				return true
			}
		}
		return false
	}
	return jobBusinessID(job) == business && s.scope.grant.AllowsBusiness(business)
}
func (s *Server) recordAllowed(business, deploymentType, namespace string, projects []docs.Project) bool {
	if s.scope == nil {
		return true
	}
	if !s.scope.grant.AllowsBusiness(business) || deploymentType == "kubernetes" && !s.scope.grant.Allows(namespace, business) {
		return false
	}
	for _, p := range projects {
		if p.ReleaseID != "" && s.releases != nil {
			r, ok := s.releases.Get(p.ReleaseID)
			if ok && s.allowedRelease(r) && r.Number == p.BuildNumber && (r.Job == p.JenkinsJob || r.ExecutionJob == p.JenkinsJob) {
				continue
			}
		}
		if !s.recordJobAllowed(p.JenkinsJob, business, namespace) {
			return false
		}
	}
	return true
}
func (s *Server) requireRecord(c *gin.Context) (docs.Record, bool) {
	if s.releaseRecords == nil {
		Fail(c, 503, "发布单服务尚未初始化")
		return docs.Record{}, false
	}
	row, err := s.releaseRecords.Get(c.Param("id"))
	if err != nil || !s.recordAllowed(row.Business, row.DeploymentType, row.Namespace, row.Projects) {
		Fail(c, 404, "发布单不存在或无权访问")
		return docs.Record{}, false
	}
	return row, true
}
func (s *Server) handleReleaseRecords(c *gin.Context) {
	s = s.forRequest(c)
	if s.releaseRecords == nil {
		Fail(c, 503, "发布单服务尚未初始化")
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 100000 {
		Fail(c, 400, "页码无效")
		return
	}
	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	business, environment, kind, status := c.Query("business"), c.Query("environment"), c.Query("deploymentType"), c.Query("status")
	rows := []docs.Summary{}
	for _, r := range s.releaseRecords.List() {
		if !s.recordAllowed(r.Business, r.DeploymentType, r.Namespace, r.Projects) || business != "" && r.Business != business || environment != "" && r.Environment != environment || kind != "" && r.DeploymentType != kind || status != "" && r.Status != status {
			continue
		}
		search := r.Title + " " + r.Operator + " " + r.Environment + " " + r.Server
		for _, p := range r.Projects {
			search += " " + p.Name + " " + p.Branch + " " + p.JenkinsJob
		}
		if query != "" && !strings.Contains(strings.ToLower(search), query) {
			continue
		}
		rows = append(rows, r)
	}
	total := len(rows)
	start := (page - 1) * 20
	if start > total {
		start = total
	}
	end := start + 20
	if end > total {
		end = total
	}
	s.OK(c, gin.H{"items": rows[start:end], "total": total, "page": page, "pageSize": 20})
}
func (s *Server) handleReleaseRecord(c *gin.Context) {
	s = s.forRequest(c)
	row, ok := s.requireRecord(c)
	if !ok {
		return
	}
	s.OK(c, row)
}
func (s *Server) normalizeRecord(c *gin.Context, content *docs.Content, old *docs.Record) error {
	content.Title = strings.TrimSpace(content.Title)
	content.Business = strings.TrimSpace(content.Business)
	content.Environment = strings.TrimSpace(content.Environment)
	content.Namespace = strings.TrimSpace(content.Namespace)
	content.Operator = strings.TrimSpace(content.Operator)
	if content.Operator == "" {
		content.Operator = actor(c)
	}
	if len(content.Title) < 2 || len(content.Title) > 200 || !recordBusiness.MatchString(content.Business) || content.Environment == "" || len(content.Environment) > 80 || len(content.Operator) > 100 || len(content.Server) > 300 || len(content.Summary) > 12000 || len(content.RollbackPlan) > 12000 || len(content.Verification) > 12000 {
		return fmt.Errorf("请填写有效的发布标题、业务、环境和发布人，变更说明需在 12000 字节以内")
	}
	if content.DeploymentType != "kubernetes" && content.DeploymentType != "docker" && content.DeploymentType != "other" {
		return fmt.Errorf("请选择部署方式")
	}
	if content.DeploymentType == "kubernetes" {
		if !recordNamespace.MatchString(content.Namespace) {
			return fmt.Errorf("K8s 发布请填写名称空间")
		}
	} else {
		content.Namespace = ""
	}
	if content.Status == "" {
		content.Status = "planned"
	}
	if !map[string]bool{"draft": true, "planned": true, "published": true, "failed": true, "rolled_back": true, "cancelled": true}[content.Status] {
		return fmt.Errorf("发布结果无效")
	}
	if content.PublishedAt != "" {
		if _, err := time.Parse(time.RFC3339, content.PublishedAt); err != nil {
			return fmt.Errorf("发布时间格式无效")
		}
	}
	if len(content.Projects) < 1 || len(content.Projects) > 20 || len(content.Configs) > 40 || len(content.SQL) > 20 {
		return fmt.Errorf("每张单记录 1–20 个项目、最多 40 项配置与 20 份 SQL")
	}
	for i := range content.Projects {
		p := &content.Projects[i]
		p.Name = strings.TrimSpace(p.Name)
		p.Branch = strings.TrimSpace(p.Branch)
		p.JenkinsJob = normalizeJobPath(p.JenkinsJob)
		p.Build = nil
		p.SyncError = ""
		if p.Source == "" {
			p.Source = "git"
		}
		if p.Source != "git" && p.Source != "image" && p.Source != "config" {
			return fmt.Errorf("项目发布来源无效")
		}
		if (p.Name == "" && content.Status != "draft") || len(p.Name) > 200 || len(p.Branch) > 512 || p.Source == "git" && p.Branch == "" && content.Status != "draft" || len(p.Image) > 1000 || len(p.Commit) > 100 || len(p.JenkinsJob) > 512 || p.BuildNumber < 0 || p.BuildNumber > 1000000000 || strings.ContainsAny(p.JenkinsJob+p.Branch, "\x00\r\n") {
			return fmt.Errorf("项目名称、分支或构建信息无效；源码发布必须填写分支")
		}
		if p.ReleaseID == "" && !s.recordJobAllowed(p.JenkinsJob, content.Business, content.Namespace) {
			return fmt.Errorf("关联的 Jenkins 任务不在当前业务或名称空间授权范围")
		}
		if p.ReleaseID != "" {
			if s.releases == nil {
				return fmt.Errorf("平台发布历史暂不可用")
			}
			r, ok := s.releases.Get(p.ReleaseID)
			if !ok || !s.allowedRelease(r) || p.JenkinsJob != r.Job && p.JenkinsJob != r.ExecutionJob || p.BuildNumber != r.Number {
				return fmt.Errorf("所关联的平台发布记录无效")
			}
		}
		if old != nil {
			for _, before := range old.Projects {
				if p.JenkinsJob != "" && before.JenkinsJob == p.JenkinsJob && before.BuildNumber == p.BuildNumber && before.ReleaseID == p.ReleaseID {
					p.Build = before.Build
					p.SyncError = before.SyncError
					break
				}
			}
		}

	}
	for _, v := range content.Configs {
		if content.Status != "draft" && (strings.TrimSpace(v.Target) == "" || strings.TrimSpace(v.Summary) == "") || len(v.Kind) > 80 || len(v.Target) > 1000 || len(v.Summary) > 12000 || len(v.Result) > 4000 {
			return fmt.Errorf("配置变更请填写配置位置和变更摘要，不要粘贴敏感凭据")
		}
	}
	totalSQL := 0
	for i := range content.SQL {
		v := &content.SQL[i]
		totalSQL += len(v.Content) + len(v.Rollback)
		if content.Status != "draft" && (strings.TrimSpace(v.Database) == "" || strings.TrimSpace(v.Content) == "") || len(v.Database) > 200 || len(v.Result) > 4000 || len(v.Operator) > 100 {
			return fmt.Errorf("SQL 变更请填写目标数据库和 SQL 内容")
		}
		if totalSQL > 256<<10 {
			return fmt.Errorf("SQL 原文与回滚 SQL 合计最多 256 KiB，请拆分发布单")
		}
		if v.Dialect == "" {
			v.Dialect = "mysql"
		}
		if v.Execution == "" {
			v.Execution = "not_recorded"
		}
		if !map[string]bool{"not_recorded": true, "pending": true, "executed": true, "failed": true}[v.Execution] {
			return fmt.Errorf("SQL 执行记录状态无效")
		}
		if v.ExecutedAt != "" {
			if _, err := time.Parse(time.RFC3339, v.ExecutedAt); err != nil {
				return fmt.Errorf("SQL 执行时间格式无效")
			}
		}
		v.Audit = docs.AuditSQL(v.Content, v.Dialect)
	}
	if !s.recordAllowed(content.Business, content.DeploymentType, content.Namespace, content.Projects) {
		return fmt.Errorf("发布单不在当前业务或名称空间授权范围内")
	}
	return nil
}
func (s *Server) handleSaveReleaseRecord(c *gin.Context) {
	s = s.forRequest(c)
	if s.releaseRecords == nil {
		Fail(c, 503, "发布单服务尚未初始化")
		return
	}
	var input struct {
		docs.Content
		Version   int    `json:"version"`
		RequestID string `json:"requestId"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if c.ShouldBindJSON(&input) != nil {
		Fail(c, 400, "发布单内容无效或超过 1 MiB")
		return
	}
	var old *docs.Record
	if c.Param("id") != "" {
		r, ok := s.requireRecord(c)
		if !ok {
			return
		}
		old = &r
	}
	if !s.recordAllowed(input.Business, input.DeploymentType, input.Namespace, nil) {
		Fail(c, 403, "发布单不在当前业务或名称空间授权范围内")
		return
	}
	if err := s.normalizeRecord(c, &input.Content, old); err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	var row docs.Record
	var err error
	if old == nil {
		if !requestIDRE.MatchString(input.RequestID) {
			Fail(c, 400, "请求编号无效，请重试")
			return
		}
		row, err = s.releaseRecords.Create(input.Content, actor(c), input.RequestID)
	} else {
		row, err = s.releaseRecords.Update(old.ID, input.Version, input.Content, actor(c))
	}
	if errors.Is(err, docs.ErrConflict) {
		Fail(c, 409, "%s", err)
		return
	}
	if err != nil {
		Fail(c, 500, "发布单保存失败，原记录保持不变")
		return
	}
	action := "release-record.create"
	if old != nil {
		action = "release-record.update"
	}
	if s.audit != nil {
		s.audit.Record(audit.Entry{Actor: actor(c), Action: action, Namespace: row.Namespace, Target: row.ID, Summary: fmt.Sprintf("业务=%s；项目=%d；配置=%d；SQL=%d；版本=%d", row.Business, len(row.Projects), len(row.Configs), len(row.SQL), row.Version), Result: "saved", SourceIP: audit.ClientIP(c.Request)})
	}
	s.OK(c, row)
}
func (s *Server) handleReleaseRecordVersion(c *gin.Context) {
	s = s.forRequest(c)
	_, ok := s.requireRecord(c)
	if !ok {
		return
	}
	version, err := strconv.Atoi(c.Param("version"))
	if err != nil || version < 1 {
		Fail(c, 400, "版本号无效")
		return
	}
	r, err := s.releaseRecords.Version(c.Param("id"), version)
	if err != nil || !s.recordAllowed(r.Business, r.DeploymentType, r.Namespace, r.Projects) {
		Fail(c, 404, "历史版本不存在或无权访问")
		return
	}
	s.OK(c, r)
}
func (s *Server) handleRecordSQLAudit(c *gin.Context) {
	var input struct {
		Content string `json:"content"`
		Dialect string `json:"dialect"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 300<<10)
	if c.ShouldBindJSON(&input) != nil || len(input.Content) > 256<<10 {
		Fail(c, 400, "SQL 内容最多 256 KiB")
		return
	}
	if input.Dialect == "" {
		input.Dialect = "mysql"
	}
	s.OK(c, docs.AuditSQL(input.Content, input.Dialect))
}
func (s *Server) handleRecordJobs(c *gin.Context) {
	s = s.forRequest(c)
	business, ns := c.Query("business"), c.Query("ns")
	if !recordBusiness.MatchString(business) || !s.recordAllowed(business, "kubernetes", ns, nil) && ns != "" || s.scope != nil && !s.scope.grant.AllowsBusiness(business) {
		Fail(c, 403, "业务或名称空间无权访问")
		return
	}
	rows, err := s.jenkins.Jobs(false)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	out := []jenkins.Job{}
	for _, row := range rows {
		if s.recordJobAllowed(row.FullName, business, ns) {
			row.Name = row.FullName
			out = append(out, row)
		}
	}
	s.OK(c, out)
}
func (s *Server) handleRecordBuild(c *gin.Context) {
	s = s.forRequest(c)
	business, ns, job := c.Query("business"), c.Query("ns"), normalizeJobPath(c.Query("job"))
	number, err := strconv.ParseInt(c.DefaultQuery("number", "0"), 10, 64)
	if err != nil || number < 0 || job == "" || !recordBusiness.MatchString(business) || !s.recordJobAllowed(job, business, ns) || s.scope != nil && (!s.scope.grant.AllowsBusiness(business) || ns != "" && !s.scope.grant.Allows(ns, business)) {
		Fail(c, 404, "构建不存在或无权访问")
		return
	}
	detail, err := s.jenkins.Details(c.Request.Context(), job, number)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	s.OK(c, detail)
}
func (s *Server) handleSyncReleaseRecord(c *gin.Context) {
	s = s.forRequest(c)
	row, ok := s.requireRecord(c)
	if !ok {
		return
	}
	var input struct {
		Version int `json:"version"`
	}
	if c.ShouldBindJSON(&input) != nil || input.Version != row.Version {
		Fail(c, 409, "发布单已变化，请刷新后同步")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for i := range row.Projects {
		p := &row.Projects[i]
		if p.JenkinsJob == "" || p.BuildNumber < 1 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				p.SyncError = "同步超时，请重试"
				return
			}
			defer func() { <-sem }()
			detail, err := s.jenkins.Details(ctx, p.JenkinsJob, p.BuildNumber)
			if err != nil {
				p.SyncError = err.Error()
				return
			}
			p.Build = &docs.BuildSnapshot{Number: detail.Number, Branch: jenkins.Branch(detail.Parameters), Actor: detail.Actor, Result: detail.Result, Building: detail.Building, Timestamp: detail.Timestamp, Duration: detail.Duration, URL: s.jenkins.JobURL(p.JenkinsJob) + fmt.Sprintf("%d/", detail.Number), SyncedAt: time.Now().UTC()}
			p.SyncError = ""
		}()
	}
	wg.Wait()
	updated, err := s.releaseRecords.Update(row.ID, row.Version, row.Content, actor(c))
	if errors.Is(err, docs.ErrConflict) {
		Fail(c, 409, "发布单在同步期间已变化，请重新加载")
		return
	}
	if err != nil {
		Fail(c, 500, "构建信息保存失败，请重试")
		return
	}
	if s.audit != nil {
		s.audit.Record(audit.Entry{Actor: actor(c), Action: "release-record.sync", Namespace: row.Namespace, Target: row.ID, Result: "saved", SourceIP: audit.ClientIP(c.Request)})
	}
	s.OK(c, updated)
}
func (s *Server) handleRecordConsole(c *gin.Context) {
	s = s.forRequest(c)
	row, ok := s.requireRecord(c)
	if !ok {
		return
	}
	index, err := strconv.Atoi(c.Param("project"))
	if err != nil || index < 0 || index >= len(row.Projects) {
		Fail(c, 404, "发布项目不存在")
		return
	}
	p := row.Projects[index]
	// requireRecord has already checked the exact persisted release/build binding,
	// including shared rollback jobs that have no independent business mapping.
	if p.JenkinsJob == "" {
		Fail(c, 404, "未关联构建或无权访问")
		return
	}
	s.serveConsole(c, p.JenkinsJob, p.BuildNumber)
}
