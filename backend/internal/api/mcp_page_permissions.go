package api

import (
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
)

type mcpPageAction struct {
	ID         string   `json:"id"`
	Pages      []string `json:"pages"`
	Permission string   `json:"permission,omitempty"`
	Label      string   `json:"label,omitempty"`
	Request    string   `json:"request,omitempty"`
}

func mcpPagePolicy(key string) (routePolicy, bool) {
	policy, ok := accessPolicies[key]
	if !ok || slices.Contains(policy.Pages, "@authenticated") || slices.Contains(policy.Pages, "@automation") {
		return routePolicy{}, false
	}
	// Session/credential lifecycle and long-lived SSE use their own clients.
	if strings.Contains(key, "/mcp-tokens") || strings.HasSuffix(key, "/logs/stream") {
		return routePolicy{}, false
	}
	return policy, true
}

func (s *Server) authenticateMCPPage(c *gin.Context) {
	key := c.Request.Method + " " + strings.TrimPrefix(c.FullPath(), "/api/v1")
	if _, ok := mcpPagePolicy(key); !ok {
		automationFail(c, http.StatusUnauthorized, "BROWSER_SESSION_REQUIRED", "此入口需要网页登录会话")
		c.Abort()
		return
	}
	if !s.automationTransportAllowed(c.Request) {
		automationFail(c, http.StatusUpgradeRequired, "HTTPS_REQUIRED", "请使用平台配置的 MCP 接入地址")
		c.Abort()
		return
	}
	if !s.identifyPersonal(c) {
		return
	}
	p := principal(c)
	if !p.Token.InheritWebPermissions || !slices.Contains(p.Token.Limits.Clusters, s.cfg.ClusterID) {
		automationFail(c, http.StatusUnauthorized, "WEB_PERMISSION_TOKEN_REQUIRED", "网页操作需要当前集群的「跟随网页权限」Token")
		c.Abort()
		return
	}
	// The same page, capability and data middleware runs next, including
	// permission-specific business, namespace and application type checks.
	c.Next()
	s.auditPersonalRequest(c)
}

func (s *Server) handleMCPPageActions(c *gin.Context) {
	p := principal(c)
	if !p.Token.InheritWebPermissions || !slices.Contains(p.Token.Limits.Clusters, s.cfg.ClusterID) {
		automationFail(c, http.StatusForbidden, "WEB_PERMISSION_TOKEN_REQUIRED", "请创建「跟随网页权限」Token 使用网页操作")
		return
	}
	permissions := s.auth.Permissions(p.User.Username)
	page := c.Query("page")
	if page != "" && !slices.Contains(permissions, "page."+page) {
		automationFail(c, http.StatusForbidden, "PAGE_SCOPE_DENIED", "当前账号没有该页面权限")
		return
	}
	pages := make(map[string]string)
	for id, name := range auth.PageNames {
		if slices.Contains(permissions, "page."+id) {
			pages[id] = name
		}
	}
	actions := []mcpPageAction{}
	for key := range accessPolicies {
		policy, ok := mcpPagePolicy(key)
		if !ok || (policy.Capability != "" && !slices.Contains(permissions, policy.Capability)) || !allowsPage(permissions, policy.Pages) {
			continue
		}
		if page != "" && !slices.Contains(policy.Pages, page) && !slices.Contains(policy.Pages, "@anypage") {
			continue
		}
		method, path, _ := strings.Cut(key, " ")
		grant := s.auth.ScopeForAccess(p.User.Username, policy.Pages, policy.Capability)
		if grant.Restricted() && !scopeRouteSupported("/api/v1"+path, method) {
			continue
		}
		if strings.HasSuffix(path, "/projects/:project/console") && !slices.Contains(permissions, "jenkins.read") {
			continue
		}
		label := auditOperationNames[key].Label
		if label == "" && method != http.MethodGet {
			label = auditSuffixNames[path[strings.LastIndexByte(path, '/'):]].Label
		}
		visiblePages := []string{}
		for _, allowed := range policy.Pages {
			if _, visible := pages[allowed]; visible || allowed == "@anypage" {
				visiblePages = append(visiblePages, allowed)
			}
		}
		actions = append(actions, mcpPageAction{key, visiblePages, policy.Capability, label, mcpPageRequestGuide[key]})
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].ID < actions[j].ID })
	s.OK(c, gin.H{"clusterId": s.cfg.ClusterID, "pages": pages, "actions": actions})
}

