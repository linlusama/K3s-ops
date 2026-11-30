package api

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/registry"
)

// actor 从上下文取当前用户。
func actor(c *gin.Context) string { return c.GetString("user") }

// ---------- 扩缩容（设计文档 §5.2 / §7.3） ----------

type scalePlanReq struct {
	Replicas int32 `json:"replicas" binding:"required"`
}

// handleScalePlan POST /namespaces/{ns}/workloads/{kind}/{name}/scale-plans
func (s *Server) handleScalePlan(c *gin.Context) {
	s = s.forRequest(c)
	if s.applicationMigrationActive(c.Param("ns"), c.Param("kind"), c.Param("name")) {
		Fail(c, 409, "应用正在迁移资源名称，请等待迁移完成后再调整副本")
		return
	}
	var req scalePlanReq
	if err := c.ShouldBindJSON(&req); err != nil || req.Replicas < 0 {
		Fail(c, http.StatusBadRequest, "replicas 必须为非负整数")
		return
	}
	plan, err := s.exec.PlanScale(c.Param("ns"), c.Param("kind"), c.Param("name"), req.Replicas)
	if err != nil {
		Fail(c, http.StatusNotFound, "%s", err.Error())
		return
	}
	s.OK(c, plan)
}

type scaleReq struct {
	Replicas int32  `json:"replicas" binding:"required"`
	Reason   string `json:"reason" binding:"required"`
}

// handleScaleExecute POST .../scale —— 执行前服务端重新预检（防计划与执行间状态漂移）。
func (s *Server) handleScaleExecute(c *gin.Context) {
	s = s.forRequest(c)
	if s.applicationMigrationActive(c.Param("ns"), c.Param("kind"), c.Param("name")) {
		Fail(c, 409, "应用正在迁移资源名称，请等待迁移完成后再调整副本")
		return
	}
	var req scaleReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "replicas 与 reason(操作原因) 均必填")
		return
	}
	jobID, err := s.exec.SubmitScale(actor(c), req.Reason, c.Param("ns"), c.Param("kind"), c.Param("name"), req.Replicas)
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// ---------- ConfigMap 变更 ----------

type cmChangeReq struct {
	Data   map[string]string `json:"data" binding:"required"`
	Reason string            `json:"reason" binding:"required"`
}

// handleCMPreview POST .../configmaps/{name}/preview —— 差异预览（不产生任务）。
func (s *Server) handleCMPreview(c *gin.Context) {
	s = s.forRequest(c)
	var req cmChangeReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "data 与 reason 均必填")
		return
	}
	plan, err := s.exec.PlanCMChange(c.Param("ns"), c.Param("name"), req.Data)
	if err != nil {
		Fail(c, http.StatusNotFound, "%s", err.Error())
		return
	}
	s.OK(c, plan)
}

// handleCMChange POST .../configmaps/{name}/changes —— 执行变更（任务化）。
func (s *Server) handleCMChange(c *gin.Context) {
	s = s.forRequest(c)
	var req cmChangeReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "data 与 reason 均必填")
		return
	}
	jobID, err := s.exec.SubmitCMChange(actor(c), req.Reason, c.Param("ns"), c.Param("name"), req.Data)
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// ---------- 环境管理 ----------

type envReq struct {
	EnvID     string `json:"envId" binding:"required"`
	Name      string `json:"name" binding:"required"`
	Namespace string `json:"namespace" binding:"required"`
	Owner     string `json:"owner"`
}

// handleEnvPlan POST /clusters/{cid}/environment-plans
func (s *Server) handleEnvPlan(c *gin.Context) {
	s = s.forRequest(c)
	var req envReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "envId/name/namespace 均必填")
		return
	}
	plan, err := s.exec.PlanEnv(req.EnvID, req.Name, req.Namespace, req.Owner)
	if err != nil {
		Fail(c, http.StatusBadRequest, "%s", err.Error())
		return
	}
	s.OK(c, plan)
}

// handleEnvCreate POST /clusters/{cid}/environments —— 创建环境（建 NS + 登记）。
func (s *Server) handleEnvCreate(c *gin.Context) {
	s = s.forRequest(c)
	var req envReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "envId/name/namespace 均必填")
		return
	}
	jobID, err := s.exec.SubmitEnvCreate(actor(c), req.EnvID, req.Name, req.Namespace, req.Owner)
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// handleEnvFreeze POST .../environments/{envId}/freeze —— 冻结（只禁平台写入，不停服务）。
func (s *Server) handleEnvFreeze(c *gin.Context) {
	s = s.forRequest(c)
	s.envSetState(c, "frozen")
}

