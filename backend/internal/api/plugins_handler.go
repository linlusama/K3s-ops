package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/middleware"
	"k3s-ops/backend/internal/nacos"
)

// ---------- P8：Nacos / 中间件 / Harbor / PromQL ----------

// handleNacosInstances GET /clusters/{cid}/nacos/instances
func (s *Server) handleNacosInstances(c *gin.Context) {
	s = s.forRequest(c)
	type row struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		URL     string `json:"url"`
		Console string `json:"console"`
	}
	out := make([]row, 0, len(s.nacos.Instances))
	for _, i := range s.nacos.Instances {
		out = append(out, row{ID: i.ID, Version: i.Version, URL: i.BaseURL, Console: i.Console})
	}
	s.OK(c, gin.H{"instances": out, "configured": len(out) > 0})
}

func (s *Server) nacosInst(c *gin.Context) (*nacos.Instance, bool) {
	inst, err := s.nacos.Get(c.Param("inst"))
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return nil, false
	}
	return inst, true
}

// handleNacosNamespaces GET /clusters/{cid}/nacos/{inst}/namespaces
func (s *Server) handleNacosNamespaces(c *gin.Context) {
	s = s.forRequest(c)
	inst, ok := s.nacosInst(c)
	if !ok {
		return
	}
	ns, err := inst.Namespaces()
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	if ns == nil {
		ns = []nacos.Namespace{}
	}
	s.OK(c, ns)
}

// handleNacosConfigs GET /clusters/{cid}/nacos/{inst}/configs?tenant=&page=
func (s *Server) handleNacosConfigs(c *gin.Context) {
	s = s.forRequest(c)
	inst, ok := s.nacosInst(c)
	if !ok {
		return
	}
	page := parseIntSafe(c.Query("page"))
	if page == 0 {
		page = 1
	}
	items, total, err := inst.ListConfigs(c.Query("tenant"), page, 100)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	if items == nil {
		items = []nacos.ConfigItem{}
	}
	s.OK(c, gin.H{"items": items, "total": total, "page": page})
}

// handleNacosConfig GET /clusters/{cid}/nacos/{inst}/config?tenant=&group=&dataId=
func (s *Server) handleNacosConfig(c *gin.Context) {
	s = s.forRequest(c)
	inst, ok := s.nacosInst(c)
	if !ok {
		return
	}
	content, err := inst.GetConfig(c.Query("tenant"), c.Query("group"), c.Query("dataId"))
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"dataId": c.Query("dataId"), "group": c.Query("group"), "tenant": c.Query("tenant"), "content": content})
}

type nacosPublishReq struct {
	Inst    string `json:"inst"`
	Tenant  string `json:"tenant"`
	Group   string `json:"group" binding:"required"`
	DataID  string `json:"dataId" binding:"required"`
	Content string `json:"content" binding:"required"`
	Type    string `json:"type"`
	Reason  string `json:"reason" binding:"required"`
	Create  bool   `json:"create"`
}

