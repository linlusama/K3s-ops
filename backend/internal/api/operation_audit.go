package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
)

// Deliberately decode only operation identifiers. Configuration values, SQL,
// passwords, headers, query strings and full request/response bodies are never
// copied into the audit trail.
type auditOperationInput struct {
	ID          string               `json:"id"`
	EnvID       string               `json:"envId"`
	DataID      string               `json:"dataId"`
	Business    string               `json:"business"`
	DisplayName string               `json:"displayName"`
	Namespace   string               `json:"namespace"`
	Kind        string               `json:"kind"`
	Name        string               `json:"name"`
	Username    string               `json:"username"`
	Job         string               `json:"job"`
	Action      string               `json:"action"`
	Replicas    *int32               `json:"replicas"`
	Spec        *auditOperationInput `json:"spec"`
}
type auditOperationName struct{ Action, Label, Category string }

var auditOperationNames = map[string]auditOperationName{
	"PUT /namespaces/:ns/directory/:kind/:name":                       {"directory.update", "编辑服务目录信息", "catalog"},
	"POST /auth/login":                                                {"auth.login", "登录平台", "auth"},
	"DELETE /auth/logout":                                             {"auth.logout", "退出登录", "auth"},
	"POST /access/users":                                              {"access.user.create", "创建账号", "access"},
	"PUT /access/users/:name":                                         {"access.user.update", "编辑账号与权限", "access"},
	"DELETE /access/users/:name":                                      {"access.user.delete", "删除账号", "access"},
	"POST /access/roles":                                              {"access.role.create", "创建角色", "access"},
	"PUT /access/roles/:id":                                           {"access.role.update", "编辑角色权限", "access"},
	"DELETE /access/roles/:id":                                        {"access.role.delete", "删除角色", "access"},
	"PUT /catalog":                                                    {"catalog.update", "编辑服务台账", "catalog"},
	"POST /release-records":                                           {"release-record.create", "新建发布单", "release-record"},
	"PUT /release-records/:id":                                        {"release-record.update", "编辑发布单", "release-record"},
	"POST /release-records/:id/sync":                                  {"release-record.sync", "同步发布结果", "release-record"},
	"POST /release-records/sql-audit":                                 {"release-record.sql-audit", "检查发布单 SQL", "release-record"},
	"POST /me/mcp-tokens":                                             {"mcp.token.create", "创建个人 MCP Token", "automation"},
	"DELETE /me/mcp-tokens/:id":                                       {"mcp.token.revoke", "撤销个人 MCP Token", "automation"},
	"DELETE /access/users/:name/mcp-tokens/:id":                       {"mcp.token.revoke", "撤销成员 MCP Token", "automation"},
	"POST /namespaces/:ns/secrets/:name/keys/:key/reveal":             {"secret.reveal", "复制密钥明文", "config"},
	"POST /namespaces/:ns/workloads/:kind/:name/files/:fileId/reveal": {"secret.reveal", "复制敏感配置明文", "config"},
	"POST /namespaces/:ns/workloads/:kind/:name/nodeport-mappings":    {"nodeport.create", "添加应用端口映射", "network"},
	"DELETE /namespaces/:ns/workloads/:kind/:name/nodeport-mappings/:service": {"nodeport.delete", "关闭应用端口映射", "network"},
}
var auditSuffixNames = map[string]auditOperationName{
	"/identity":                      {"application.rename", "修改应用展示名称", "application"},
	"/business-group":                {"application.business", "调整业务归属", "application"},
	"/migrations":                    {"application.migrate", "迁移应用资源名称", "application"},
	"/deletions":                     {"pod.delete", "删除失败 Pod", "pod"},
	"/restarts":                      {"pod.restart", "重启 Pod", "pod"},
	"/configuration-changes":         {"application.configure", "修改应用与 Nacos 配置", "config"},
	"/publish-configuration-changes": {"application.publish-config", "修改发布配置", "publish"},
	"/resource-changes":              {"application.resources", "修改容器资源额度", "pod"},
	"/scheduling-changes":            {"application.scheduling", "调整应用调度", "application"},
	"/environment-changes":           {"application.environment", "修改环境变量或重启应用", "config"},
	"/stop-waiting":                  {"application.stop-waiting", "停止等待实例就绪", "task"},
	"/scale":                         {"scale.execute", "调整副本数量", "pod"},
	"/restart":                       {"sts.restart", "滚动重启有状态应用", "pod"},
	"/changes":                       {"configmap.change", "修改集群配置", "config"},
	"/gateway-route-changes":         {"ingress.change", "变更网关路由", "network"},
	"/application-deployments":       {"application.create", "新建应用并生成流水线", "application"},
	"/jenkins/trigger":               {"jenkins.deploy", "发布应用", "publish"},
	"/jenkins/rollback":              {"jenkins.rollback", "回滚应用版本", "publish"},
	"/cordon":                        {"node.cordon", "封锁节点调度", "node"},
	"/uncordon":                      {"node.uncordon", "恢复节点调度", "node"},
	"/drain":                         {"node.drain", "排空节点", "node"},
	"/retire":                        {"node.retire", "退役节点", "node"},
	"/node-joins":                    {"node.join", "新增工作节点", "node"},
	"/environments":                  {"env.create", "创建业务环境", "environment"},
	"/freeze":                        {"env.freeze", "冻结环境", "environment"},
	"/unfreeze":                      {"env.unfreeze", "解除环境冻结", "environment"},
	"/information":                   {"env.information", "编辑环境信息", "environment"},
	"/cancel":                        {"job.cancel", "取消任务或发布", "task"},
	"/retry":                         {"job.retry", "重新执行任务", "task"},
	"/rollback":                      {"job.rollback", "回退任务变更", "task"},
	"/approve":                       {"job.approve", "通过任务审核", "task"},
	"/reject":                        {"job.reject", "拒绝任务审核", "task"},
	"/nacos/publish":                 {"nacos.publish", "发布 Nacos 配置", "config"},
	"/configs":                       {"nacos.publish", "发布 Nacos 配置", "config"},
}