// handleEnvUnfreeze POST .../environments/{envId}/unfreeze
func (s *Server) handleEnvUnfreeze(c *gin.Context) {
	s = s.forRequest(c)
	s.envSetState(c, "active")
}

func (s *Server) envSetState(c *gin.Context, state string) {
	envID := c.Param("envId")
	if err := s.reg.SetState(envID, registry.State(state)); err != nil {
		Fail(c, http.StatusNotFound, "%s", err.Error())
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "env." + state, Target: "environment/" + envID, Result: "ok", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, gin.H{"state": state})
}

// ---------- 任务中心 ----------

// handleJobsList GET /api/v1/jobs?limit=100 —— 附 activeCount 供顶栏指示。
func (s *Server) handleJobsList(c *gin.Context) {
	s = s.forRequest(c)
	limit := parseIntSafe(c.Query("limit"))
	if limit == 0 {
		limit = 100
	}
	rows, active := s.jobs.ScopedList(limit, s.allowedTask)
	for _, j := range rows {
		s.redactJob(c, j)
	}
	s.OK(c, gin.H{"jobs": rows, "activeCount": active})
}

// handleJobDetail GET /api/v1/jobs/{id}
func (s *Server) handleJobDetail(c *gin.Context) {
	s = s.forRequest(c)
	j, ok := s.jobs.Get(c.Param("id"))
	if !ok {
		Fail(c, http.StatusNotFound, "任务 %s 不存在", c.Param("id"))
		return
	}
	if !s.auth.Can(actor(c), "page.operations") && j.Actor != actor(c) {
		Fail(c, 403, "无权查看其他账号的任务")
		return
	}
	s.redactJob(c, j)
	s.OK(c, j)
}

// handleJobCancel POST /jobs/{id}/cancel —— 仅未终态任务；执行中的验证轮询会感知并中止。
func (s *Server) handleJobCancel(c *gin.Context) {
	s = s.forRequest(c)
	id := c.Param("id")
	j, ok := s.jobs.Get(id)
	if !ok {
		Fail(c, http.StatusNotFound, "任务 %s 不存在", id)
		return
	}
	if j.Type == "application-create" || j.Type == "application-config" {
		s.cancelApplicationDeployment(c, j)
		return
	}
	if !s.allowedPage(actor(c), []string{"operations"}) {
		Fail(c, 403, "需要任务记录页面权限")
		return
	}
	if j.Type == "application-delete" || j.Type == "application-migrate" {
		Fail(c, 409, "删除请求已经提交，无法中途撤销，请等待资源回收结果")
		return
	}
	if j.Type == "application-environment" {
		Fail(c, 409, "配置已提交；进入就绪等待后，可从应用的环境变量页面停止等待并继续修改")
		return
	}
	if j.Type == "application-resources" || j.Type == schedulingJobType {
		Fail(c, 409, "运行配置更新已提交，请等待读回和滚动更新结果")
		return
	}
	if j.Type == "ingress-change" || j.Type == "application-publish-config" {
		Fail(c, 409, "路由变更会在短事务内完成，请等待读回结果；如需撤销，请重新预览并修改路由")
		return
	}
	if j.State.Terminal() {
		Fail(c, http.StatusConflict, "任务已终态（%s），无法取消", j.State)
		return
	}
	s.jobs.SetState(id, jobstore.StateCancelled, "由 "+actor(c)+" 取消")
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "job.cancel", Target: id, Result: "ok", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, gin.H{"cancelled": true})
}

// handleJobRetry POST /jobs/{id}/retry —— 以相同参数新建任务（幂等键=新 jobId）。
func (s *Server) handleJobRetry(c *gin.Context) {
	s = s.forRequest(c)
	id := c.Param("id")
	j, ok := s.jobs.Get(id)
	if !ok {
		Fail(c, http.StatusNotFound, "任务 %s 不存在", id)
		return
	}
	if !j.State.Terminal() {
		Fail(c, http.StatusConflict, "任务仍在进行中，无需重试")
		return
	}
	if j.Type == "application-create" {
		s.retryApplicationDeployment(c, j)
		return
	}
	var newID string
	var err error
	switch j.Type {
	case "scale":
		if !s.auth.Can(actor(c), "scale.execute") || !s.auth.Can(actor(c), "page.workloads") {
			Fail(c, 403, "重试需要工作负载扩缩容权限")
			return
		}
		rep := int32(0)
		if v, ok := j.Params["replicas"].(float64); ok {
			rep = int32(v)
		}
		kind, name := splitTarget(j.Target) // "deployment/name"
		newID, err = s.exec.SubmitScale(actor(c), "重试 "+id, j.Namespace, kind, name, rep)
	case "configmap-change":
		Fail(c, http.StatusNotImplemented, "配置变更请用回滚(rollback)或重新提交变更")
		return
	default:
		Fail(c, http.StatusNotImplemented, "该任务类型暂不支持重试: %s", j.Type)
		return
	}
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "job.retry", Target: id, Summary: "新任务 " + newID, Result: "ok"})
	s.OK(c, gin.H{"jobId": newID})
}