// handleNacosPublish POST /clusters/{cid}/nacos/publish —— 任务化发布（diff 前端对比，旧内容入快照可回滚）。
func (s *Server) handleNacosPublish(c *gin.Context) {
	s = s.forRequest(c)
	var req nacosPublishReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "inst/group/dataId/content/reason 必填")
		return
	}
	format := appdeploy.NacosConfigFormat(req.DataID, req.Type)
	if err := appdeploy.ValidateNacosConfigContent(req.Content, format); err != nil {
		Fail(c, http.StatusBadRequest, "%s", err)
		return
	}
	inst, err := s.nacos.Get(req.Inst)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	old, err := inst.GetConfig(req.Tenant, req.Group, req.DataID)
	existed := err == nil
	if req.Create && existed {
		Fail(c, http.StatusConflict, "同名 Data ID 与 Group 已存在，请打开现有配置编辑")
		return
	}
	if err != nil {
		var remote *nacos.HTTPError
		if !errors.As(err, &remote) || remote.StatusCode != 404 {
			Fail(c, http.StatusServiceUnavailable, "无法核对当前 Nacos 配置，请稍后重试")
			return
		}
		if !req.Create {
			Fail(c, http.StatusConflict, "配置已被删除，请重新创建")
			return
		}
	}
	if err == nil && strings.TrimSpace(old) == strings.TrimSpace(req.Content) {
		Fail(c, http.StatusConflict, "内容与当前配置一致，无需发布")
		return
	}
	if req.Type == "" {
		req.Type = "yaml"
	}
	job := &jobstore.Job{
		Type: "nacos-publish", Actor: actor(c), Namespace: req.Tenant,
		Target: fmt.Sprintf("nacos:%s/%s/%s", req.Inst, req.Group, req.DataID), Reason: req.Reason,
		Params:       map[string]any{"inst": req.Inst, "tenant": req.Tenant, "group": req.Group, "dataId": req.DataID, "type": req.Type},
		Stages:       []jobstore.Stage{{Name: "publish"}, {Name: "verify"}},
		PrevSnapshot: map[string]any{"content": old, "existed": existed},
	}
	job.ID = "nacos-" + time.Now().UTC().Format("20060102-150405") + "-" + randHexSrv()
	if err := s.jobs.Create(job); err != nil {
		Fail(c, http.StatusInternalServerError, "%s", err.Error())
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "nacos.publish", Target: job.Target,
		Summary: fmt.Sprintf("发布配置（旧 %d 字节 → 新 %d 字节，原因: %s）", len(old), len(req.Content), req.Reason),
		JobID:   job.ID, Result: "ok", SourceIP: audit.ClientIP(c.Request)})

	go func() {
		s.jobs.SetState(job.ID, jobstore.StateExecuting, "")
		s.jobs.StartStage(job.ID, "publish")
		if err := inst.Publish(req.Tenant, req.Group, req.DataID, req.Content, req.Type); err != nil {
			s.jobs.EndStage(job.ID, "publish", false, jobstore.StateFailedExecute, err.Error())
			s.jobs.SetState(job.ID, jobstore.StateFailedExecute, "发布失败: "+err.Error())
			return
		}
		s.jobs.EndStage(job.ID, "publish", true, "", "已发布")
		s.jobs.StartStage(job.ID, "verify")
		s.jobs.SetState(job.ID, jobstore.StateVerifying, "Nacos 已接收配置，正在等待读取到新内容")
		verified := false
		var readErr error
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			got, err := inst.GetConfig(req.Tenant, req.Group, req.DataID)
			readErr = err
			if err == nil && strings.TrimSpace(got) == strings.TrimSpace(req.Content) {
				verified = true
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !verified {
			detail := "读回不一致"
			if readErr != nil {
				detail = readErr.Error()
			}
			s.jobs.EndStage(job.ID, "verify", false, jobstore.StateFailedVerify, detail)
			s.jobs.SetState(job.ID, jobstore.StatePartial, "验证失败: "+detail)
			return
		}
		s.jobs.EndStage(job.ID, "verify", true, "", "读回一致")
		s.jobs.SetState(job.ID, jobstore.StateSucceeded, "Nacos 配置发布完成（回滚可用任务回滚）")
	}()
	s.OK(c, gin.H{"jobId": job.ID})
}

// handleNacosRollback POST /jobs/{id}/rollback 扩展：nacos-publish 回滚。
func (s *Server) nacosRollback(j *jobstore.Job, who string) error {
	instID, _ := j.Params["inst"].(string)
	tenant, _ := j.Params["tenant"].(string)
	group, _ := j.Params["group"].(string)
	dataID, _ := j.Params["dataId"].(string)
	typ, _ := j.Params["type"].(string)
	old, _ := j.PrevSnapshot["content"].(string)
	inst, err := s.nacos.Get(instID)
	if err != nil {
		return err
	}
	if existed, ok := j.PrevSnapshot["existed"].(bool); ok && !existed {
		if err := inst.DeleteConfig(tenant, group, dataID); err != nil {
			return err
		}
		s.audit.Record(audit.Entry{Actor: who, Action: "nacos.rollback", Target: j.Target, JobID: j.ID, Result: "ok"})
		s.jobs.SetState(j.ID, j.State, "已撤销本次新增的 Nacos 配置")
		return nil
	}
	if err := inst.Publish(tenant, group, dataID, old, typ); err != nil {
		return err
	}
	s.audit.Record(audit.Entry{Actor: who, Action: "nacos.rollback", Target: j.Target, JobID: j.ID, Result: "ok"})
	s.jobs.SetState(j.ID, j.State, "已回滚到发布前内容（"+time.Now().Format("15:04:05")+"）")
	return nil
}

// ---------- 中间件健康 ----------

// handleMiddlewareHealth GET /clusters/{cid}/middleware/health
func (s *Server) handleMiddlewareHealth(c *gin.Context) {
	s = s.forRequest(c)
	cfg := middleware.ConfigFromEnv()
	s.OK(c, middleware.CheckAll(cfg))
}

// ---------- Harbor ----------

// handleHarborStatus GET /clusters/{cid}/harbor/status
func (s *Server) handleHarborStatus(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, gin.H{"enabled": s.harbor.Enabled(), "url": s.harbor.BaseURL})
}

