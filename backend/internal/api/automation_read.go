package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/logquery"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
)

type automationTarget struct {
	ClusterID string `json:"clusterId" jsonschema:"the exact Ops cluster ID"`
	Namespace string `json:"namespace" jsonschema:"target Kubernetes namespace"`
	Kind      string `json:"kind" jsonschema:"deployment or statefulset"`
	Name      string `json:"name" jsonschema:"exact application resource name"`
}

func (s *Server) autoTarget(c *gin.Context) automationTarget {
	id := c.Query("clusterId")
	if id == "" {
		id = s.cfg.ClusterID
	}
	return automationTarget{id, c.Param("ns"), c.Param("kind"), c.Param("name")}
}
func (s *Server) authorizeAutomationTarget(c *gin.Context, t automationTarget, actions ...string) bool {
	if t.ClusterID != s.cfg.ClusterID || len(validation.IsDNS1123Label(t.Namespace)) != 0 || len(validation.IsDNS1123Subdomain(t.Name)) != 0 || (t.Kind != "deployment" && t.Kind != "statefulset") {
		automationFail(c, 400, "INVALID_TARGET", "请指定当前集群中合法的命名空间、资源类型和应用名")
		return false
	}
	if !principal(c).AllowsAction("applications.read", t.ClusterID, t.Namespace, s.business(t.Namespace, t.Kind, t.Name), t.Kind, t.Name, s.applicationType(t.Namespace, t.Kind, t.Name)) {
		_ = s.recordAutomation(c, "resource.access", "denied", t.Namespace, t.Name, "")
		automationFail(c, 403, "RESOURCE_SCOPE_DENIED", "应用不在当前角色与 Token 的共同授权范围内")
		return false
	}
	for _, action := range actions {
		if !s.automationActionAllowed(c, t, action) {
			automationFail(c, 403, "RESOURCE_SCOPE_DENIED", "当前操作不在角色授予的业务与命名空间范围内")
			return false
		}
	}
	return true
}
func (s *Server) automationActionAllowed(c *gin.Context, t automationTarget, action string) bool {
	applicationType := s.applicationType(t.Namespace, t.Kind, t.Name)
	if action == "jenkins.trigger" || action == "jenkins.rollback" {
		var err error
		applicationType, err = s.freshApplicationType(c.Request.Context(), t.Namespace, t.Kind, t.Name)
		if err != nil {
			return false
		}
	}
	return principal(c).AllowsAction(action, t.ClusterID, t.Namespace, s.business(t.Namespace, t.Kind, t.Name), t.Kind, t.Name, applicationType)
}

type automationApp struct {
	automationTarget
	UID                string   `json:"uid"`
	Business           string   `json:"business"`
	Desired            int32    `json:"desired"`
	Ready              int32    `json:"ready"`
	Images             []string `json:"images"`
	TemplateHash       string   `json:"templateHash"`
	ObservedGeneration int64    `json:"observedGeneration"`
	Generation         int64    `json:"generation"`
	Resources          []gin.H  `json:"resources"`
}

