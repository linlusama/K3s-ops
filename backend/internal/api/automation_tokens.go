package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k8s.io/apimachinery/pkg/labels"
)

func init() {
	for _, route := range []string{"GET /me/mcp", "GET /me/mcp-tokens", "POST /me/mcp-tokens", "DELETE /me/mcp-tokens/:id"} {
		accessPolicies[route] = routePolicy{Pages: []string{"@authenticated"}}
	}
	for _, route := range []string{"GET /access/users/:name/mcp-tokens", "DELETE /access/users/:name/mcp-tokens/:id"} {
		accessPolicies[route] = routePolicy{Pages: []string{"access"}, Capability: "access.manage"}
	}
	for _, route := range []string{"GET /automation/whoami", "GET /automation/page-actions", "DELETE /automation/token", "GET /automation/apps", "GET /automation/apps/:ns/:kind/:name", "GET /automation/apps/:ns/:kind/:name/logs", "GET /automation/apps/:ns/:kind/:name/diagnostics", "GET /automation/apps/:ns/:kind/:name/release-options", "POST /automation/release-plans", "POST /automation/releases", "GET /automation/tasks/:id", "POST /automation/deployment-gate"} {
		accessPolicies[route] = routePolicy{Pages: []string{"@automation"}}
	}
	for _, route := range []string{"GET /automation/apps/:ns/:kind/:name/environment", "POST /automation/environment-plans", "POST /automation/environment-changes", "POST /automation/tasks/:id/stop-waiting", "GET /automation/apps/:ns/:kind/:name/log-diagnosis"} {
		accessPolicies[route] = routePolicy{Pages: []string{"@automation"}}
	}
}
func (s *Server) registerAutomation(api, web *gin.RouterGroup) {
	web.GET("/me/mcp", s.handleMCPOptions)
	web.GET("/me/mcp-tokens", s.handlePersonalList)
	web.POST("/me/mcp-tokens", s.handlePersonalCreate)
	web.DELETE("/me/mcp-tokens/:id", s.handlePersonalRevoke)
	web.GET("/access/users/:name/mcp-tokens", s.requirePerm("access.manage"), s.handleAdminPersonalList)
	web.DELETE("/access/users/:name/mcp-tokens/:id", s.requirePerm("access.manage"), s.handleAdminPersonalRevoke)
	group := api.Group("/automation", s.automationTransport(), s.personalAuthentication())
	group.GET("/whoami", s.handleAutomationWhoami)
	group.GET("/page-actions", s.handleMCPPageActions)
	group.DELETE("/token", s.handleAutomationSelfRevoke)
	group.GET("/apps", s.automationAction("applications.read"), s.handleAutomationApps)
	group.GET("/apps/:ns/:kind/:name", s.handleAutomationApp)
	group.GET("/apps/:ns/:kind/:name/logs", s.automationAction("logs.read"), s.handleAutomationLogs)
	group.GET("/apps/:ns/:kind/:name/log-diagnosis", s.automationAction("logs.read"), s.handleAutomationLogDiagnosis)
	group.GET("/apps/:ns/:kind/:name/environment", s.automationAction("config.read"), s.handleAutomationEnvironment)
	group.POST("/environment-plans", s.automationAction("applications.configure"), s.handleAutomationEnvironmentPlan)
	group.POST("/environment-changes", s.automationAction("applications.configure"), s.handleAutomationEnvironmentApply)
	group.POST("/tasks/:id/stop-waiting", s.automationAction("applications.configure"), s.handleAutomationEnvironmentStop)
	group.GET("/apps/:ns/:kind/:name/diagnostics", s.handleAutomationDiagnostics)
	group.GET("/apps/:ns/:kind/:name/release-options", s.automationAction("jenkins.read"), s.handleAutomationReleaseOptions)
	group.POST("/release-plans", s.automationAction("jenkins.trigger"), s.handleAutomationReleasePlan)
	group.POST("/releases", s.automationAction("jenkins.trigger"), s.handleAutomationReleaseExecute)
	group.GET("/tasks/:id", s.handleAutomationTask)
	api.POST("/automation/deployment-gate", s.automationTransport(), s.handleAutomationDeploymentGate)
}
func secureAutomation(s *Server, r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return false
	}
	ip := net.ParseIP(host)
	return s.cfg != nil && s.cfg.MCPTrustedLoopbackProxy && ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-Proto") == "https"
}
func (s *Server) automationSourceIP(r *http.Request) string {
	host, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil {
		return r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if s.cfg != nil && s.cfg.MCPTrustedLoopbackProxy && ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-Proto") == "https" {
		if real := net.ParseIP(r.Header.Get("X-Real-IP")); real != nil {
			return real.String()
		}
	}
	return host
}