var mcpPageRequestGuide = map[string]string{
	"GET /search": "query: q 为要查询的应用、Pod、端口或地址。",
	"GET /namespaces/:ns/workloads/:kind/:name/files":                             "query: source 可选 config（配置文件）、runtime（当前 Kubernetes 清单）或 template（发布模板）。",
	"GET /namespaces/:ns/workloads/:kind/:name/files/:fileId":                     "先用 files 列表取得同一应用、同一 source 的文件 ID。",
	"GET /namespaces/:ns/workloads/:kind/:name/kubernetes-access":                 "读取当前工作负载的 ServiceAccount、令牌挂载策略和 kubeconfig 引用。",
	"GET /namespaces/:ns/workloads/:kind/:name/nodeport-mappings":                 "读取指定环境实例的 workloadUID、容器端口和已分配的 NodePort。",
	"POST /namespaces/:ns/workloads/:kind/:name/nodeport-mappings":                "先读取应用端口映射并确认命名空间。body: workloadUID、targetPort（容器端口整数）、protocol（TCP、UDP、HTTP 或 HTTPS）。集群自动分配 NodePort。",
	"DELETE /namespaces/:ns/workloads/:kind/:name/nodeport-mappings/:service":     "先读取映射并核对应用、协议和 NodePort。path.service 与 query.uid 使用列表返回的 service 和 serviceUID。",
	"GET /clusters/:cid/jenkins/params":                                           "query: job 为服务台账关联的完整 Jenkins 任务名。",
	"GET /clusters/:cid/jenkins/release-context":                                  "query: job 为完整任务名，ns 为当前命名空间。返回最近一次发布的分支。",
	"GET /clusters/:cid/observability/logs":                                       "先查询 log-sources 取得 source。可用 keyword、traceId、pod、container、start、end、limit 筛选。",
	"POST /namespaces/:ns/workloads/:kind/:name/pods/:pod/restarts":               "请求只用于用户指定的当前 Pod。先读取工作负载实例列表，核对 Pod 及 UID。body: workloadUID、podUID、reason。",
	"POST /namespaces/:ns/workloads/:kind/:name/pods/:pod/deletions":              "先核对工作负载 UID、Pod UID、归属和失败状态。body: workloadUID、podUID、reason。",
	"POST /namespaces/:ns/workloads/:kind/:name/resource-plans":                   "先读 resources，body: revision、resources、reason、requestId。resources 使用读回的容器配置结构。",
	"POST /namespaces/:ns/workloads/:kind/:name/resource-changes":                 "先调用 resource-plans，核对资源请求与上限，将预检的 fingerprint 加入原请求后提交。",
	"POST /namespaces/:ns/workloads/:kind/:name/scheduling-plans":                 "先读 scheduling。body: targetNode、revision、reason、requestId。targetNode 为空表示自动调度。设置 fallback=true 表示优先使用指定节点，不可用时由 Kubernetes 选择其他合规工作节点。",
	"POST /namespaces/:ns/workloads/:kind/:name/scheduling-changes":               "先调用 scheduling-plans，核对工作节点和滚动更新计划，将预检的 fingerprint 加入原请求后提交。",
	"POST /namespaces/:ns/workloads/:kind/:name/environment-plans":                "优先使用 environment_get 与 environment_plan。先读取当前容器、变量值类型与 revision。",
	"POST /namespaces/:ns/workloads/:kind/:name/environment-changes":              "先预检并核对变量类型、Secret 引用和滚动更新。",
	"POST /namespaces/:ns/gateway-route-changes":                                  "先请求 gateway-route-plans，核对域名、路径、Service 和端口。body: action、spec、fingerprint、requestId。",
	"POST /clusters/:cid/jenkins/trigger":                                         "先查 Jenkins params 和 release-context。优先使用 release_plan / release_execute，或按网页流转提交 job、params、requestId 和 reason。",
	"POST /clusters/:cid/jenkins/rollback":                                        "先查询 rollback-options，再核对目标镜像摘要、工作负载 UID 和版本。",
	"GET /jobs/:id":                                                               "使用操作返回的 jobId 查询执行结果和阶段。",
	"PUT /namespaces/:ns/applications/:kind/:name/identity":                       "先读取 identity。body: displayName、revision。此操作编辑业务展示名。",
	"POST /namespaces/:ns/applications/:kind/:name/migration-plans":               "body: newName、displayName、keepAliases、reason。先核对资源迁移影响。",
	"POST /namespaces/:ns/applications/:kind/:name/migrations":                    "沿用迁移计划参数，加 fingerprint、requestId、confirmation。确认字段使用预检要求的名称。",
	"POST /namespaces/:ns/applications/:kind/:name/deletion-plans":                "body: reason。先核对将删除的应用、资源和关联项。",
	"POST /namespaces/:ns/applications/:kind/:name/deletions":                     "body: reason、fingerprint、requestId、confirmation。先完成 deletion-plans。",
	"POST /namespaces/:ns/applications/:kind/:name/configuration-plans":           "先读 configuration。body: binding、reason。绑定命名空间及配置项需和当前应用一致。",
	"POST /namespaces/:ns/applications/:kind/:name/configuration-changes":         "提交原 binding、reason、预检 fingerprint 和 requestId。",
	"POST /namespaces/:ns/applications/:kind/:name/publish-configuration-plans":   "先读 publish-configuration。body: settings、reason。",
	"POST /namespaces/:ns/applications/:kind/:name/publish-configuration-changes": "先预检，再带 settings、reason、fingerprint、requestId 提交。",
	"POST /namespaces/:ns/workloads/:kind/:name/power":                            "body: action（stop 或 resume）、workloadUID、expectedReplicas、requestId、reason。核对全部副本状态。",
	"POST /namespaces/:ns/workloads/:kind/:name/scale-plans":                      "body: replicas。核对扩缩容预检。",
	"POST /namespaces/:ns/workloads/:kind/:name/scale":                            "先读预检结果。body: replicas、reason。",
	"POST /namespaces/:ns/configmaps/:name/preview":                               "先读 ConfigMap。body: data（字符串键值对象）、reason。",
	"POST /namespaces/:ns/configmaps/:name/changes":                               "先预览配置差异。body: data（字符串键值对象）、reason。",
	"POST /namespaces/:ns/gateway-route-plans":                                    "先读 gateway-routes 获取服务和现有路由。body: action、spec。",
	"POST /clusters/:cid/nodes/:name/drain":                                       "先读取 drain-plan，核对可驱逐实例。body: reason。",
	"POST /clusters/:cid/environment-plans":                                       "body: envId、name、namespace、owner。先核对环境、存储及命名空间。",
	"POST /clusters/:cid/environments":                                            "先生成环境计划。body: envId、name、namespace、owner。",
}