func auditText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	r := []rune(strings.TrimSpace(s))
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return string(r)
}
func operationName(c *gin.Context, in auditOperationInput) auditOperationName {
	route := strings.TrimPrefix(c.FullPath(), "/api/v1")
	if name, ok := auditOperationNames[c.Request.Method+" "+route]; ok {
		return name
	}
	if strings.HasSuffix(route, "/power") {
		if in.Action == "resume" {
			return auditOperationName{"workload.resume", "恢复应用运行", "pod"}
		}
		return auditOperationName{"workload.stop", "停止应用全部 Pod", "pod"}
	}
	if strings.Contains(route, "/applications/") && strings.HasSuffix(route, "/deletions") {
		return auditOperationName{"application.delete", "删除应用及专属入口", "application"}
	}
	if strings.Contains(route, "/namespace-information/") {
		return auditOperationName{"namespace.information", "编辑名称空间信息", "environment"}
	}
	for suffix, name := range auditSuffixNames {
		if strings.HasSuffix(route, suffix) {
			return name
		}
	}
	return auditOperationName{"resource.update", "变更平台资源", "system"}
}
func shouldAuditOperation(c *gin.Context) bool {
	if !strings.HasPrefix(c.FullPath(), "/api/v1/") || strings.HasPrefix(c.FullPath(), "/api/v1/automation/") {
		return false
	}
	method := c.Request.Method
	if method != "POST" && method != "PUT" && method != "PATCH" && method != "DELETE" {
		return false
	}
	// These POSTs only read metric data or construct a preview. Avoid recording
	// background polling or a plan preview as a completed mutation.
	route := c.FullPath()
	if strings.HasSuffix(route, "/application-deployments/environment-requirements") {
		return false
	}
	return !(strings.HasSuffix(route, "-plans") || strings.HasSuffix(route, "/plans") || strings.HasSuffix(route, "/preview") || strings.HasSuffix(route, "/preflight") || strings.HasSuffix(route, "/endpoint-metrics"))
}
func operationInput(c *gin.Context) auditOperationInput {
	var in auditOperationInput
	if c.Request.Body == nil {
		return in
	}
	original := c.Request.Body
	raw, _ := io.ReadAll(io.LimitReader(original, 64*1024+1))
	c.Request.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(raw), original), original}
	if len(raw) <= 64*1024 {
		_ = json.Unmarshal(raw, &in)
	}
	return in
}
func (s *Server) operationBusiness(ns, kind, name string) string {
	if ns == "" || s.cat == nil || s.cache == nil {
		return ""
	}
	return s.business(ns, kind, name)
}
func (s *Server) operationAudit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.audit == nil || !shouldAuditOperation(c) {
			c.Next()
			return
		}
		started := time.Now()
		in := operationInput(c)
		meta := in
		if in.Spec != nil {
			meta = *in.Spec
		}
		ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
		if ns == "" {
			ns = meta.Namespace
		}
		if kind == "" {
			kind = meta.Kind
		}
		if name == "" {
			name = meta.Name
		}
		// Snapshot ownership before deletion or regrouping removes the live link.
		business := s.operationBusiness(ns, kind, name)
		previousName := ""
		if s.cat != nil && ns != "" {
			previousName = s.cat.Lookup(ns, kind, name).DisplayName
		}
		c.Next()
		actorName := actor(c)
		attempted := ""
		if actorName == "" {
			actorName = "未登录"
			if strings.HasSuffix(c.FullPath(), "/auth/login") {
				attempted = auditText(in.Username, 100)
			}
		}
		target := name
		if kind != "" && name != "" {
			target = kind + "/" + name
		}
		if c.Param("pod") != "" {
			target += " / pod/" + c.Param("pod")
		}
		if target == "" {
			target = in.Job
		}
		if target == "" {
			for _, key := range []string{"id", "envId", "changeId"} {
				if c.Param(key) != "" {
					target = c.Param(key)
					break
				}
			}
		}
		if strings.Contains(c.FullPath(), "/access/roles") {
			target = c.Param("id")
			if target == "" {
				target = in.ID
			}
		}
		if target == "" && in.EnvID != "" {
			target = "environment/" + in.EnvID
		}
		if target == "" && in.DataID != "" {
			target = "nacos/" + in.DataID
		}
		if target == "" && strings.Contains(c.FullPath(), "/access/users") {
			target = in.Username
		}
		if target == "" {
			target = strings.TrimPrefix(c.FullPath(), "/api/v1")
		}
		label := operationName(c, in)
		status := c.Writer.Status()
		result := "ok"
		summary := "操作已完成"
		if meta.Replicas != nil {
			summary = "目标副本数 " + strconv.Itoa(int(*meta.Replicas))
		}
		if in.Action == "stop" {
			summary = "停止当前环境全部副本，保留配置与数据"
		}
		if in.Action == "resume" {
			summary = "按停止前的副本数量恢复运行"
		}
		if label.Action == "application.business" {
			summary = business + " → " + s.operationBusiness(ns, kind, name)
		}
		if label.Action == "application.rename" {
			before, after := previousName, in.DisplayName
			if before == "" {
				before = name
			}
			if after == "" {
				after = name
			}
			summary = auditText(before, 80) + " → " + auditText(after, 80)
		}
		if label.Action == "application.create" && meta.Business != "" && status < 400 {
			business = auditText(meta.Business, 100)
		}
		if note := c.GetString("auditSummary"); note != "" {
			summary = auditText(note, 500)
		}
		jobID := c.GetString("auditJobID")
		if jobID == "" && (strings.Contains(c.FullPath(), "/jobs/:id/") || strings.Contains(c.FullPath(), "/jenkins/releases/:id/")) {
			jobID = c.Param("id")
		}
		if jobID == "" && c.Param("changeId") != "" {
			jobID = c.Param("changeId")
		}
		if jobID != "" {
			if s.jobs != nil {
				if task, ok := s.jobs.Get(jobID); ok {
					if ns == "" {
						ns = task.Namespace
						target = task.Target
					}
					if group, ok := task.Params["business"].(string); ok && group != "" {
						business = group
					}
					if business == "" {
						k, n := splitTarget(task.Target)
						business = s.operationBusiness(ns, k, n)
					}
				}
			}
			if s.releases != nil {
				if release, ok := s.releases.Get(jobID); ok {
					if ns == "" {
						ns = release.Namespace
					}
					if in.Job != "" || name == "" {
						target = release.Job
					}
					targets := s.linkedTargets(release.Job)
					if len(targets) == 1 {
						business = s.operationBusiness(targets[0].Namespace, targets[0].Kind, targets[0].Name)
					}
				}
			}
		}

		if status == 401 || status == 403 {
			result = "denied"
			summary = "身份验证未通过或没有操作权限"
		} else if status >= 400 {
			result = "failed"
			summary = "请求未成功，请核对操作对象与当前状态"
		} else if jobID != "" || label.Action == "jenkins.deploy" {
			result = "submitted"
			summary = "已提交执行；最终结果请查看关联任务"
			if jobID == "" {
				summary = "已提交 Jenkins 执行；最终结果请查看任务记录或流水线"
			}
		}
		var requestBytes [12]byte
		_, _ = rand.Read(requestBytes[:])
		requestID := "op-" + hex.EncodeToString(requestBytes[:])
		if business == "" && status < 400 {
			business = s.operationBusiness(ns, kind, name)
		}
		entry := audit.Entry{Event: "operation", Actor: actorName, AttemptedActor: attempted, Action: label.Action, Label: label.Label, Category: label.Category, ClusterID: s.cfg.ClusterID, Namespace: auditText(ns, 253), Business: business, ResourceKind: kind, Target: auditText(target, 500), Summary: summary, Result: result, Source: "web", SourceIP: audit.ClientIP(c.Request), RequestID: requestID, Method: c.Request.Method, Route: c.FullPath(), StatusCode: status, DurationMS: time.Since(started).Milliseconds(), JobID: jobID}
		if p := principal(c); p.Token.ID != "" {
			entry.Source, entry.ActorUserID, entry.TokenID = "mcp", p.User.ID, p.Token.ID
			entry.SourceIP = s.automationSourceIP(c.Request)
		}
		if err := s.audit.RecordRequired(entry); err != nil {
			log.Printf("operation audit persistence failed: %v", err)
		}
	}
}

