package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/executor"
)

// ---------- 节点操作（阶段3，admin） ----------

// handleNodeCordon POST /clusters/{cid}/nodes/{name}/cordon | /uncordon
func (s *Server) handleNodeCordon(unschedulable bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("name")
		if err := s.exec.Cordon(actor(c), name, unschedulable); err != nil {
			Fail(c, http.StatusConflict, "%s", err.Error())
			return
		}
		s.OK(c, gin.H{"cordoned": unschedulable})
	}
}

type drainReq struct {
	Reason string `json:"reason" binding:"required"`
}

// handleDrainPlan GET /clusters/{cid}/nodes/{name}/drain-plan
func (s *Server) handleDrainPlan(c *gin.Context) {
	s = s.forRequest(c)
	plan, err := s.exec.PlanDrain(c.Param("name"))
	if err != nil {
		Fail(c, http.StatusNotFound, "%s", err.Error())
		return
	}
	s.OK(c, plan)
}

// handleDrain POST /clusters/{cid}/nodes/{name}/drain
func (s *Server) handleDrain(c *gin.Context) {
	s = s.forRequest(c)
	var req drainReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "reason 必填")
		return
	}
	jobID, err := s.exec.SubmitDrain(actor(c), req.Reason, c.Param("name"))
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// handleNodeRetire POST /clusters/{cid}/nodes/{name}/retire —— 删除 Node 对象（需先排水）
func (s *Server) handleNodeRetire(c *gin.Context) {
	s = s.forRequest(c)
	name := c.Param("name")
	if err := s.exec.RetireNode(actor(c), name); err != nil {
		s.audit.Record(audit.Entry{Actor: actor(c), Action: "node.retire", Target: "node/" + name, Result: "denied", SourceIP: audit.ClientIP(c.Request)})
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"retired": true})
}

// ---------- 节点入群 ----------

type joinReq struct {
	Hostname    string   `json:"hostname" binding:"required"`
	IP          string   `json:"ip" binding:"required"`
	SSHPort     int      `json:"sshPort"`
	SSHUser     string   `json:"sshUser" binding:"required"`
	SSHPassword string   `json:"sshPassword" binding:"required"` // 仅驻内存
	NodeToken   string   `json:"nodeToken"`                      // 执行阶段必需；预检可不带
	Labels      []string `json:"labels"`
	Taints      []string `json:"taints"`
	StageFirst  bool     `json:"stageFirst"`
	Reason      string   `json:"reason"`
}

func (r *joinReq) form() executor.JoinForm {
	port := r.SSHPort
	if port == 0 {
		port = 22
	}
	return executor.JoinForm{
		Hostname: r.Hostname, IP: r.IP, SSHPort: port, SSHUser: r.SSHUser,
		Labels: r.Labels, Taints: r.Taints, StageFirst: r.StageFirst,
	}
}

func (r *joinReq) secrets() executor.JoinSecrets {
	return executor.JoinSecrets{SSHPassword: r.SSHPassword, NodeToken: r.NodeToken}
}

// handleJoinPreflight POST /clusters/{cid}/node-joins/preflight —— 只读预检报告。
func (s *Server) handleJoinPreflight(c *gin.Context) {
	s = s.forRequest(c)
	var req joinReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "hostname/ip/sshUser/sshPassword 必填")
		return
	}
	report, err := s.exec.PreflightJoin(req.form(), req.secrets())
	if err != nil {
		Fail(c, http.StatusBadRequest, "%s", err.Error())
		return
	}
	s.OK(c, report)
}

// handleJoinExecute POST /clusters/{cid}/node-joins
func (s *Server) handleJoinExecute(c *gin.Context) {
	s = s.forRequest(c)
	var req joinReq
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "hostname/ip/sshUser/sshPassword 必填")
		return
	}
	if req.NodeToken == "" {
		Fail(c, http.StatusBadRequest, "执行入群必须提供 node-token（K3s server 的 node-token，仅驻内存不落盘）")
		return
	}
	if req.Reason == "" {
		req.Reason = "节点入群"
	}
	jobID, err := s.exec.SubmitJoin(actor(c), req.Reason, req.form(), req.secrets())
	if err != nil {
		Fail(c, http.StatusConflict, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"jobId": jobID})
}

// ---------- 资产与插件 ----------

// handleNodeAssets GET /clusters/{cid}/node-assets?node=
func (s *Server) handleNodeAssets(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, s.exec.Assets.History(c.Query("node"), 200))
}

// PluginMeta 插件注册表条目（阶段3：内置适配器清单；阶段4开放第三方注册）。
type PluginMeta struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"` // built-in | planned
	Capacity string `json:"capacity"`
}

// handlePlugins GET /clusters/{cid}/plugins
func (s *Server) handlePlugins(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, []PluginMeta{
		{ID: "k3s-node", Name: "K3s 节点生命周期", Status: "built-in", Capacity: "入群预检/安装/cordon/drain/退役/有状态服务维护"},
		{ID: "k8s-readonly", Name: "Kubernetes 只读视图", Status: "built-in", Capacity: "全集群资源浏览/日志/指标/搜索"},
		{ID: "ops-jobs", Name: "受控任务引擎", Status: "built-in", Capacity: "扩缩容/配置变更/审批/审计"},
		{ID: "jenkins", Name: "Jenkins 发布", Status: jenkinsStatus(s), Capacity: "应用内发布：参数表单/触发/状态跟踪"},
		{ID: "nacos", Name: "Nacos 配置", Status: s.nacosPluginStatus(), Capacity: "1.4.1/2.5.3 配置浏览/发布/回滚（侧边栏 Nacos 配置）"},
		{ID: "prometheus", Name: "Prometheus 监控", Status: "built-in", Capacity: "历史曲线（内置TSDB）/告警引擎/PromQL 深度查询"},
		{ID: "middleware", Name: "中间件健康", Status: "built-in", Capacity: "MySQL/Redis/ES 协议级探测卡片（观测页）"},
		{ID: "harbor", Name: "镜像仓库", Status: s.harborPluginStatus(), Capacity: "镜像/tag 浏览（应用与发布页）"},
	})
}

func (s *Server) nacosPluginStatus() string {
	if len(s.nacos.Instances) > 0 {
		return "built-in"
	}
	return "built-in-no-cred"
}

func (s *Server) harborPluginStatus() string {
	if s.harbor.Enabled() {
		return "built-in"
	}
	return "built-in-no-cred"
}

func jenkinsStatus(s *Server) string {
	if s.jenkins.Enabled() {
		return "built-in"
	}
	return "built-in-no-cred"
}