func (s *Server) automationTransportAllowed(r *http.Request) bool {
	return secureAutomation(s, r) || s.cfg != nil && s.cfg.MCPAllowHTTP
}
func (s *Server) automationTransport() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.automationTransportAllowed(c.Request) {
			automationFail(c, 426, "HTTPS_REQUIRED", "个人 Token 接入需要 HTTPS，请使用平台的 MCP HTTPS 地址")
			c.Abort()
			return
		}
		c.Next()
	}
}
func automationFail(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": status, "type": code, "message": message, "retryable": status == 429 || status >= 500}})
}
func decodeAutomation(c *gin.Context, out any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64*1024)
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		automationFail(c, 400, "INVALID_INPUT", "参数格式无效或包含不支持的字段")
		return false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		automationFail(c, 400, "INVALID_INPUT", "请求只能包含一个 JSON 对象")
		return false
	}
	return true
}
func principal(c *gin.Context) auth.Principal {
	p, _ := c.Get("automationPrincipal")
	if p == nil {
		return auth.Principal{}
	}
	return p.(auth.Principal)
}
func (s *Server) personalAuthentication() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.identifyPersonal(c) {
			return
		}
		c.Next()
		s.auditPersonalRequest(c)
	}
}

func (s *Server) identifyPersonal(c *gin.Context) bool {
	p, err := s.auth.ValidatePersonal(bearerToken(c.Request))
	if err != nil {
		status, code := 401, "AUTHENTICATION_REQUIRED"
		if errors.Is(err, auth.ErrPersonalStore) {
			status, code = 503, "CREDENTIAL_STORE_UNAVAILABLE"
		}
		automationFail(c, status, code, err.Error())
		c.Abort()
		return false
	}
	if !s.automationRateLimit(p) {
		c.Header("Retry-After", "10")
		automationFail(c, 429, "RATE_LIMITED", "请求过于频繁，请稍后重试")
		c.Abort()
		return false
	}
	c.Set("automationPrincipal", p)
	c.Set("user", p.User.Username)
	c.Set("userId", p.User.ID)
	c.Set("role", string(p.User.Role))
	c.Header("Cache-Control", "no-store")
	return true
}