// Extract only the public task reference from a normal envelope response.
// Never capture an auth response, secret value or arbitrary result payload.
func (s *Server) setAuditTask(c *gin.Context, data any) {
	value := reflect.ValueOf(data)
	if !value.IsValid() {
		return
	}
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return
		}
		value = value.Elem()
	}
	for _, key := range []string{"jobId", "id"} {
		id := ""
		if value.Kind() == reflect.Map && value.Type().Key().Kind() == reflect.String {
			v := value.MapIndex(reflect.ValueOf(key).Convert(value.Type().Key()))
			if v.IsValid() {
				if v.Kind() == reflect.Interface {
					v = v.Elem()
				}
				if v.IsValid() && v.Kind() == reflect.String {
					id = v.String()
				}
			}
		}
		if value.Kind() == reflect.Struct {
			field := "JobID"
			if key == "id" {
				field = "ID"
			}
			v := value.FieldByName(field)
			if v.IsValid() && v.Kind() == reflect.String {
				id = v.String()
			}
		}
		if id == "" {
			continue
		}
		if s.jobs != nil {
			if _, ok := s.jobs.Get(id); ok {
				c.Set("auditJobID", id)
				return
			}
		}
		if s.releases != nil {
			if _, ok := s.releases.Get(id); ok {
				c.Set("auditJobID", id)
				return
			}
		}
	}
}
