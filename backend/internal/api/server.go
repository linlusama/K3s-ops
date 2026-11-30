package api

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"

	"k3s-ops/backend/internal/alerts"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/executor"
	"k3s-ops/backend/internal/harbor"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/nacos"
	"k3s-ops/backend/internal/registry"
	"k3s-ops/backend/internal/releaserecords"
	"k3s-ops/backend/internal/releases"
	"k3s-ops/backend/internal/skywalking"
	"k3s-ops/backend/internal/tsdb"
)

// Server 聚合全部依赖的 HTTP 服务。
type Server struct {
	automation        *automationRuntime
	environmentWriter func(string) (kubernetes.Interface, error)
	scope             *requestScope
	deployment        *deploymentRuntime
	frontends         *frontendInspector
	cfg               *config.AppConfig
	cache             *k8s.Cache
	state             *k8s.ClusterState
	metrics           *k8s.MetricsPoller
	reg               *registry.Registry
	auth              *auth.Store
	clientset         kubernetes.Interface
	metadata          metadata.Interface
	version           string // K8s 版本（启动时缓存，探活失败时保留）
	apiServer         string // API 入口地址

	// 阶段2：受控写操作
	jobs  *jobstore.Store
	exec  *executor.Executor
	cat   *catalog.Catalog
	audit *audit.Log

	// 阶段4a：历史曲线与告警
	tsdb   *tsdb.Store
	alerts *alerts.Engine

	// 阶段4b：Jenkins 集成
	jenkins *jenkins.Client

	// P8 插件
	nacos           *nacos.Registry
	harbor          *harbor.Client
	releases        *releases.Store
	rollbackJob     string
	skywalking      *skywalking.Client
	releaseRecords  *releaserecords.Store
	rollbackTargets map[string]struct {
		Container  string `json:"container"`
		Repository string `json:"repository"`
	}
}

// NewServer 构造 HTTP 服务。
func NewServer(cfg *config.AppConfig, cache *k8s.Cache, state *k8s.ClusterState, metrics *k8s.MetricsPoller, reg *registry.Registry, authStore *auth.Store, clientset kubernetes.Interface, version, apiServer string, jobs *jobstore.Store, exec *executor.Executor, cat *catalog.Catalog, auditLog *audit.Log, ts *tsdb.Store, alertEng *alerts.Engine, jc *jenkins.Client, nr *nacos.Registry, hc *harbor.Client, metadataClient metadata.Interface) *Server {
	s := &Server{
		frontends: newFrontendInspector(),
		cfg:       cfg, cache: cache, state: state, metrics: metrics,
		reg: reg, auth: authStore, clientset: clientset, metadata: metadataClient, version: version, apiServer: apiServer,
		jobs: jobs, exec: exec, cat: cat, audit: auditLog, tsdb: ts, alerts: alertEng, jenkins: jc, nacos: nr, harbor: hc,
	}
	s.skywalking = skywalking.New(s.skywalkingEndpoint, cfg.SkyWalkingTimezone)
	s.skywalking.Proxy = s.skywalkingProxy
	return s
}

