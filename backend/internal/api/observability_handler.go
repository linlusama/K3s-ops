package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/skywalking"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func (s *Server) skywalkingEndpoint() (string, error) {
	if s.cfg != nil && s.cfg.SkyWalkingURL != "" {
		return s.cfg.SkyWalkingURL, nil
	}
	if s.cache == nil || s.cache.Services == nil {
		return "", fmt.Errorf("未发现 SkyWalking OAP 服务")
	}
	svc, err := s.cache.Services.Services("dev").Get("skywalking-oap")
	if err != nil || svc.Spec.ClusterIP == "" || svc.Spec.ClusterIP == "None" {
		return "", fmt.Errorf("未发现 dev/skywalking-oap 服务")
	}
	for _, p := range svc.Spec.Ports {
		if p.Name == "http" || p.Port == 12800 {
			return "kubernetes://dev/skywalking-oap", nil
		}
	}
	return "", fmt.Errorf("SkyWalking OAP 未配置 HTTP 查询端口")
}

func (s *Server) skywalkingProxy(ctx context.Context, body []byte) ([]byte, error) {
	if s.clientset == nil || s.clientset.CoreV1().RESTClient() == nil {
		return nil, fmt.Errorf("Kubernetes 连接未初始化")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return s.clientset.CoreV1().RESTClient().Post().Namespace("dev").Resource("services").Name("http:skywalking-oap:12800").SubResource("proxy").Suffix("graphql").SetHeader("Content-Type", "application/json").Body(body).Do(ctx).Raw()
}

type observationFilter struct {
	Namespace, Environment, Business string
	Namespaces                       map[string]bool
	Range                            string
	Window                           time.Duration
}

func (s *Server) observationFilter(c *gin.Context) (observationFilter, bool) {
	f, ok := s.observationScope(c)
	if !ok {
		return f, false
	}
	f.Window, ok = rangeWindows[f.Range]
	if !ok {
		Fail(c, 400, "range 取值 1h|6h|24h|7d")
		return f, false
	}
	return f, true
}
func (s *Server) observationScope(c *gin.Context) (observationFilter, bool) {
	f := observationFilter{Namespace: c.Query("ns"), Environment: c.Query("environment"), Business: c.Query("business"), Range: c.DefaultQuery("range", "1h")}
	if len(f.Namespace) > 253 || len(f.Environment) > 100 || len(f.Business) > 100 {
		Fail(c, 400, "观测范围无效")
		return f, false
	}
	if s.scope != nil && (f.Namespace != "" && !s.scope.grant.AllowsNamespace(f.Namespace) || f.Business != "" && !s.scope.grant.AllowsBusiness(f.Business)) {
		Fail(c, 403, "观测范围不在授权范围内")
		return f, false
	}
	if f.Environment != "" {
		if s.reg == nil {
			Fail(c, 404, "环境不存在")
			return f, false
		}
		namespaces, found := s.browseEnvironmentNamespaces(f.Environment)
		if !found {
			Fail(c, 404, "环境不存在或无权访问")
			return f, false
		}
		f.Namespaces = map[string]bool{}
		for _, ns := range namespaces {
			f.Namespaces[ns] = true
		}
		if f.Namespace != "" && !f.Namespaces[f.Namespace] {
			Fail(c, 400, "命名空间不属于所选环境")
			return f, false
		}
	}
	return f, true
}
func (f observationFilter) namespace(ns string) bool {
	return (f.Namespace == "" || ns == f.Namespace) && (f.Namespaces == nil || f.Namespaces[ns])
}

type observedPod struct {
	Name   string `json:"name"`
	Node   string `json:"node"`
	Ready  string `json:"ready"`
	Status string `json:"status"`
}
type observedService struct {
	Key          string        `json:"key"`
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	DisplayName  string        `json:"displayName"`
	Namespace    string        `json:"namespace"`
	Kind         string        `json:"kind"`
	Business     string        `json:"business"`
	AgentName    string        `json:"agentName"`
	Instrumented bool          `json:"instrumented"`
	Reporting    bool          `json:"reporting"`
	Ready        int32         `json:"ready"`
	Desired      int32         `json:"desired"`
	Pods         []observedPod `json:"pods"`
	skywalking.Metrics
}

func agentIdentity(ns, name string, spec corev1.PodSpec) (string, bool) {
	agent := ns + "-" + name
	enabled := false
	disabled := false
	for _, c := range spec.Containers {
		for _, e := range c.Env {
			switch e.Name {
			case "SW_AGENT_NAME":
				if e.Value != "" {
					agent = e.Value
					enabled = true
				}
			case "SW_AGENT_ENABLED":
				enabled = true
				disabled = strings.EqualFold(e.Value, "false")
			case "SW_AGENT_COLLECTOR_BACKEND_SERVICES":
				enabled = true
			case "JAVA_TOOL_OPTIONS", "JAVA_OPTS":
				if strings.Contains(strings.ToLower(e.Value), "skywalking") {
					enabled = true
				}
			}
		}
	}
	return agent, enabled && !disabled
}
func (s *Server) observedServices(f observationFilter) []observedService {
	rows := []observedService{}
	add := func(ns, kind, name string, pod corev1.PodSpec, ready int32, replicas *int32) {
		if !f.namespace(ns) {
			return
		}
		business := s.business(ns, kind, name)
		if f.Business != "" && business != f.Business {
			return
		}
		if s.scope != nil && !s.scope.allowed(kind, ns, name) {
			return
		}
		agent, instrumented := agentIdentity(ns, name, pod)
		e := s.cat.Lookup(ns, kind, name)
		display := e.DisplayName
		if display == "" {
			display = name
		}
		desired := int32(1)
		if replicas != nil {
			desired = *replicas
		}
		r := observedService{Key: ns + "/" + kind + "/" + name, Name: name, DisplayName: display, Namespace: ns, Kind: kind, Business: business, AgentName: agent, Instrumented: instrumented, Ready: ready, Desired: desired, Pods: []observedPod{}}
		if s.cache.Pods != nil {
			for _, p := range s.cache.PodsForWorkload(ns, kind, name) {
				v := aggregate.SummarizePod(p, 0, 0)
				r.Pods = append(r.Pods, observedPod{p.Name, p.Spec.NodeName, v.Ready, v.StatusText})
			}
		}
		sort.Slice(r.Pods, func(i, j int) bool { return r.Pods[i].Name < r.Pods[j].Name })
		rows = append(rows, r)
	}
	if s.cache == nil {
		return rows
	}
	if s.cache.Deployments != nil {
		vs, _ := s.cache.Deployments.List(labels.Everything())
		for _, v := range vs {
			add(v.Namespace, "deployment", v.Name, v.Spec.Template.Spec, v.Status.ReadyReplicas, v.Spec.Replicas)
		}
	}
	if s.cache.StatefulSets != nil {
		vs, _ := s.cache.StatefulSets.List(labels.Everything())
		for _, v := range vs {
			add(v.Namespace, "statefulset", v.Name, v.Spec.Template.Spec, v.Status.ReadyReplicas, v.Spec.Replicas)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows
}

func (s *Server) handleSkywalkingServices(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	rows := s.observedServices(f)
	warnings := []string{}
	available := false
	if s.skywalking != nil {
		d := skywalking.Window(time.Now(), f.Window, s.skywalking.Location)
		services, err := s.skywalking.Services(c.Request.Context(), d)
		if err != nil {
			warnings = append(warnings, err.Error())
		} else {
			available = true
			byName := map[string]skywalking.Service{}
			unique := s.uniqueObservedAgents()
			for _, v := range services {
				if v.Normal {
					byName[v.Name] = v
				}
			}
			names := []string{}
			for i := range rows {
				r := &rows[i]
				if v, found := byName[r.AgentName]; found && unique[r.AgentName] {
					r.ID = v.ID
					r.Reporting = true
					names = append(names, r.AgentName)
				}
			}
			metrics, err := s.skywalking.MetricsFor(c.Request.Context(), names, d)
			if err != nil {
				warnings = append(warnings, err.Error()+"；部分应用指标暂不可用")
			}
			for i := range rows {
				if v, found := metrics[rows[i].AgentName]; found {
					rows[i].Metrics = v
				}
			}
		}
	} else {
		warnings = append(warnings, "SkyWalking 查询尚未初始化")
	}
	zone := "Asia/Shanghai"
	if s.skywalking != nil {
		zone = s.skywalking.Location.String()
	}
	s.OK(c, gin.H{"available": available, "services": rows, "warnings": warnings, "range": f.Range, "timezone": zone, "updatedAt": time.Now().UTC().Format(time.RFC3339)})
}

func (s *Server) selectedObservedService(c *gin.Context, f observationFilter) (observedService, bool) {
	id := c.Query("service")
	if id == "" || len(id) > 1024 {
		Fail(c, 400, "请选择应用服务")
		return observedService{}, false
	}
	if s.skywalking == nil {
		Fail(c, 503, "SkyWalking 尚未初始化")
		return observedService{}, false
	}
	d := skywalking.Window(time.Now(), f.Window, s.skywalking.Location)
	services, err := s.skywalking.Services(c.Request.Context(), d)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return observedService{}, false
	}
	name := ""
	for _, v := range services {
		if v.ID == id && v.Normal {
			name = v.Name
			break
		}
	}
	matches := []observedService{}
	for _, v := range s.observedServices(f) {
		if v.AgentName == name {
			v.ID = id
			v.Reporting = true
			matches = append(matches, v)
		}
	}
	if len(matches) != 1 || !s.uniqueObservedAgents()[name] {
		Fail(c, 404, "服务不在当前范围内，或所选时段尚未上报")
		return observedService{}, false
	}
	return matches[0], true
}

func (s *Server) allowedObservedAgents() map[string]bool {
	allowed := map[string]bool{}
	unique := s.uniqueObservedAgents()
	for _, v := range s.observedServices(observationFilter{}) {
		if unique[v.AgentName] {
			allowed[v.AgentName] = true
		}
	}
	return allowed
}
func (s *Server) uniqueObservedAgents() map[string]bool {
	root := s
	if s.scope != nil {
		root = s.scope.root
	}
	counts := map[string]int{}
	for _, v := range root.observedServices(observationFilter{}) {
		counts[v.AgentName]++
	}
	unique := map[string]bool{}
	for n, c := range counts {
		unique[n] = c == 1
	}
	return unique
}
func (s *Server) handleSkywalkingService(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	service, ok := s.selectedObservedService(c, f)
	if !ok {
		return
	}
	d := skywalking.Window(time.Now(), f.Window, s.skywalking.Location)
	trends, err := s.skywalking.Trends(c.Request.Context(), service.AgentName, d)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	topology, topErr := s.skywalking.Topology(c.Request.Context(), service.ID, d)
	warnings := []string{}
	metrics, metricsErr := s.skywalking.MetricsFor(c.Request.Context(), []string{service.AgentName}, d)
	service.Metrics = metrics[service.AgentName]
	if metricsErr != nil {
		warnings = append(warnings, metricsErr.Error())
	}
	percentiles, percentileErr := s.skywalking.PercentileTrends(c.Request.Context(), service.AgentName, d)
	if percentileErr != nil {
		warnings = append(warnings, percentileErr.Error())
	}
	for name, points := range percentiles {
		trends[name] = points
	}
	trends["service_qps"] = []skywalking.Point{}
	for _, point := range trends["service_cpm"] {
		trends["service_qps"] = append(trends["service_qps"], skywalking.Point{point[0], point[1] / 60})
	}
	if topErr != nil {
		warnings = append(warnings, topErr.Error()+"；调用关系暂不可用")
	}
	if topology.Nodes == nil {
		topology.Nodes = []skywalking.TopologyNode{}
	}
	if topology.Calls == nil {
		topology.Calls = []skywalking.TopologyCall{}
	}
	if s.scope != nil {
		allowed := s.allowedObservedAgents()
		visible := map[string]bool{}
		nodes := []skywalking.TopologyNode{}
		for _, n := range topology.Nodes {
			if allowed[n.Name] {
				nodes = append(nodes, n)
				visible[n.ID] = true
			}
		}
		calls := []skywalking.TopologyCall{}
		for _, v := range topology.Calls {
			if visible[v.Source] && visible[v.Target] {
				calls = append(calls, v)
			}
		}
		topology = skywalking.Topology{Nodes: nodes, Calls: calls}
	}
	s.OK(c, gin.H{"service": service, "trends": trends, "topology": topology, "warnings": warnings, "range": f.Range})
}

func (s *Server) handleSkywalkingEndpoints(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	service, ok := s.selectedObservedService(c, f)
	if !ok {
		return
	}
	keyword := strings.TrimSpace(c.Query("keyword"))
	if len(keyword) > 128 || strings.ContainsAny(keyword, "\r\n\x00") {
		Fail(c, 400, "入口搜索最多 128 字节")
		return
	}
	rows, err := s.skywalking.Endpoints(c.Request.Context(), service.ID, skywalking.Window(time.Now(), f.Window, s.skywalking.Location), keyword)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	for i := range rows {
		rows[i].Name = skywalking.EndpointLabel(rows[i].Name)
	}
	s.OK(c, gin.H{"endpoints": rows, "mayHaveMore": len(rows) == 200})
}

func (s *Server) handleSkywalkingEndpointMetrics(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	service, ok := s.selectedObservedService(c, f)
	if !ok {
		return
	}
	var input struct {
		Endpoints []string `json:"endpoints"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if c.ShouldBindJSON(&input) != nil || len(input.Endpoints) == 0 || len(input.Endpoints) > 20 {
		Fail(c, 400, "每次查询 1–20 个接口指标")
		return
	}
	seen := map[string]bool{}
	for _, id := range input.Endpoints {
		if id == "" || len(id) > 2048 || strings.ContainsAny(id, "\r\n\x00") || seen[id] {
			Fail(c, 400, "请求入口无效或重复")
			return
		}
		seen[id] = true
	}
	endpoints, err := s.skywalking.EndpointInfos(c.Request.Context(), input.Endpoints)
	if err != nil {
		Fail(c, 503, "入口信息暂不可用")
		return
	}
	for i, endpoint := range endpoints {
		if endpoint.ID != input.Endpoints[i] || endpoint.ServiceID != service.ID {
			Fail(c, 404, "入口不属于当前应用或无权访问")
			return
		}
	}
	d := skywalking.Window(time.Now(), f.Window, s.skywalking.Location)
	metrics, err := s.skywalking.EndpointMetrics(c.Request.Context(), service.AgentName, endpoints, d)
	warnings := []string{}
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	s.OK(c, gin.H{"metrics": metrics, "warnings": warnings, "range": f.Range})
}

func (s *Server) handleSkywalkingTraces(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	service, ok := s.selectedObservedService(c, f)
	if !ok {
		return
	}
	state := c.DefaultQuery("state", "ALL")
	order := c.DefaultQuery("order", "BY_START_TIME")
	if state != "ALL" && state != "ERROR" && state != "SUCCESS" {
		Fail(c, 400, "链路状态无效")
		return
	}
	if order != "BY_START_TIME" && order != "BY_DURATION" {
		Fail(c, 400, "排序方式无效")
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 50 {
		Fail(c, 400, "page 取值 1–50")
		return
	}
	condition := map[string]any{"serviceId": service.ID, "queryDuration": skywalking.Window(time.Now(), f.Window, s.skywalking.Location), "traceState": state, "queryOrder": order, "paging": map[string]int{"pageNum": page, "pageSize": 20}}
	if endpoint := c.Query("endpoint"); endpoint != "" {
		if len(endpoint) > 2048 || strings.ContainsAny(endpoint, "\r\n\x00") {
			Fail(c, 400, "请求入口无效")
			return
		}
		info, err := s.skywalking.EndpointInfo(c.Request.Context(), endpoint)
		if err != nil {
			Fail(c, 503, "入口信息暂不可用")
			return
		}
		if info.ID != endpoint || info.ServiceID != service.ID {
			Fail(c, 404, "该入口不属于当前应用或无权访问")
			return
		}
		condition["endpointId"] = endpoint
	}
	if slow := c.Query("minDuration"); slow != "" {
		n, e := strconv.Atoi(slow)
		if e != nil || n < 0 || n > 3600000 {
			Fail(c, 400, "最短耗时取值 0–3600000 毫秒")
			return
		}
		condition["minTraceDuration"] = n
	}
	var cursor *int
	if raw, exists := c.GetQuery("cursor"); exists {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 || offset >= 1000 {
			Fail(c, 400, "调用游标无效")
			return
		}
		cursor = &offset
	}
	result, err := s.skywalking.InterfaceTraces(c.Request.Context(), condition, service.AgentName, cursor, page)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	s.OK(c, gin.H{"traces": result.Traces, "page": page, "hasMore": result.HasMore, "nextCursor": result.NextCursor, "scanLimited": result.ScanLimited})
}

func safeSpanTags(tags []skywalking.KeyValue) []skywalking.KeyValue {
	allowed := map[string]bool{"http.method": true, "http.status_code": true, "http.statusCode": true, "http.status.code": true, "db.type": true, "rpc.system": true, "span.kind": true, "error": true}
	out := []skywalking.KeyValue{}
	for _, t := range tags {
		if allowed[t.Key] {
			if len(t.Value) > 512 {
				t.Value = t.Value[:512]
			}
			out = append(out, t)
		}
	}
	return out
}
func (s *Server) handleSkywalkingTrace(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	service, ok := s.selectedObservedService(c, f)
	if !ok {
		return
	}
	id := c.Query("traceId")
	if id == "" || len(id) > 256 || strings.ContainsAny(id, "\r\n\x00") {
		Fail(c, 400, "Trace ID 无效")
		return
	}
	spans, err := s.skywalking.Trace(c.Request.Context(), id, skywalking.Window(time.Now(), f.Window, s.skywalking.Location))
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	member := false
	for _, v := range spans {
		if v.Service == service.AgentName && v.TraceID == id {
			member = true
			break
		}
	}
	if !member {
		Fail(c, 404, "所选应用未参与此链路，或链路已超出保留期")
		return
	}
	visible := []skywalking.Span{}
	hidden := 0
	allowed := s.allowedObservedAgents()
	for _, v := range spans {
		if s.scope != nil && !allowed[v.Service] {
			hidden++
			continue
		}
		if s.scope != nil {
			v.Peer = ""
		}
		v.Request = nil
		if s.auth.Can(actor(c), "logs.read") {
			v.Request = skywalking.RequestForSpan(v)
		}
		v.Endpoint = skywalking.EndpointLabel(v.Endpoint)
		v.Tags = safeSpanTags(v.Tags)
		visible = append(visible, v)
	}
	// Redact references pointing into a different business as well as the spans.
	if hidden > 0 {
		keys := map[string]bool{}
		for _, v := range visible {
			keys[v.SegmentID+"/"+strconv.Itoa(v.SpanID)] = true
		}
		for i := range visible {
			refs := []skywalking.SpanRef{}
			for _, r := range visible[i].Refs {
				if keys[r.SegmentID+"/"+strconv.Itoa(r.SpanID)] {
					refs = append(refs, r)
				}
			}
			visible[i].Refs = refs
		}
	}
	s.OK(c, gin.H{"traceId": id, "spans": visible, "redacted": hidden > 0})
}

type observedAlarm struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	Title       string `json:"title"`
	Detail      string `json:"detail"`
	Severity    string `json:"severity"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Business    string `json:"business"`
	ServiceID   string `json:"serviceId"`
	Since       string `json:"since"`
	ResolvedAt  string `json:"resolvedAt,omitempty"`
	Occurrences int    `json:"occurrences"`
}

func (s *Server) handleSkywalkingAlarms(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	if s.skywalking == nil {
		Fail(c, 503, "SkyWalking 尚未初始化")
		return
	}
	d := skywalking.Window(time.Now(), f.Window, s.skywalking.Location)
	rows, err := s.skywalking.Alarms(c.Request.Context(), d)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	services, err := s.skywalking.Services(c.Request.Context(), d)
	if err != nil {
		Fail(c, 503, "%s", err.Error())
		return
	}
	ids := map[string]string{}
	for _, v := range services {
		ids[v.Name] = v.ID
	}
	byAgent := map[string]observedService{}
	for _, v := range s.observedServices(f) {
		byAgent[v.AgentName] = v
	}
	out := []observedAlarm{}
	groups := map[string]int{}
	for _, a := range rows {
		v, found := byAgent[a.Name]
		if !found {
			continue
		}
		title := "应用触发 SkyWalking 告警"
		lower := strings.ToLower(a.Message)
		switch {
		case strings.Contains(lower, "successful rate"):
			title = "应用请求成功率偏低"
		case strings.Contains(lower, "percentile"):
			title = "应用分位响应时间偏高"
		case strings.Contains(lower, "response time"):
			title = "应用响应时间偏高"
		case strings.Contains(lower, "instance"):
			title = "应用实例触发告警"
		}
		r := observedAlarm{ID: "sw/" + a.ID + "/" + strconv.FormatInt(a.Start, 10), Source: "SkyWalking", Title: title, Detail: a.Message, Severity: "warning", Namespace: v.Namespace, Name: v.Name, Kind: v.Kind, Business: v.Business, ServiceID: ids[v.AgentName], Since: time.UnixMilli(a.Start).UTC().Format(time.RFC3339), Occurrences: 1}
		if a.Recovery != nil && *a.Recovery > 0 {
			r.ResolvedAt = time.UnixMilli(*a.Recovery).UTC().Format(time.RFC3339)
		}
		// OAP returns alarm occurrences, not an authoritative current-firing list.
		// Group repeated occurrences without discarding the latest trigger time.
		key := a.Name + "\n" + a.Message + "\n" + strconv.FormatBool(r.ResolvedAt != "")
		if i, found := groups[key]; found {
			out[i].Occurrences++
			if r.Since > out[i].Since {
				count := out[i].Occurrences
				out[i] = r
				out[i].Occurrences = count
			}
		} else {
			groups[key] = len(out)
			out = append(out, r)
		}
	}
	s.OK(c, gin.H{"alarms": out, "limit": 100, "mayHaveMore": len(rows) >= 100})
}

func (s *Server) handleObservabilityOverview(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationFilter(c)
	if !ok {
		return
	}
	services := s.observedServices(f)
	members := map[string]observedService{}
	for _, v := range services {
		members[objectKey(v.Kind, v.Namespace, v.Name)] = v
	}
	accept := func(kind, ns, name string) bool {
		if !f.namespace(ns) {
			return false
		}
		if f.Business == "" {
			return true
		}
		if strings.EqualFold(kind, "pod") {
			p, e := s.cache.Pods.Pods(ns).Get(name)
			if e != nil {
				return false
			}
			k, n, ok := s.cache.OwningWorkload(p)
			if !ok {
				return false
			}
			_, ok = members[objectKey(k, ns, n)]
			return ok
		}
		_, found := members[objectKey(kind, ns, name)]
		return found
	}
	alerts := []observedAlarm{}
	alertRow := func(id, severity, title, target, detail, since, resolved string) {
		parts := strings.SplitN(target, "/", 2)
		if len(parts) != 2 {
			return
		}
		ns, name, kind := parts[0], parts[1], "pod"
		business := ""
		if ns == "node" {
			if s.scope != nil || f.Namespace != "" || f.Environment != "" || f.Business != "" {
				return
			}
			ns = ""
			kind = "node"
		} else {
			if !accept("pod", ns, name) {
				return
			}
			if s.scope != nil && !s.scope.allowed("pod", ns, name) {
				return
			}
			p, e := s.cache.Pods.Pods(ns).Get(name)
			if e == nil {
				k, n, ok := s.cache.OwningWorkload(p)
				if ok {
					business = s.business(ns, k, n)
				}
			}
		}
		alerts = append(alerts, observedAlarm{ID: id, Source: "Kubernetes", Title: title, Detail: detail, Severity: severity, Namespace: ns, Name: name, Kind: kind, Business: business, Since: since, ResolvedAt: resolved})
	}
	if s.alerts != nil {
		for _, a := range s.alerts.Firing() {
			alertRow(a.ID, a.Severity, a.Title, a.Target, a.Detail, a.Since, "")
		}
		for _, a := range s.alerts.RecentlyResolved() {
			alertRow(a.ID, a.Severity, a.Title, a.Target, a.Detail, a.Since, a.ResolvedAt)
		}
	}
	events := []aggregate.EventSummary{}
	rawEvents := []*eventsv1.Event{}
	if s.cache != nil && s.cache.Events != nil {
		vs, _ := s.cache.Events.List(labels.Everything())
		cutoff := time.Now().Add(-f.Window)
		for _, v := range vs {
			ns := v.Regarding.Namespace
			if ns == "" {
				ns = v.Namespace
			}
			if aggregate.EventTime(v).Before(cutoff) || !accept(v.Regarding.Kind, ns, v.Regarding.Name) {
				continue
			}
			events = append(events, aggregate.SummarizeEvent(v))
			rawEvents = append(rawEvents, v)
		}
	}
	aggregate.SortEventsByLastSeen(events)
	totalEvents := len(events)
	if len(events) > 100 {
		events = events[:100]
	}
	topPods := []gin.H{}
	sampledAt := ""
	metricsAvailable := false
	if s.cache != nil && s.cache.Pods != nil {
		for _, p := range s.cache.AllPods() {
			if !accept("pod", p.Namespace, p.Name) {
				continue
			}
			cpu, mem := int64(0), int64(0)
			has := false
			if s.metrics != nil {
				snap := s.metrics.Snapshot()
				if snap != nil {
					cpu, mem, has = snap.PodUsage(p.Namespace, p.Name)
					metricsAvailable = snap.Fresh()
					if !snap.SampledAt.IsZero() {
						sampledAt = snap.SampledAt.UTC().Format(time.RFC3339)
					}
				}
			}
			k, n, _ := s.cache.OwningWorkload(p)
			topPods = append(topPods, gin.H{"pod": aggregate.SummarizePod(p, cpu, mem), "kind": k, "workload": n, "metricsAvailable": has && metricsAvailable})
		}
	}
	sort.SliceStable(topPods, func(i, j int) bool {
		return topPods[i]["pod"].(aggregate.PodSummary).CPUMilli > topPods[j]["pod"].(aggregate.PodSummary).CPUMilli
	})
	if len(topPods) > 20 {
		topPods = topPods[:20]
	}
	hours := int(f.Window / time.Hour)
	if hours > 24 {
		hours = 24
	}
	s.OK(c, gin.H{"alerts": alerts, "events": events, "eventCount": totalEvents, "timeline": aggregate.TimelineBucket(rawEvents, hours, time.Now()), "topPods": topPods, "metricsAvailable": metricsAvailable, "sampledAt": sampledAt, "updatedAt": time.Now().UTC().Format(time.RFC3339), "range": f.Range})
}