// handleJobRollback POST /jobs/{id}/rollback —— 支持 configmap-change 与 nacos-publish。
func (s *Server) handleJobRollback(c *gin.Context) {
	s = s.forRequest(c)
	id := c.Param("id")
	if j, ok := s.jobs.Get(id); ok && j.Type == "nacos-publish" {
		if !s.auth.Can(actor(c), "nacos.write") || !s.auth.Can(actor(c), "page.nacos") {
			Fail(c, 403, "需要 Nacos 配置发布权限")
			return
		}
		if err := s.nacosRollback(j, actor(c)); err != nil {
			Fail(c, http.StatusConflict, "%s", err.Error())
			return
		}
		s.OK(c, gin.H{"rolledBack": true})
		return
	}
	if !s.auth.Can(actor(c), "config.write") || !s.auth.Can(actor(c), "page.config") {
		Fail(c, 403, "需要 ConfigMap 修改权限")
		return
	}
	if err := s.exec.RollbackCM(id, actor(c)); err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"rolledBack": true})
}

// ---------- 服务台账 ----------

// handleCatalogList GET /api/v1/catalog
func (s *Server) handleCatalogList(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, s.cat.List())
}

// handleCatalogUpsert PUT /api/v1/catalog（admin）—— 放开/收紧扩容门禁的入口。
func (s *Server) handleCatalogUpsert(c *gin.Context) {
	s = s.forRequest(c)
	var e catalog.Entry
	if err := c.ShouldBindJSON(&e); err != nil {
		Fail(c, http.StatusBadRequest, "台账条目格式错误: %v", err)
		return
	}
	if err := s.cat.Upsert(e); err != nil {
		Fail(c, http.StatusBadRequest, "%s", err.Error())
		return
	}
	s.audit.Record(audit.Entry{
		Actor: actor(c), Action: "catalog.write", Namespace: e.Namespace,
		Target:  e.Kind + "/" + e.Name,
		Summary: "业务=" + e.BusinessGroup + " Jenkins=" + e.JenkinsJob + " 多实例=" + string(e.MultiInstance) + " min=" + strconv.Itoa(e.MinReplicas) + " max=" + strconv.Itoa(e.MaxReplicas),
		Result:  "ok", SourceIP: audit.ClientIP(c.Request),
	})
	s.OK(c, e)
}

// splitTarget "deployment/name" → ("deployment", "name")。
func splitTarget(t string) (string, string) {
	for i := 0; i < len(t); i++ {
		if t[i] == '/' {
			return t[:i], t[i+1:]
		}
	}
	return "deployment", t
}

// ---------- 有状态服务维护（§5.2） ----------

// handleSTSMaintPlan GET /namespaces/{ns}/workloads/statefulset/{name}/maint-plan
func (s *Server) handleSTSMaintPlan(c *gin.Context) {
	s = s.forRequest(c)
	plan, err := s.exec.PlanSTSMaint(c.Param("ns"), c.Param("name"))
	if err != nil {
		Fail(c, http.StatusNotFound, "%s", err.Error())
		return
	}
	s.OK(c, plan)
}

type stsRestartReq struct {
	Pod    string `json:"pod"` // 空=全部滚动重启
	Reason string `json:"reason" binding:"required"`
}

// handleSTSRestart POST /namespaces/{ns}/workloads/statefulset/{name}/restart
func (s *Server) handleSTSRestart(c *gin.Context) {
	s = s.forRequest(c)
	var req stsRestartReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "reason 必填（记入审计）")
		return
	}
	jobID, err := s.exec.SubmitSTSRestart(actor(c), req.Reason, c.Param("ns"), c.Param("name"), req.Pod)
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// Reading task metadata must not bypass configuration-content permissions.
func (s *Server) redactJob(c *gin.Context, j *jobstore.Job) {
	s.resolveApplicationJobLocation(j)
	if (j.Type == "configmap-change" && !s.auth.Can(actor(c), "config.read")) || (j.Type == "nacos-publish" && !s.auth.Can(actor(c), "nacos.read")) {
		j.Params = nil
		j.PrevSnapshot = nil
		j.Logs = nil
	}
}