// Router 组装全部路由（API + 静态资源）。
func (s *Server) Router() *gin.Engine {
	r := gin.New()
	r.Use(s.operationAudit(), gin.Recovery(), requestLogger())

	// CORS：开发期 vite proxy 同源；直连调试时放行。
	r.Use(corsMiddleware())
	s.registerMCPDownloads(r)

	// 无鉴权端点
	r.GET("/healthz", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	api := r.Group("/api/v1")
	api.POST("/auth/login", s.handleLogin)

	// 鉴权保护的全部 API
	authed := api.Group("", s.authMiddleware(), s.pageAuthorization(), s.dataAuthorization())
	authed.DELETE("/auth/logout", s.handleLogout)
	authed.GET("/auth/me", s.handleMe)
	authed.GET("/search", s.handleSearch)
	access := authed.Group("/access", s.requirePerm("access.manage"))
	access.GET("", s.handleAccessList)
	access.POST("/users", s.handleUserSave(true))
	access.PUT("/users/:name", s.handleUserSave(false))
	access.DELETE("/users/:name", s.handleUserDelete)
	access.POST("/roles", s.handleRoleSave(true))
	access.PUT("/roles/:id", s.handleRoleSave(false))
	access.DELETE("/roles/:id", s.handleRoleDelete)
	s.registerAutomation(api, authed)
	authed.GET("/release-records", s.handleReleaseRecords)
	authed.POST("/release-records", s.handleSaveReleaseRecord)
	authed.GET("/release-records/jobs", s.handleRecordJobs)
	authed.GET("/release-records/build", s.handleRecordBuild)
	authed.POST("/release-records/sql-audit", s.handleRecordSQLAudit)
	authed.GET("/release-records/:id", s.handleReleaseRecord)
	authed.PUT("/release-records/:id", s.handleSaveReleaseRecord)
	authed.POST("/release-records/:id/sync", s.handleSyncReleaseRecord)
	authed.GET("/release-records/:id/versions/:version", s.handleReleaseRecordVersion)
	authed.GET("/release-records/:id/projects/:project/console", s.requirePerm("jenkins.read"), s.handleRecordConsole)

	authed.GET("/jobs/:id/jenkins-console", s.handleTaskConsole)

	authed.GET("/clusters", s.handleClusters)
	authed.GET("/namespaces/:ns/directory/:kind/:name", s.handleDirectoryRead)
	authed.PUT("/namespaces/:ns/directory/:kind/:name", s.handleDirectoryUpdate)
	authed.GET("/namespaces/:ns/applications/:kind/:name/identity", s.handleApplicationIdentity)
	authed.GET("/namespaces/:ns/applications/:kind/:name/business-group", s.handleApplicationBusiness)
	authed.PUT("/namespaces/:ns/applications/:kind/:name/business-group", s.handleApplicationBusinessUpdate)
	authed.PUT("/namespaces/:ns/applications/:kind/:name/identity", s.handleApplicationRename)
	authed.POST("/namespaces/:ns/applications/:kind/:name/migration-plans", s.handleApplicationMigrationPlan)
	authed.POST("/namespaces/:ns/applications/:kind/:name/migrations", s.handleApplicationMigration)
	authed.POST("/namespaces/:ns/applications/:kind/:name/deletion-plans", s.handleApplicationRemovalPlan)
	authed.POST("/namespaces/:ns/applications/:kind/:name/deletions", s.handleApplicationRemoval)
	authed.GET("/namespaces/:ns/applications/:kind/:name/configuration", s.handleApplicationConfiguration)
	authed.GET("/namespaces/:ns/applications/:kind/:name/backend-interfaces", s.handleFrontendBackends)
	authed.GET("/namespaces/:ns/applications/:kind/:name/history", s.handleApplicationHistory)
	authed.GET("/namespaces/:ns/applications/:kind/:name/history/builds/:number/console", s.handleApplicationBuildConsole)
	authed.POST("/namespaces/:ns/applications/:kind/:name/configuration-plans", s.handleApplicationConfigurationPlan)
	authed.POST("/namespaces/:ns/applications/:kind/:name/configuration-changes", s.handleApplicationConfigurationSubmit)
	authed.GET("/namespaces/:ns/applications/:kind/:name/publish-configuration", s.handleApplicationPublishConfiguration)
	authed.POST("/namespaces/:ns/applications/:kind/:name/publish-configuration-plans", s.handleApplicationPublishPlan)
	authed.POST("/namespaces/:ns/applications/:kind/:name/publish-configuration-changes", s.handleApplicationPublishSubmit)

	cl := authed.Group("/clusters/:cid", s.clusterMatch())
	cl.GET("/application-deployments/options", s.handleDeploymentOptions)
	cl.POST("/application-deployments/environment-requirements", s.handleDeploymentEnvironmentRequirements)
	cl.POST("/application-deployments/plans", s.handleDeploymentPlan)
	cl.POST("/application-deployments", s.handleDeploymentSubmit)
	cl.GET("/overview", s.handleOverview)
	cl.GET("/health/components", s.handleHealthComponents)
	cl.GET("/sync-status", s.handleSyncStatus)
	cl.GET("/metrics/usage", s.handleClusterUsage)
	cl.GET("/events/timeline", s.handleEventsTimeline)
	cl.GET("/persistentvolumes", s.handlePVs)
	cl.GET("/storageclasses", s.handleStorageClasses)
	cl.GET("/nodes", s.handleNodes)
	cl.GET("/nodes/:name", s.handleNodeDetail)

	// 阶段3：节点生命周期（admin）与资产/插件
	cl.POST("/nodes/:name/cordon", s.requirePerm(auth.PermNodeWrite), s.handleNodeCordon(true))
	cl.POST("/nodes/:name/uncordon", s.requirePerm(auth.PermNodeWrite), s.handleNodeCordon(false))
	cl.GET("/nodes/:name/drain-plan", s.requirePerm(auth.PermNodeWrite), s.handleDrainPlan)
	cl.POST("/nodes/:name/drain", s.requirePerm(auth.PermNodeWrite), s.handleDrain)
	cl.POST("/nodes/:name/retire", s.requirePerm(auth.PermNodeWrite), s.handleNodeRetire)
	cl.POST("/node-joins/preflight", s.requirePerm(auth.PermNodeJoin), s.handleJoinPreflight)
	cl.POST("/node-joins", s.requirePerm(auth.PermNodeJoin), s.handleJoinExecute)
	cl.GET("/metrics/history", s.handleMetricsHistory)
	cl.GET("/alerts", s.handleAlerts)
	cl.GET("/observability/overview", s.handleObservabilityOverview)
	cl.GET("/observability/log-sources", s.handleLogSources)
	cl.GET("/observability/logs", s.handleLogQuery)
	cl.GET("/observability/logs/export", s.handleLogExport)
	cl.GET("/skywalking/services", s.handleSkywalkingServices)
	cl.GET("/skywalking/service", s.handleSkywalkingService)
	cl.GET("/skywalking/traces", s.handleSkywalkingTraces)
	cl.GET("/skywalking/endpoints", s.handleSkywalkingEndpoints)
	cl.POST("/skywalking/endpoint-metrics", s.handleSkywalkingEndpointMetrics)
	cl.GET("/skywalking/trace", s.handleSkywalkingTrace)
	cl.GET("/skywalking/alarms", s.handleSkywalkingAlarms)
	// P8 插件
	cl.GET("/nacos/instances", s.handleNacosInstances)
	cl.GET("/nacos/:inst/namespaces", s.handleNacosNamespaces)
	cl.GET("/nacos/:inst/configs", s.handleNacosConfigs)
	cl.GET("/nacos/:inst/config", s.handleNacosConfig)
	cl.POST("/nacos/publish", s.requirePerm("nacos.write"), s.handleNacosPublish)
	cl.GET("/middleware/health", s.handleMiddlewareHealth)
	cl.GET("/harbor/status", s.handleHarborStatus)
	cl.GET("/harbor/projects", s.handleHarborProjects)
	cl.GET("/harbor/repositories", s.handleHarborRepos)
	cl.GET("/harbor/tags", s.handleHarborTags)
	cl.GET("/prometheus/status", s.handlePromStatus)
	cl.GET("/prometheus/query", s.handlePromQuery)
	cl.GET("/node-assets", s.handleNodeAssets)
	cl.GET("/plugins", s.handlePlugins)
	cl.GET("/exposed-endpoints", s.handleExposedEndpoints)

	ns := authed.Group("/namespaces/:ns")
	ns.GET("/workloads", s.handleWorkloads)
	ns.GET("/workloads/:kind/:name", s.handleWorkloadDetail)
	ns.GET("/workloads/:kind/:name/environment", s.handleWorkloadEnvironment)
	ns.GET("/workloads/:kind/:name/files", s.handleApplicationFiles)
	ns.GET("/workloads/:kind/:name/files/:fileId", s.handleApplicationFiles)
	ns.POST("/workloads/:kind/:name/files/:fileId/reveal", s.handleApplicationFileReveal)
	ns.GET("/workloads/:kind/:name/kubernetes-access", s.handleApplicationKubernetesAccess)
	ns.POST("/workloads/:kind/:name/power", s.handleWorkloadPower)
	ns.GET("/workloads/:kind/:name/resources", s.handleWorkloadResources)
	ns.GET("/workloads/:kind/:name/nodeport-mappings", s.handleNodePortMappings)
	ns.POST("/workloads/:kind/:name/nodeport-mappings", s.handleNodePortCreate)
	ns.DELETE("/workloads/:kind/:name/nodeport-mappings/:service", s.handleNodePortDelete)
	ns.POST("/workloads/:kind/:name/resource-plans", s.handleWorkloadResourcesPlan)
	ns.POST("/workloads/:kind/:name/resource-changes", s.handleWorkloadResourcesSubmit)
	ns.GET("/workloads/:kind/:name/scheduling", s.handleWorkloadScheduling)
	ns.POST("/workloads/:kind/:name/scheduling-plans", s.handleWorkloadSchedulingPlan)
	ns.POST("/workloads/:kind/:name/scheduling-changes", s.handleWorkloadSchedulingSubmit)
	ns.GET("/workloads/:kind/:name/scheduling-changes/:changeId", s.handleWorkloadSchedulingProgress)
	ns.POST("/workloads/:kind/:name/scheduling-changes/:changeId/stop-waiting", s.handleWorkloadSchedulingStopWaiting)
	ns.POST("/workloads/:kind/:name/environment-plans", s.handleWorkloadEnvironmentPlan)
	ns.POST("/workloads/:kind/:name/environment-changes", s.handleWorkloadEnvironmentSubmit)
	ns.GET("/workloads/:kind/:name/environment-changes/:changeId", s.handleWorkloadEnvironmentProgress)
	ns.POST("/workloads/:kind/:name/environment-changes/:changeId/stop-waiting", s.handleWorkloadEnvironmentStopWaiting)
	ns.POST("/workloads/:kind/:name/pods/:pod/deletions", s.requirePerm(auth.PermPodsDelete), s.handleFailedPodDelete)
	ns.POST("/workloads/:kind/:name/pods/:pod/restarts", s.requirePerm(auth.PermPodsRestart), s.handlePodRestart)
	ns.GET("/pods/:pod", s.handlePodDetail)
	ns.GET("/pods/:pod/logs", s.handlePodLogs)
	ns.GET("/pods/:pod/logs/stream", s.handlePodLogStream)
	ns.GET("/services", s.handleServices)
	ns.GET("/ingresses", s.handleIngresses)
	ns.GET("/gateway-routes", s.handleGatewayRoutes)
	ns.POST("/gateway-route-plans", s.handleGatewayRoutePlan)
	ns.POST("/gateway-route-changes", s.handleGatewayRouteChange)
	ns.GET("/pvcs", s.handlePVCs)
	ns.GET("/configmaps", s.handleConfigMaps)
	ns.GET("/configmaps/:name", s.handleConfigMapDetail)
	ns.GET("/secrets", s.handleSecrets)
	ns.GET("/secrets/:name", s.handleSecretDetail)
	ns.POST("/secrets/:name/keys/:key/reveal", s.handleSecretKeyReveal)
	ns.GET("/events", s.handleNamespaceEvents)

	// 阶段2：受控写操作（计划 → 执行 → 任务/审计）
	ns.POST("/workloads/:kind/:name/scale-plans", s.requirePerm(auth.PermScalePlan), s.handleScalePlan)
	ns.POST("/workloads/:kind/:name/scale", s.requirePerm(auth.PermScaleExecute), s.handleScaleExecute)
	// 有状态服务维护：独立前缀，避免与 /workloads/:kind/:name 路由树冲突（gin 静态段劫持 param 匹配）
	ns.GET("/statefulsets/:name/maint-plan", s.requirePerm(auth.PermStsMaintain), s.handleSTSMaintPlan)
	ns.POST("/statefulsets/:name/restart", s.requirePerm(auth.PermStsMaintain), s.handleSTSRestart)
	ns.POST("/configmaps/:name/preview", s.requirePerm(auth.PermConfigWrite), s.handleCMPreview)
	ns.POST("/configmaps/:name/changes", s.requirePerm(auth.PermConfigWrite), s.handleCMChange)

	authed.GET("/environments", s.handleEnvironments)
	authed.GET("/namespaces", s.handleNamespaces)
	authed.GET("/clusters/:cid/environments/:envId/information", s.clusterMatch(), s.handleEnvironmentInformation)
	authed.PUT("/clusters/:cid/environments/:envId/information", s.clusterMatch(), s.handleEnvironmentInformationUpdate)
	authed.GET("/clusters/:cid/namespace-information/:ns", s.clusterMatch(), s.handleNamespaceInformation)
	authed.PUT("/clusters/:cid/namespace-information/:ns", s.clusterMatch(), s.handleNamespaceInformationUpdate)
	authed.POST("/clusters/:cid/environment-plans", s.clusterMatch(), s.requirePerm(auth.PermEnvPlan), s.handleEnvPlan)
	authed.POST("/clusters/:cid/environments", s.clusterMatch(), s.requirePerm(auth.PermEnvWrite), s.handleEnvCreate)
	authed.POST("/clusters/:cid/environments/:envId/freeze", s.clusterMatch(), s.requirePerm(auth.PermEnvWrite), s.handleEnvFreeze)
	authed.POST("/clusters/:cid/environments/:envId/unfreeze", s.clusterMatch(), s.requirePerm(auth.PermEnvWrite), s.handleEnvUnfreeze)

	// 任务与审计
	authed.GET("/jobs", s.handleJobsList)
	authed.GET("/jobs/:id", s.handleJobDetail)
	authed.POST("/jobs/:id/cancel", s.requirePerm(auth.PermJobControl), s.handleJobCancel)
	authed.POST("/jobs/:id/retry", s.requirePerm(auth.PermJobControl), s.handleJobRetry)
	authed.POST("/jobs/:id/rollback", s.requirePerm(auth.PermJobControl), s.handleJobRollback)
	authed.GET("/audit", s.handleAuditQuery)

	// 服务台账
	authed.GET("/catalog", s.handleCatalogList)
	authed.PUT("/catalog", s.requirePerm(auth.PermCatalogWrite), s.handleCatalogUpsert)

	// 阶段4b：Jenkins 集成与审批
	cl.GET("/jenkins/status", s.handleJenkinsStatus)
	cl.GET("/application-deployments", s.handleApplicationRecords)
	cl.GET("/jenkins/jobs", s.handleJenkinsJobs)
	cl.GET("/jenkins/params", s.handleJenkinsParams)
	cl.GET("/jenkins/release-context", s.handleReleaseContext)
	cl.GET("/jenkins/releases/:id/console", s.handleReleaseConsole)
	cl.GET("/jenkins/release-status", s.handleJenkinsReleaseStatus)
	cl.GET("/jenkins/releases", s.handleReleases)
	cl.GET("/jenkins/releases/:id", s.handleReleaseDetail)
	cl.POST("/jenkins/releases/:id/cancel", s.handleReleaseCancel)
	cl.GET("/jenkins/rollback-options", s.handleRollbackOptions)
	cl.POST("/jenkins/rollback", s.requirePerm("jenkins.rollback"), s.handleRollback)
	cl.POST("/jenkins/trigger", s.requirePerm(auth.PermJenkinsTrigger), s.handleJenkinsTrigger)
	authed.POST("/jobs/:id/approve", s.requirePerm(auth.PermApprove), s.handleJobApprove)
	authed.POST("/jobs/:id/reject", s.requirePerm(auth.PermApprove), s.handleJobReject)

	// 静态资源（SPA）
	s.mountStatic(r)
	return r
}

// clusterMatch 校验路径中的集群 ID。
func (s *Server) clusterMatch() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Param("cid") != s.cfg.ClusterID {
			Fail(c, http.StatusNotFound, "未知集群 %s（本平台当前接入: %s）", c.Param("cid"), s.cfg.ClusterID)
			c.Abort()
			return
		}
		c.Next()
	}
}

func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func requestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 日志脱敏：不记录 query body 与 token
		path := c.Request.URL.Path
		c.Next()
		if strings.HasPrefix(path, "/api") && c.Writer.Status() >= 400 {
			io.WriteString(gin.DefaultErrorWriter, "[api] "+c.Request.Method+" "+path+" -> "+strconv.Itoa(c.Writer.Status())+"\n")
		}
	}
}