func (s *Server) automationAppValue(t automationTarget, meta metav1.Object, spec corev1.PodTemplateSpec, replicas *int32, ready int32, generation int64) automationApp {
	a := automationApp{automationTarget: t, UID: string(meta.GetUID()), Business: s.business(t.Namespace, t.Kind, t.Name), Desired: 1, Ready: ready, Images: []string{}, TemplateHash: hashJSON(spec), ObservedGeneration: generation, Generation: meta.GetGeneration(), Resources: []gin.H{}}
	if replicas != nil {
		a.Desired = *replicas
	}
	for _, container := range spec.Spec.Containers {
		a.Images = append(a.Images, container.Image)
		a.Resources = append(a.Resources, gin.H{"container": container.Name, "requests": container.Resources.Requests, "limits": container.Resources.Limits})
	}
	return a
}
func (s *Server) readAutomationApp(ctx context.Context, t automationTarget, fresh bool) (automationApp, error) {
	if t.Kind == "deployment" {
		var d *appsv1.Deployment
		var err error
		if fresh && s.clientset != nil {
			d, err = s.clientset.AppsV1().Deployments(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
		} else if s.cache != nil && s.cache.Deployments != nil {
			d, err = s.cache.Deployments.Deployments(t.Namespace).Get(t.Name)
		} else {
			return automationApp{}, fmt.Errorf("集群缓存尚未就绪")
		}
		if err != nil {
			return automationApp{}, err
		}
		return s.automationAppValue(t, d, d.Spec.Template, d.Spec.Replicas, d.Status.ReadyReplicas, d.Status.ObservedGeneration), nil
	}
	var d *appsv1.StatefulSet
	var err error
	if fresh && s.clientset != nil {
		d, err = s.clientset.AppsV1().StatefulSets(t.Namespace).Get(ctx, t.Name, metav1.GetOptions{})
	} else if s.cache != nil && s.cache.StatefulSets != nil {
		d, err = s.cache.StatefulSets.StatefulSets(t.Namespace).Get(t.Name)
	} else {
		return automationApp{}, fmt.Errorf("集群缓存尚未就绪")
	}
	if err != nil {
		return automationApp{}, err
	}
	return s.automationAppValue(t, d, d.Spec.Template, d.Spec.Replicas, d.Status.ReadyReplicas, d.Status.ObservedGeneration), nil
}
func (s *Server) handleAutomationApps(c *gin.Context) {
	if s.cache == nil || s.cache.Deployments == nil {
		automationFail(c, 503, "CLUSTER_UNAVAILABLE", "集群缓存尚未就绪")
		return
	}
	if id := c.Query("clusterId"); id != "" && id != s.cfg.ClusterID {
		automationFail(c, 403, "RESOURCE_SCOPE_DENIED", "集群未授权")
		return
	}
	rows := []automationApp{}
	p := principal(c)
	ns := c.Query("namespace")
	keyword := strings.ToLower(c.Query("keyword"))
	add := func(t automationTarget, meta metav1.Object, spec corev1.PodTemplateSpec, replicas *int32, ready int32, generation int64) {
		if ns != "" && ns != t.Namespace || keyword != "" && !strings.Contains(strings.ToLower(t.Name), keyword) {
			return
		}
		if p.Allows(t.ClusterID, t.Namespace, s.business(t.Namespace, t.Kind, t.Name), t.Kind, t.Name, s.applicationType(t.Namespace, t.Kind, t.Name)) {
			rows = append(rows, s.automationAppValue(t, meta, spec, replicas, ready, generation))
		}
	}
	deps, e := s.cache.Deployments.List(labels.Everything())
	if e != nil {
		automationFail(c, 503, "CLUSTER_UNAVAILABLE", "应用列表暂不可用")
		return
	}
	for _, d := range deps {
		add(automationTarget{s.cfg.ClusterID, d.Namespace, "deployment", d.Name}, d, d.Spec.Template, d.Spec.Replicas, d.Status.ReadyReplicas, d.Status.ObservedGeneration)
	}
	if s.cache.StatefulSets != nil {
		vs, _ := s.cache.StatefulSets.List(labels.Everything())
		for _, d := range vs {
			add(automationTarget{s.cfg.ClusterID, d.Namespace, "statefulset", d.Name}, d, d.Spec.Template, d.Spec.Replicas, d.Status.ReadyReplicas, d.Status.ObservedGeneration)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Namespace+"/"+rows[i].Name < rows[j].Namespace+"/"+rows[j].Name })
	if len(rows) > 500 {
		rows = rows[:500]
	}
	s.OK(c, gin.H{"applications": rows, "sampledAt": time.Now().UTC(), "limit": 500})
}
func (s *Server) handleAutomationApp(c *gin.Context) {
	t := s.autoTarget(c)
	if !s.authorizeAutomationTarget(c, t) {
		return
	}
	a, e := s.readAutomationApp(c.Request.Context(), t, false)
	if e != nil {
		automationFail(c, 404, "APPLICATION_UNAVAILABLE", "应用不存在或缓存尚未同步")
		return
	}
	s.OK(c, a)
}

type automationCapture struct {
	gin.ResponseWriter
	body     bytes.Buffer
	status   int
	tooLarge bool
}

func (w *automationCapture) WriteHeader(code int) { w.status = code }
func (w *automationCapture) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.body.Len()+len(data) > 2*1024*1024 {
		w.tooLarge = true
	} else {
		_, _ = w.body.Write(data)
	}
	return len(data), nil
}
func (w *automationCapture) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *automationCapture) WriteHeaderNow()                   {}

