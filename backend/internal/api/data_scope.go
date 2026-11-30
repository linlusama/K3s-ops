package api

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

type requestScope struct {
	root    *Server
	grant   *auth.DataScope
	objects map[string]bool
}

func objectKey(kind, ns, name string) string { return strings.ToLower(kind) + "/" + ns + "/" + name }
func (s *Server) forRequest(c *gin.Context) *Server {
	if v, ok := c.Get("scopedServer"); ok {
		return v.(*Server)
	}
	return s
}
func (s *Server) business(ns, kind, name string) string {
	return catalogBusiness(s.cat.Lookup(ns, kind, name), name)
}
func catalogBusiness(e catalog.Entry, name string) string {
	if e.BusinessGroup != "" {
		return e.BusinessGroup
	}
	folder := strings.ToLower(strings.Split(normalizeJobPath(e.JenkinsJob), "/")[0])
	folders := map[string]string{"common": "common", "public": "common", "groupaccount": "common", "courseapp": "cyan", "shopapp": "gold", "portalapp": "orange", "supportapp": "red", "educhain": "educhain", "cui": "cui", "learningcenter": "learning", "demo": "study", "distribution": "distribution", "python": "python"}
	if b := folders[folder]; b != "" {
		return b
	}
	for _, rule := range businessNameRules {
		if rule.pattern.MatchString(strings.ToLower(name)) {
			return rule.group
		}
	}
	return "unassigned"
}

var businessNameRules = []struct {
	pattern *regexp.Regexp
	group   string
}{
	{regexp.MustCompile(`^(mysql|redis|nacos|xxl-job|xxljob|elasticsearch|etcd|mongodb|clickhouse|milvus|tempo|minio|kafka|rabbitmq|rocketmq|zookeeper)(-|$)`), "middleware"},
	{regexp.MustCompile(`(^|-)(postgres|postgresql)(-|$)`), "middleware"},
	{regexp.MustCompile(`^(paddleocr|tesseract)(-|$)`), "python"},
	{regexp.MustCompile(`^(skywalking|prometheus|grafana|alertmanager|loki|otel)(-|$)`), "platform"},
	{regexp.MustCompile(`^cui-edu(-|$)`), "educhain"},
	{regexp.MustCompile(`^(courseapp|course-app)(-|$)`), "cyan"},
	{regexp.MustCompile(`^(shopapp|shop-app|shop-app)(-|$)`), "gold"},
	{regexp.MustCompile(`^(orange|oem)(-|$)`), "orange"},
	{regexp.MustCompile(`^(supportapp|support-app)(-|$)`), "red"},
	{regexp.MustCompile(`^(educhain|edu-chain)(-|$)`), "educhain"},
	{regexp.MustCompile(`^cui(-|$)`), "cui"},
	{regexp.MustCompile(`^(learningcenter|learning-center)(-|$)`), "learning"},
	{regexp.MustCompile(`^(studyapp|study-app)(-|$)`), "study"},
	{regexp.MustCompile(`^adms(-|$)`), "distribution"},
	{regexp.MustCompile(`^(groupcenter|group-center|user-center|message-center)(-|$)`), "common"},
	{regexp.MustCompile(`^(k3s-ops|coredns|traefik|metrics-server|local-path)(-|$)`), "platform"},
}