func (s *Server) auditPersonalRequest(c *gin.Context) {
	if s.audit != nil {
		p := principal(c)
		s.audit.Record(audit.Entry{Actor: p.User.Username, ActorUserID: p.User.ID, TokenID: p.Token.ID, Source: "mcp", Action: "mcp.request", Target: c.Request.URL.Path, Result: fmt.Sprint(c.Writer.Status()), SourceIP: s.automationSourceIP(c.Request)})
	}
}
func (s *Server) automationAction(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !principal(c).Can(action) {
			_ = s.recordAutomation(c, action, "denied", "", "", "")
			automationFail(c, 403, "INSUFFICIENT_SCOPE", "当前角色或 Token 未获此操作权限")
			c.Abort()
			return
		}
		c.Next()
	}
}
func (s *Server) recordAutomation(c *gin.Context, action, result, namespace, target, plan string) error {
	if s.audit == nil {
		return errors.New("审计存储未就绪")
	}
	p := principal(c)
	client := c.GetHeader("X-Ops-MCP-Client")
	if len(client) > 100 {
		client = client[:100]
	}
	return s.audit.RecordRequired(audit.Entry{Actor: p.User.Username, ActorUserID: p.User.ID, TokenID: p.Token.ID, Source: "mcp", Client: client, Action: action, Result: result, ClusterID: s.cfg.ClusterID, Namespace: namespace, Target: target, PlanID: plan, SourceIP: s.automationSourceIP(c.Request)})
}
func (s *Server) handleAutomationWhoami(c *gin.Context) {
	p := principal(c)
	s.OK(c, gin.H{"user": p.User, "token": p.Token, "actions": p.Actions, "roleScope": p.RoleScope, "clusterId": s.cfg.ClusterID, "protocol": "ops-automation-v1", "inheritsWebPermissions": p.Token.InheritWebPermissions})
}
func (s *Server) personalOwner(c *gin.Context) (auth.User, bool) {
	u, ok := s.auth.UserByName(actor(c))
	if !ok || u.Disabled {
		Fail(c, 401, "账号不可用")
		return u, false
	}
	return u, true
}
func (s *Server) handleMCPOptions(c *gin.Context) {
	u, ok := s.personalOwner(c)
	if !ok {
		return
	}
	granted := s.auth.Scope(u.Username)
	namespaces := []string{}
	if s.cache != nil && s.cache.Namespaces != nil {
		all, _ := s.cache.Namespaces.List(labels.Everything())
		for _, ns := range all {
			if granted.AllowsNamespace(ns.Name) {
				namespaces = append(namespaces, ns.Name)
			}
		}
	}
	options := s.scopeOptions()
	bs, _ := options["businesses"].([]string)
	businesses := []string{}
	for _, b := range bs {
		if granted.AllowsBusiness(b) {
			businesses = append(businesses, b)
		}
	}
	s.OK(c, gin.H{"user": u, "enabled": s.auth.CanUsePersonal(u.Username), "actions": s.auth.PersonalActionsFor(u.Username), "roleScope": granted, "namespaces": namespaces, "businesses": businesses, "clusterId": s.cfg.ClusterID, "publicURL": s.cfg.MCPPublicURL, "secure": secureAutomation(s, c.Request), "transportAllowed": s.automationTransportAllowed(c.Request), "defaultDays": 30, "maxDays": 90, "downloads": mcpDownloads(), "caURL": "/mcp/ca.pem"})
}
func (s *Server) handlePersonalList(c *gin.Context) {
	u, ok := s.personalOwner(c)
	if ok {
		c.Header("Cache-Control", "no-store")
		s.OK(c, s.auth.ListPersonal(u.ID))
	}
}
func (s *Server) requirePersonalMutation(c *gin.Context) bool {
	if !s.automationTransportAllowed(c.Request) {
		automationFail(c, 426, "HTTPS_REQUIRED", "请在 MCP HTTPS 入口管理个人 Token")
		return false
	}
	if origin := c.GetHeader("Origin"); origin != "" {
		u, e := url.Parse(origin)
		scheme := "http"
		if secureAutomation(s, c.Request) {
			scheme = "https"
		}
		if e != nil || u.Scheme != scheme || u.Host != c.Request.Host || u.User != nil {
			automationFail(c, 403, "ORIGIN_DENIED", "请求来源不匹配")
			return false
		}
	}
	// Credential management always needs a browser session bearer.
	if bearerToken(c.Request) == "" || principal(c).Token.ID != "" {
		automationFail(c, 403, "SESSION_HEADER_REQUIRED", "请重新登录后管理 Token")
		return false
	}
	return true
}
func (s *Server) handlePersonalCreate(c *gin.Context) {
	if !s.requirePersonalMutation(c) {
		return
	}
	u, ok := s.personalOwner(c)
	if !ok {
		return
	}
	if !s.auth.CanUsePersonal(u.Username) {
		Fail(c, 403, "当前账号没有已授权的业务页面")
		return
	}
	var req auth.CreatePersonalToken
	if !decodeAutomation(c, &req) {
		return
	}
	if len(req.Limits.Clusters) != 1 || req.Limits.Clusters[0] != s.cfg.ClusterID {
		Fail(c, 400, "请选择当前集群")
		return
	}
	for _, a := range req.Limits.Applications {
		if !s.auth.Scope(u.Username).AllowsApplication(a.Namespace, s.business(a.Namespace, a.Kind, a.Name), s.applicationType(a.Namespace, a.Kind, a.Name)) || !req.Limits.Scope.AllowsApplication(a.Namespace, s.business(a.Namespace, a.Kind, a.Name), s.applicationType(a.Namespace, a.Kind, a.Name)) {
			Fail(c, 403, "应用不在授权范围内")
			return
		}
	}
	if s.audit == nil || s.audit.RecordRequired(audit.Entry{Actor: u.Username, ActorUserID: u.ID, Source: "web", Action: "mcp.token.create", Result: "intent"}) != nil {
		Fail(c, 503, "审计存储不可用")
		return
	}
	t, raw, e := s.auth.CreatePersonal(u.Username, req)
	if e != nil {
		Fail(c, 400, "%s", e)
		return
	}
	c.Header("Cache-Control", "no-store")
	s.OK(c, gin.H{"record": t, "token": raw})
}
func (s *Server) revokePersonal(c *gin.Context, u auth.User) {
	if !s.requirePersonalMutation(c) {
		return
	}
	if s.audit == nil || s.audit.RecordRequired(audit.Entry{Actor: actor(c), TokenID: c.Param("id"), Target: u.ID, Source: "web", Action: "mcp.token.revoke", Result: "intent"}) != nil {
		Fail(c, 503, "审计存储不可用")
		return
	}
	if e := s.auth.RevokePersonal(c.Param("id"), u.ID); e != nil {
		Fail(c, 404, "Token 不存在")
		return
	}
	s.OK(c, gin.H{"ok": true})
}
func (s *Server) handlePersonalRevoke(c *gin.Context) {
	if u, ok := s.personalOwner(c); ok {
		s.revokePersonal(c, u)
	}
}
func (s *Server) handleAdminPersonalList(c *gin.Context) {
	u, ok := s.auth.UserByID(c.Param("name"))
	if !ok {
		Fail(c, 404, "账号不存在")
		return
	}
	s.OK(c, s.auth.ListPersonal(u.ID))
}
func (s *Server) handleAdminPersonalRevoke(c *gin.Context) {
	u, ok := s.auth.UserByID(c.Param("name"))
	if !ok {
		Fail(c, 404, "账号不存在")
		return
	}
	s.revokePersonal(c, u)
}

// A personal token may revoke only itself. No browser session or admin bypass.
func (s *Server) handleAutomationSelfRevoke(c *gin.Context) {
	p := principal(c)
	if e := s.recordAutomation(c, "mcp.token.revoke-self", "intent", "", p.Token.ID, ""); e != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "审计不可用，未撤销 Token")
		return
	}
	if e := s.auth.RevokePersonal(p.Token.ID, p.User.ID); e != nil {
		automationFail(c, 503, "CREDENTIAL_STORE_UNAVAILABLE", "Token 撤销未持久化")
		return
	}
	s.OK(c, gin.H{"revoked": true})
}