var automationBearer = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
var automationPAT = regexp.MustCompile(`ops_pat_[a-f0-9]{24}_[a-f0-9]{64}`)
var automationPairs = regexp.MustCompile(`(?i)(["']?(?:password|passwd|pwd|secret|accessKeySecret|authorization|cookie|token|api[-_]?key)["']?\s*[:=]\s*)("(?:\\.|[^"\\])*"|'[^']*'|[^\s,;]+)`)
var automationPhone = regexp.MustCompile(`\b(1[3-9][0-9])[0-9]{4}([0-9]{4})\b`)

func redactAutomationString(s string) string {
	s = automationPAT.ReplaceAllString(s, "[REDACTED]")
	s = automationBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = automationPairs.ReplaceAllString(s, "${1}[REDACTED]")
	return automationPhone.ReplaceAllString(s, "${1}****${2}")
}
func redactAutomationValue(v any) any {
	switch x := v.(type) {
	case string:
		return redactAutomationString(x)
	case []any:
		for i := range x {
			x[i] = redactAutomationValue(x[i])
		}
	case map[string]any:
		for k, value := range x {
			normalized := strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.ToLower(k))
			switch {
			case strings.HasSuffix(normalized, "password") || strings.HasSuffix(normalized, "passwd") || strings.HasSuffix(normalized, "pwd") || strings.HasSuffix(normalized, "secret") || strings.HasSuffix(normalized, "authorization") || strings.HasSuffix(normalized, "cookie") || strings.HasSuffix(normalized, "token") || strings.HasSuffix(normalized, "apikey"):
				x[k] = "[REDACTED]"
			default:
				x[k] = redactAutomationValue(value)
			}
		}
	}
	return v
}
func (s *Server) handleAutomationLogs(c *gin.Context) {
	t := s.autoTarget(c)
	if !s.authorizeAutomationTarget(c, t, "logs.read") {
		return
	}
	if !principal(c).Can("logs.read") {
		automationFail(c, 403, "INSUFFICIENT_SCOPE", "日志读取未授权")
		return
	}
	allowed := []string{"clusterId", "keyword", "traceId", "level", "fields", "range", "start", "end", "pod", "container", "previous"}
	q := c.Request.URL.Query()
	for key := range q {
		if !slices.Contains(allowed, key) {
			automationFail(c, 400, "INVALID_INPUT", "日志查询包含不支持的字段")
			return
		}
	}
	rangeValue := q.Get("range")
	if rangeValue == "" {
		q.Set("range", "15m")
	}
	window, e := logquery.ParseTimeWindow(q.Get("range"), q.Get("start"), q.Get("end"), time.Now())
	if e != nil {
		automationFail(c, 400, "INVALID_INPUT", e.Error())
		return
	}
	if window.Start == nil || time.Since(*window.Start) > 24*time.Hour || window.End != nil && window.End.Sub(*window.Start) > 24*time.Hour {
		automationFail(c, 400, "LOG_WINDOW_TOO_LARGE", "MCP 单次日志查询时间跨度和回溯范围均不能超过 24 小时")
		return
	}
	q.Set("source", t.Namespace+"/"+t.Kind+"/"+t.Name)
	q.Set("ns", t.Namespace)
	q.Set("tailLines", "200")

	// Explicit target authorization above enforces application-level limits;
	// the existing reader additionally filters all sources by the live role.
	grant := principal(c).RoleScope
	view := *s
	if grant.Restricted() {
		view.scope = s.newRequestScope(grant)
		if s.cache != nil {
			view.cache = s.cache.Filter(view.scope.allowed)
		}
		if s.cat != nil {
			view.cat = s.cat.Filter(view.scope.entry)
		}
	} else {
		view.scope = nil
	}
	// Gin caches Query() on the context. A fresh child context is required
	// after adding the server-controlled source; changing RawQuery alone would
	// retain the caller's cached source/namespace values.
	child := c.Copy()
	child.Request = c.Request.Clone(c.Request.Context())
	child.Request.URL.RawQuery = q.Encode()
	child.Set("scopedServer", &view)
	captured := &automationCapture{ResponseWriter: c.Writer}
	child.Writer = captured
	s.handleLogQuery(child)
	if captured.tooLarge {
		automationFail(c, 413, "LOG_RESULT_TOO_LARGE", "日志结果过大，请缩小时间范围或添加条件")
		return
	}
	var payload any
	if json.Unmarshal(captured.body.Bytes(), &payload) != nil {
		automationFail(c, 503, "LOG_QUERY_UNAVAILABLE", "日志读取未返回有效结果")
		return
	}
	if captured.status == 0 {
		captured.status = 200
	}
	c.JSON(captured.status, redactAutomationValue(payload))
}
func (s *Server) handleAutomationDiagnostics(c *gin.Context) {
	t := s.autoTarget(c)
	if !s.authorizeAutomationTarget(c, t) {
		return
	}
	a, e := s.readAutomationApp(c.Request.Context(), t, false)
	if e != nil {
		automationFail(c, 404, "APPLICATION_UNAVAILABLE", "应用不存在或缓存未同步")
		return
	}
	pods := []gin.H{}
	events := []gin.H{}
	issues := []string{}
	partial := []string{}
	var metricSnapshot *k8s.MetricsSnapshot
	if s.metrics != nil {
		metricSnapshot = s.metrics.Snapshot()
	}
	if !metricSnapshot.Fresh() {
		partial = append(partial, "资源使用指标暂无有效快照；配置的 requests/limits 不代表实际使用量")
	}
	if s.cache != nil && s.cache.Pods != nil {
		vs, _ := s.cache.Pods.Pods(t.Namespace).List(labels.Everything())
		for _, p := range vs {
			k, n, ok := s.cache.OwningWorkload(p)
			if !ok || k != t.Kind || n != t.Name {
				continue
			}
			containers := []gin.H{}
			for _, cs := range p.Status.ContainerStatuses {
				entry := gin.H{"name": cs.Name, "ready": cs.Ready, "restarts": cs.RestartCount}
				if cs.State.Waiting != nil {
					entry["waitingReason"] = cs.State.Waiting.Reason
					entry["message"] = redactAutomationString(cs.State.Waiting.Message)
					issues = append(issues, cs.State.Waiting.Reason)
				}
				if cs.LastTerminationState.Terminated != nil {
					entry["lastExitCode"] = cs.LastTerminationState.Terminated.ExitCode
					entry["lastExitReason"] = cs.LastTerminationState.Terminated.Reason
				}
				containers = append(containers, entry)
			}
			pod := gin.H{"name": p.Name, "phase": p.Status.Phase, "node": p.Spec.NodeName, "containers": containers}
			if metricSnapshot.Fresh() {
				if cpu, mem, ok := metricSnapshot.PodUsage(p.Namespace, p.Name); ok {
					pod["usage"] = gin.H{"cpuMillicores": cpu, "memoryBytes": mem, "sampledAt": metricSnapshot.SampledAt}
				} else {
					partial = append(partial, "Pod "+p.Name+" 缺少使用量指标")
				}
			}
			pods = append(pods, pod)
		}
	} else {
		partial = append(partial, "Pod 缓存未就绪")
	}
	if s.cache != nil && s.cache.Events != nil {
		all, _ := s.cache.Events.Events(t.Namespace).List(labels.Everything())
		names := map[string]bool{t.Name: true}
		for _, p := range pods {
			names[p["name"].(string)] = true
		}
		for _, ev := range all {
			if names[ev.Regarding.Name] {
				events = append(events, gin.H{"reason": ev.Reason, "type": ev.Type, "message": redactAutomationString(ev.Note), "time": ev.EventTime})
			}
		}
	} else {
		partial = append(partial, "事件缓存未就绪")
	}
	if a.Ready < a.Desired {
		issues = append(issues, "副本未全部就绪")
	}
	if !s.automationActionAllowed(c, t, "logs.read") {
		partial = append(partial, "日志读取未授权")
	}
	s.OK(c, gin.H{"application": a, "pods": pods, "events": events, "observations": issues, "partial": len(partial) > 0, "missingEvidence": partial, "sampledAt": time.Now().UTC(), "logReadAllowed": s.automationActionAllowed(c, t, "logs.read"), "analysisBoundary": "仅返回已采集事实；请结合时间范围日志进一步判断，不据此自动执行未授权修复"})
}