func (s *Server) newRequestScope(grant *auth.DataScope) *requestScope {
	q := &requestScope{root: s, grant: grant, objects: map[string]bool{}}
	if s.cache == nil {
		return q
	}
	refs := map[string][]bool{}
	addRef := func(kind, ns, name string, allowed bool) {
		if name != "" {
			k := objectKey(kind, ns, name)
			refs[k] = append(refs[k], allowed)
		}
	}
	podRefs := func(ns string, p corev1.PodSpec, allowed bool) {
		for _, v := range p.Volumes {
			if v.ConfigMap != nil {
				addRef("configmap", ns, v.ConfigMap.Name, allowed)
			}
			if v.Secret != nil {
				addRef("secret", ns, v.Secret.SecretName, allowed)
			}
			if v.PersistentVolumeClaim != nil {
				addRef("persistentvolumeclaim", ns, v.PersistentVolumeClaim.ClaimName, allowed)
			}
			if v.Projected != nil {
				for _, v := range v.Projected.Sources {
					if v.ConfigMap != nil {
						addRef("configmap", ns, v.ConfigMap.Name, allowed)
					}
					if v.Secret != nil {
						addRef("secret", ns, v.Secret.Name, allowed)
					}
				}
			}
		}
		for _, c := range append(append([]corev1.Container{}, p.Containers...), p.InitContainers...) {
			for _, e := range c.EnvFrom {
				if e.ConfigMapRef != nil {
					addRef("configmap", ns, e.ConfigMapRef.Name, allowed)
				}
				if e.SecretRef != nil {
					addRef("secret", ns, e.SecretRef.Name, allowed)
				}
			}
			for _, e := range c.Env {
				if e.ValueFrom != nil {
					if e.ValueFrom.ConfigMapKeyRef != nil {
						addRef("configmap", ns, e.ValueFrom.ConfigMapKeyRef.Name, allowed)
					}
					if e.ValueFrom.SecretKeyRef != nil {
						addRef("secret", ns, e.ValueFrom.SecretKeyRef.Name, allowed)
					}
				}
			}
		}
		for _, r := range p.ImagePullSecrets {
			addRef("secret", ns, r.Name, allowed)
		}
	}
	workload := func(kind, ns, name string, p corev1.PodSpec) {
		allowed := grant.AllowsApplication(ns, s.business(ns, kind, name), s.applicationType(ns, kind, name))
		q.objects[objectKey(kind, ns, name)] = allowed
		podRefs(ns, p, allowed)
	}
	if s.cache.Deployments != nil {
		vs, _ := s.cache.Deployments.List(labels.Everything())
		for _, v := range vs {
			workload("deployment", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if s.cache.StatefulSets != nil {
		vs, _ := s.cache.StatefulSets.List(labels.Everything())
		for _, v := range vs {
			workload("statefulset", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if s.cache.DaemonSets != nil {
		vs, _ := s.cache.DaemonSets.List(labels.Everything())
		for _, v := range vs {
			workload("daemonset", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if s.cache.ReplicaSets != nil {
		vs, _ := s.cache.ReplicaSets.List(labels.Everything())
		for _, v := range vs {
			ok := false
			for _, o := range v.OwnerReferences {
				if o.Controller != nil && *o.Controller && o.Kind == "Deployment" {
					ok = q.allowed("deployment", v.Namespace, o.Name)
				}
			}
			q.objects[objectKey("replicaset", v.Namespace, v.Name)] = ok
			podRefs(v.Namespace, v.Spec.Template.Spec, ok)
		}
	}
	if s.cache.Pods != nil {
		for _, v := range s.cache.AllPods() {
			kind, name, owned := s.cache.OwningWorkload(v)
			ok := owned && q.allowed(kind, v.Namespace, name)
			if grant.AllowsAllBusinesses(v.Namespace) {
				ok = grant.AllowsNamespace(v.Namespace)
			}
			q.objects[objectKey("pod", v.Namespace, v.Name)] = ok
			podRefs(v.Namespace, v.Spec, ok)
		}
	}
	for k, owners := range refs {
		ok := len(owners) > 0
		for _, v := range owners {
			ok = ok && v
		}
		q.objects[k] = ok
	}
	if s.cache.Services != nil {
		vs, _ := s.cache.Services.List(labels.Everything())
		for _, v := range vs {
			owners := s.serviceWorkloads(v.Namespace, v.Spec.Selector)
			ok := len(owners) > 0
			for _, o := range owners {
				ok = ok && q.allowed(strings.SplitN(o, "/", 2)[0], v.Namespace, strings.SplitN(o, "/", 2)[1])
			}
			if len(v.Spec.Selector) > 0 && s.cache.Pods != nil {
				selector := labels.SelectorFromSet(v.Spec.Selector)
				for _, p := range s.cache.PodsIn(v.Namespace) {
					if selector.Matches(labels.Set(p.Labels)) {
						ok = ok && q.allowed("pod", v.Namespace, p.Name)
					}
				}
			}
			q.objects[objectKey("service", v.Namespace, v.Name)] = ok
		}
	}
	if s.cache.Ingresses != nil {
		vs, _ := s.cache.Ingresses.List(labels.Everything())
		tlsOwners := map[string][]bool{}
		for _, v := range vs {
			ok := true
			count := 0
			if v.Spec.DefaultBackend != nil {
				b := v.Spec.DefaultBackend.Service
				if b == nil {
					ok = false
				} else {
					count++
					ok = ok && q.allowed("service", v.Namespace, b.Name)
				}
			}
			for _, r := range v.Spec.Rules {
				if r.HTTP != nil {
					for _, p := range r.HTTP.Paths {
						if p.Backend.Service == nil {
							ok = false
						} else {
							count++
							ok = ok && q.allowed("service", v.Namespace, p.Backend.Service.Name)
						}
					}
				}
			}
			q.objects[objectKey("ingress", v.Namespace, v.Name)] = ok && count > 0
			for _, tls := range v.Spec.TLS {
				if tls.SecretName != "" {
					key := objectKey("secret", v.Namespace, tls.SecretName)
					tlsOwners[key] = append(tlsOwners[key], ok && count > 0)
				}
			}
		}
		for key, owners := range tlsOwners {
			allowed := true
			for _, owner := range owners {
				allowed = allowed && owner
			}
			if existing, present := q.objects[key]; present {
				allowed = allowed && existing
			}
			q.objects[key] = allowed
		}
	}
	if s.cache.Events != nil {
		vs, _ := s.cache.Events.List(labels.Everything())
		for _, v := range vs {
			r := v.Regarding
			ok := q.allowed(strings.ToLower(r.Kind), r.Namespace, r.Name)
			if v.Related != nil {
				r = *v.Related
				ok = ok && q.allowed(strings.ToLower(r.Kind), r.Namespace, r.Name)
			}
			q.objects[objectKey("event", v.Namespace, v.Name)] = ok
		}
	}
	return q
}
func (q *requestScope) allowed(kind, ns, name string) bool {
	if kind == "namespace" {
		return q.grant.AllowsNamespace(name)
	}
	if ns == "" || !q.grant.AllowsNamespace(ns) {
		return false
	}
	if kind != "event" && q.grant.AllowsAllBusinesses(ns) {
		return true
	}
	return q.objects[objectKey(kind, ns, name)]
}
func (q *requestScope) entry(e catalog.Entry) bool {
	return q.grant.AllowsApplication(e.Namespace, q.root.business(e.Namespace, e.Kind, e.Name), q.root.applicationType(e.Namespace, e.Kind, e.Name))
}
func (q *requestScope) job(name string) bool {
	entries := q.root.linkedTargets(normalizeJobPath(name))
	if len(entries) == 0 {
		return false
	}
	for _, e := range entries {
		if !q.entry(e) {
			return false
		}
	}
	return true
}
func (s *Server) allowedJob(name string) bool { return s.scope == nil || s.scope.job(name) }
func (s *Server) allowedRelease(r releases.Record) bool {
	if s.scope == nil {
		return true
	}
	if len(r.Before) == 0 || r.WorkloadImage == "" && !s.scope.job(r.Job) {
		return false
	}
	for _, t := range append(append([]releases.Target{}, r.Before...), r.After...) {
		if !s.scope.allowed("deployment", t.Namespace, t.Name) {
			return false
		}
	}
	return true
}
func (s *Server) allowedTask(j *jobstore.Job) bool {
	if s.scope == nil {
		return true
	}
	kind, name := splitTarget(j.Target)
	switch j.Type {
	case "application-create", "application-config", "application-environment", "application-resources", schedulingJobType, "application-publish-config", "application-delete", "application-migrate", "ingress-change":
		business, _ := j.Params["business"].(string)
		return s.scope.grant.AllowsApplication(j.Namespace, business, s.applicationType(j.Namespace, kind, name))
	case "workload-power", "scale", "sts-restart", "configmap-change":
		return s.scope.allowed(kind, j.Namespace, name)
	}
	return false
}
func (s *Server) dataAuthorization() gin.HandlerFunc {
	return func(c *gin.Context) {
		grant := s.accessScope(c)
		if !grant.Restricted() {
			c.Next()
			return
		}
		path := c.FullPath()
		if strings.HasPrefix(path, "/api/v1/auth/") {
			c.Next()
			return
		}
		deny := func() {
			Fail(c, 403, "该资源或操作不在当前角色的业务与命名空间授权范围内")
			c.Abort()
		}
		// A restricted role never receives global integrations or global mutation access.
		for _, part := range []string{"/nodes", "/node-", "/nacos", "/prometheus", "/plugins", "/middleware/health", "/metrics/history", "/alerts", "/environment-plans", "/environments/"} {
			// A per-workload environment preview is distinct from global environment creation.
			if part == "/environment-plans" && path == "/api/v1/namespaces/:ns/workloads/:kind/:name/environment-plans" {
				continue
			}
			if strings.Contains(path, part) {
				deny()
				return
			}
		}
		if (c.Request.Method != "GET" && path == "/api/v1/catalog") || (c.Request.Method != "GET" && strings.HasSuffix(path, "/environments")) {
			deny()
			return
		}
		if ns := c.Query("ns"); ns != "" && !grant.AllowsNamespace(ns) {
			deny()
			return
		}
		q := s.newRequestScope(grant)
		view := *s
		view.scope = q
		if s.cache != nil {
			view.cache = s.cache.Filter(q.allowed)
		}
		if s.cat != nil {
			view.cat = s.cat.Filter(q.entry)
		}
		if s.reg != nil {
			view.reg = s.reg.Filter(grant.AllowsNamespace)
		}
		c.Set("scopedServer", &view)
		if ns := c.Param("ns"); ns != "" {
			if !grant.AllowsNamespace(ns) {
				deny()
				return
			}
			kind, name := "", c.Param("name")
			switch {
			case strings.Contains(path, "/workloads/:kind/:name"):
				kind = c.Param("kind")
			case strings.HasSuffix(path, "/applications/:kind/:name/backend-interfaces"),
				strings.Contains(path, "/applications/:kind/:name/history"):
				kind = c.Param("kind")
			case strings.Contains(path, "/statefulsets/:name"):
				kind = "statefulset"
			case strings.Contains(path, "/pods/:pod"):
				kind = "pod"
				name = c.Param("pod")
			case strings.Contains(path, "/configmaps/:name"):
				kind = "configmap"
			case strings.Contains(path, "/secrets/:name"):
				kind = "secret"
			}
			if kind != "" && !q.allowed(kind, ns, name) {
				deny()
				return
			}
		}
		if strings.HasPrefix(path, "/api/v1/jobs/:id") {
			j, ok := s.jobs.Get(c.Param("id"))
			if !ok || !view.allowedTask(j) {
				deny()
				return
			}
		}
		if strings.HasSuffix(path, "/jenkins/releases/:id") || strings.HasSuffix(path, "/jenkins/releases/:id/cancel") {
			r, ok := s.releases.Get(c.Param("id"))
			if !ok || !view.allowedRelease(r) {
				deny()
				return
			}
		}
		if strings.Contains(path, "/jenkins/") {
			job := c.Query("job")
			if c.Request.Method == "POST" {
				raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 1024*1024+1))
				if err != nil || len(raw) > 1024*1024 {
					deny()
					return
				}
				c.Request.Body = io.NopCloser(bytes.NewReader(raw))
				var req struct {
					Job       string            `json:"job"`
					Namespace string            `json:"namespace"`
					Name      string            `json:"name"`
					Params    map[string]string `json:"params"`
				}
				if json.Unmarshal(raw, &req) != nil {
					deny()
					return
				}
				job = req.Job
				if req.Namespace != "" && !q.allowed("deployment", req.Namespace, req.Name) {
					deny()
					return
				}
				if strings.HasSuffix(path, "/trigger") && !view.validScopedParams(job, req.Params) {
					deny()
					return
				}
			}
			if job != "" && !q.job(job) {
				deny()
				return
			}
			if strings.HasSuffix(path, "/release-status") && c.Query("queue") != "" { // Queue URLs are global IDs; require an authorized persisted record.
				found := false
				if s.releases != nil {
					for _, r := range s.releases.List() {
						if r.QueueURL == c.Query("queue") && normalizeJobPath(r.Job) == normalizeJobPath(job) && view.allowedRelease(r) {
							found = true
							break
						}
					}
				}
				if !found {
					deny()
					return
				}
			}
		}
		// Explicit allowlist: additions must be reviewed before scoped accounts can call them.
		if !scopeRouteSupported(path, c.Request.Method) {
			deny()
			return
		}
		c.Next()
	}
}
func scopeRouteSupported(path, method string) bool {
	// These handlers bind ownership to the current browser identity and validate
	// requested token ceilings against the live role; no global data is returned.
	switch method + " " + path {
	case "GET /api/v1/me/mcp", "GET /api/v1/me/mcp-tokens", "POST /api/v1/me/mcp-tokens", "DELETE /api/v1/me/mcp-tokens/:id":
		return true
	}

	if method == "GET" && (path == "/api/v1/clusters/:cid/observability/log-sources" || path == "/api/v1/clusters/:cid/observability/logs" || path == "/api/v1/clusters/:cid/observability/logs/export") {
		return true
	}
	switch method + " " + path {
	case "GET /api/v1/clusters/:cid/application-deployments",
		"GET /api/v1/clusters/:cid/application-deployments/options",
		"POST /api/v1/clusters/:cid/application-deployments/environment-requirements",
		"POST /api/v1/clusters/:cid/application-deployments/plans",
		"POST /api/v1/clusters/:cid/application-deployments":
		return true
	}
	if strings.HasPrefix(path, "/api/v1/namespaces/:ns/") {
		suffix := strings.TrimPrefix(path, "/api/v1/namespaces/:ns/")
		if suffix == "directory/:kind/:name" && (method == "GET" || method == "PUT") {
			return true
		}
		if suffix == "applications/:kind/:name/identity" && (method == "GET" || method == "PUT") {
			return true
		}
		if suffix == "workloads/:kind/:name/nodeport-mappings" && (method == "GET" || method == "POST") ||
			suffix == "workloads/:kind/:name/nodeport-mappings/:service" && method == "DELETE" {
			return true
		}
		if (suffix == "applications/:kind/:name/deletion-plans" || suffix == "applications/:kind/:name/deletions" || suffix == "applications/:kind/:name/migration-plans" || suffix == "applications/:kind/:name/migrations") && method == "POST" {
			return true
		}
		if method == "GET" {
			switch suffix {
			case "applications/:kind/:name/history", "applications/:kind/:name/history/builds/:number/console":
				return true
			case "workloads/:kind/:name/scheduling", "workloads/:kind/:name/scheduling-changes/:changeId":
				return true
			case "workloads/:kind/:name/environment", "workloads/:kind/:name/resources", "workloads/:kind/:name/environment-changes/:changeId", "workloads/:kind/:name/files", "workloads/:kind/:name/files/:fileId", "workloads/:kind/:name/kubernetes-access":
				return true
			case "applications/:kind/:name/backend-interfaces", "applications/:kind/:name/configuration", "applications/:kind/:name/publish-configuration", "gateway-routes", "workloads", "workloads/:kind/:name", "pods/:pod", "pods/:pod/logs", "pods/:pod/logs/stream", "services", "ingresses", "pvcs", "configmaps", "configmaps/:name", "secrets", "secrets/:name", "events", "statefulsets/:name/maint-plan":
				return true
			}
		}
		if method == "POST" {
			switch suffix {
			case "workloads/:kind/:name/files/:fileId/reveal", "secrets/:name/keys/:key/reveal":
				// 明文复制：handler 另行校验 secrets.reveal 的数据范围；只返回单个敏感值。
				return true
			case "workloads/:kind/:name/scheduling-plans", "workloads/:kind/:name/scheduling-changes", "workloads/:kind/:name/scheduling-changes/:changeId/stop-waiting":
				return true
			case "workloads/:kind/:name/environment-plans", "workloads/:kind/:name/environment-changes", "workloads/:kind/:name/resource-plans", "workloads/:kind/:name/resource-changes", "workloads/:kind/:name/environment-changes/:changeId/stop-waiting":
				return true
			case "workloads/:kind/:name/power", "workloads/:kind/:name/pods/:pod/deletions", "workloads/:kind/:name/pods/:pod/restarts":
				return true
			case "applications/:kind/:name/configuration-plans", "applications/:kind/:name/configuration-changes", "applications/:kind/:name/publish-configuration-plans", "applications/:kind/:name/publish-configuration-changes", "gateway-route-plans", "gateway-route-changes", "workloads/:kind/:name/scale-plans", "workloads/:kind/:name/scale", "statefulsets/:name/restart", "configmaps/:name/preview", "configmaps/:name/changes":
				return true
			}
		}
		return false
	}
	if strings.HasPrefix(path, "/api/v1/release-records") {
		return true
	}
	if strings.HasPrefix(path, "/api/v1/jobs/:id") {
		return true
	}
	if strings.Contains(path, "/jenkins/") {
		return true
	}
	// Batched read query; the handler validates each endpoint against the
	// selected service after applying the caller's business/namespace scope.
	if method == "POST" && path == "/api/v1/clusters/:cid/skywalking/endpoint-metrics" {
		return true
	}
	if method != "GET" {
		return false
	}
	switch path {
	case "/api/v1/clusters", "/api/v1/environments", "/api/v1/namespaces", "/api/v1/catalog", "/api/v1/search", "/api/v1/jobs", "/api/v1/audit":
		return true
	}
	for _, suffix := range []string{"/observability/overview", "/skywalking/services", "/skywalking/service", "/skywalking/traces", "/skywalking/endpoints", "/skywalking/trace", "/skywalking/alarms", "/overview", "/health/components", "/sync-status", "/metrics/usage", "/events/timeline", "/persistentvolumes", "/storageclasses", "/exposed-endpoints", "/harbor/status", "/harbor/projects", "/harbor/repositories", "/harbor/tags"} {
		if path == "/api/v1/clusters/:cid"+suffix {
			return true
		}
	}
	return false
}
func (s *Server) validScopedParams(job string, values map[string]string) bool {
	if !s.allowedJob(job) {
		return false
	}
	defs, err := s.jenkins.Params(normalizeJobPath(job))
	if err != nil {
		return false
	}
	known := map[string]bool{}
	targets := s.scope.root.linkedTargets(normalizeJobPath(job))
	for _, p := range defs {
		known[p.Name] = true
		v, ok := values[p.Name]
		if !ok {
			v = p.DefaultValue
		}
		if len(p.Choices) > 0 {
			found := false
			for _, choice := range p.Choices {
				found = found || choice == v
			}
			if !found {
				return false
			}
		}
		key := strings.ToUpper(p.Name)
		if strings.Contains(key, "NAMESPACE") || strings.Contains(key, "ENV") {
			if v == "" {
				return false
			}
			matched := false
			for _, t := range targets {
				matched = matched || t.Namespace == v
			}
			if !matched {
				return false
			}
		}
		if strings.Contains(key, "DEPLOYMENT") || strings.Contains(key, "WORKLOAD") {
			matched := false
			for _, t := range targets {
				matched = matched || t.Name == v
			}
			if !matched {
				return false
			}
		}
	}
	for k := range values {
		if !known[k] {
			return false
		}
	}
	return true
}

// Registry projects are shared; authorization follows repository consumers instead.
func (s *Server) scopedRepositories() map[string]bool {
	result := map[string]bool{}
	if s.scope == nil {
		return result
	}
	root := s.scope.root
	scan := func(kind, ns, name string, spec corev1.PodSpec) {
		for _, c := range append(append([]corev1.Container{}, spec.Containers...), spec.InitContainers...) {
			repo, _, err := s.imageRepo(c.Image)
			if err != nil {
				continue
			}
			ok := s.scope.allowed(kind, ns, name)
			if old, exists := result[repo]; exists {
				ok = old && ok
			}
			result[repo] = ok
		}
	}
	if root.cache.Deployments != nil {
		vs, _ := root.cache.Deployments.List(labels.Everything())
		for _, v := range vs {
			scan("deployment", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if root.cache.StatefulSets != nil {
		vs, _ := root.cache.StatefulSets.List(labels.Everything())
		for _, v := range vs {
			scan("statefulset", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if root.cache.DaemonSets != nil {
		vs, _ := root.cache.DaemonSets.List(labels.Everything())
		for _, v := range vs {
			scan("daemonset", v.Namespace, v.Name, v.Spec.Template.Spec)
		}
	}
	if root.cache.Pods != nil {
		for _, v := range root.cache.AllPods() {
			scan("pod", v.Namespace, v.Name, v.Spec)
		}
	}
	return result
}
func (s *Server) scopedTag(tag, namespace string) bool {
	if s.scope == nil {
		return true
	}
	return strings.HasSuffix(tag, "-"+namespace) || strings.HasPrefix(tag, namespace+"-") || strings.Contains(tag, "-"+namespace+"-")
}
func (s *Server) visibleTag(tag string) bool {
	if s.scope == nil {
		return true
	}
	nss, _ := s.cache.Namespaces.List(labels.Everything())
	for _, ns := range nss {
		if s.scopedTag(tag, ns.Name) {
			return true
		}
	}
	return false
}