// handleHarborProjects GET /clusters/{cid}/harbor/projects
func (s *Server) handleHarborProjects(c *gin.Context) {
	s = s.forRequest(c)
	projects, err := s.harbor.Projects()
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	if s.scope != nil {
		allowed := s.scopedRepositories()
		out := projects[:0]
		for _, p := range projects {
			for repo, ok := range allowed {
				if ok && strings.HasPrefix(repo, p.Name+"/") {
					out = append(out, p)
					break
				}
			}
		}
		projects = out
	}
	s.OK(c, projects)
}

// handleHarborRepos GET /clusters/{cid}/harbor/repositories?project=
func (s *Server) handleHarborRepos(c *gin.Context) {
	s = s.forRequest(c)
	project := c.Query("project")
	if project == "" {
		Fail(c, http.StatusBadRequest, "project 必填")
		return
	}
	repos, err := s.harbor.Repositories(project)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	if s.scope != nil {
		allowed := s.scopedRepositories()
		out := repos[:0]
		for _, r := range repos {
			if allowed[r.Name] {
				out = append(out, r)
			}
		}
		repos = out
	}
	s.OK(c, repos)
}

// handleHarborTags GET /clusters/{cid}/harbor/tags?repo=project/name
func (s *Server) handleHarborTags(c *gin.Context) {
	s = s.forRequest(c)
	repo := c.Query("repo")
	if repo == "" {
		Fail(c, http.StatusBadRequest, "repo 必填")
		return
	}
	if s.scope != nil && !s.scopedRepositories()[repo] {
		Fail(c, 403, "镜像仓库不在授权范围内")
		return
	}
	arts, err := s.harbor.Artifacts(repo)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "%s", err.Error())
		return
	}
	type tagRow struct {
		Tag      string `json:"tag"`
		Digest   string `json:"digest"`
		PushTime string `json:"pushTime"`
		PullTime string `json:"pullTime"`
	}
	var out []tagRow
	for _, a := range arts {
		for _, t := range a.Tags {
			if !s.visibleTag(t.Name) {
				continue
			}
			out = append(out, tagRow{Tag: t.Name, Digest: a.Digest, PushTime: t.PushTime, PullTime: t.PullTime})
		}
	}
	if out == nil {
		out = []tagRow{}
	}
	s.OK(c, out)
}

// ---------- PromQL 查询代理 ----------

// handlePromQuery GET /clusters/{cid}/prometheus/query?q=...&range=1h
func (s *Server) handlePromQuery(c *gin.Context) {
	s = s.forRequest(c)
	if s.cfg.PrometheusURL == "" {
		Fail(c, http.StatusServiceUnavailable, "请配置 K3SOPS_PROMETHEUS_URL")
		return
	}
	q := c.Query("q")
	if q == "" || len(q) > 8192 {
		Fail(c, http.StatusBadRequest, "q（PromQL）必填")
		return
	}
	u := s.cfg.PrometheusURL + "/api/v1/query?query=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(c.Request.Context(), "GET", u, nil)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "Prometheus 地址配置无效")
		return
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "Prometheus 不可达: %v", err)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
	var result struct {
		Status string          `json:"status"`
		Data   json.RawMessage `json:"data"`
		Error  string          `json:"error"`
	}
	if err != nil || len(body) > 4<<20 || resp.StatusCode != 200 || json.Unmarshal(body, &result) != nil || result.Status != "success" || len(result.Data) == 0 {
		Fail(c, http.StatusBadGateway, "PromQL 查询未成功，请检查表达式与 Prometheus 状态")
		return
	}
	s.OK(c, result.Data)
}

// handlePromStatus GET /clusters/{cid}/prometheus/status
func (s *Server) handlePromStatus(c *gin.Context) {
	s = s.forRequest(c)
	if s.cfg.PrometheusURL == "" {
		s.OK(c, gin.H{"up": false, "url": ""})
		return
	}
	u := s.cfg.PrometheusURL + "/api/v1/targets"
	req, err := http.NewRequestWithContext(c.Request.Context(), "GET", u, nil)
	if err != nil {
		s.OK(c, gin.H{"up": false, "url": s.cfg.PrometheusURL})
		return
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		s.OK(c, gin.H{"up": false, "url": s.cfg.PrometheusURL})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		s.OK(c, gin.H{"up": false, "url": s.cfg.PrometheusURL})
		return
	}
	s.OK(c, gin.H{"up": true, "url": s.cfg.PrometheusURL})
}

func randHexSrv() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}
