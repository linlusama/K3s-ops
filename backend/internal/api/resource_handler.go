package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/search"
)

// ---- Services ----

// serviceRow Service 列表行（含就绪端点数）。
type serviceRow struct {
	AliasFor       string               `json:"aliasFor,omitempty"`
	Workloads      []string             `json:"workloads"`
	Name           string               `json:"name"`
	Type           string               `json:"type"`
	ClusterIP      string               `json:"clusterIP"`
	ExternalIPs    []string             `json:"externalIPs,omitempty"`
	Ports          []string             `json:"ports"`
	PortDetails    []corev1.ServicePort `json:"portDetails,omitempty"`
	NodeAddresses  []string             `json:"nodeAddresses,omitempty"`
	Selector       map[string]string    `json:"selector,omitempty"`
	ReadyEndpoints int                  `json:"readyEndpoints"`
	TotalEndpoints int                  `json:"totalEndpoints"`
}

// handleServices GET /namespaces/{ns}/services
func (s *Server) handleServices(c *gin.Context) {
	nodes := search.NodeAddresses(s.cache)
	s = s.forRequest(c)
	ns := c.Param("ns")
	svcs, _ := s.cache.Services.Services(ns).List(labels.Everything())
	pods := s.cache.PodsIn(ns)

	rows := []serviceRow{}
	for _, svc := range svcs {
		row := serviceRow{AliasFor: svc.Annotations["k3s-ops.io/migration-alias"], Workloads: s.serviceWorkloads(ns, svc.Spec.Selector), Name: svc.Name, Type: string(svc.Spec.Type), ClusterIP: svc.Spec.ClusterIP, Selector: svc.Spec.Selector}
		for _, p := range svc.Spec.Ports {
			row.Ports = append(row.Ports, p.Name+" "+portProto(p))
			if p.NodePort != 0 {
				row.NodeAddresses = nodes
			}
		}
		row.PortDetails = svc.Spec.Ports
		row.ExternalIPs = svc.Spec.ExternalIPs
		for _, ing := range svc.Status.LoadBalancer.Ingress {
			if ing.IP != "" {
				row.ExternalIPs = append(row.ExternalIPs, ing.IP)
			}
		}
		ready, total := endpointHealth(pods, svc)
		row.ReadyEndpoints = ready
		row.TotalEndpoints = total
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

func portProto(p corev1.ServicePort) string {
	s := strconv.Itoa(int(p.Port))
	if p.TargetPort.IntValue() != 0 && p.TargetPort.String() != strconv.Itoa(int(p.Port)) {
		s += "→" + p.TargetPort.String()
	}
	if p.Protocol != "" && p.Protocol != corev1.ProtocolTCP {
		s += "/" + string(p.Protocol)
	}
	return s
}

// endpointHealth 按 selector 匹配 Pod 统计就绪端点（NodePort/ClusterIP 场景够用；
// ExternalName 无 selector 返回 0/0）。
func endpointHealth(pods []*corev1.Pod, svc *corev1.Service) (ready, total int) {
	sel := labels.Set(svc.Spec.Selector).AsSelector()
	if len(svc.Spec.Selector) == 0 {
		return 0, 0
	}
	for _, p := range pods {
		if !sel.Matches(labels.Set(p.Labels)) {
			continue
		}
		if p.Status.Phase != corev1.PodRunning {
			continue
		}
		total++
		isReady := false
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
				isReady = true
			}
		}
		if isReady {
			ready++
		}
	}
	return
}

// ---- Ingresses ----

// ingressRow Ingress 列表行。
type ingressRow struct {
	Name      string        `json:"name"`
	Hosts     []string      `json:"hosts"`
	TLS       bool          `json:"tls"`
	Rules     []ingressRule `json:"rules"`
	CreatedAt string        `json:"createdAt"`
}

type ingressRule struct {
	Host        string `json:"host"`
	Path        string `json:"path"`
	BackendSvc  string `json:"backendSvc"`
	BackendPort string `json:"backendPort,omitempty"`
}

// handleIngresses GET /namespaces/{ns}/ingresses
func (s *Server) handleIngresses(c *gin.Context) {
	s = s.forRequest(c)
	ns := c.Param("ns")
	ings, _ := s.cache.Ingresses.Ingresses(ns).List(labels.Everything())
	rows := []ingressRow{}
	for _, ing := range ings {
		row := ingressRow{Name: ing.Name, TLS: len(ing.Spec.TLS) > 0, CreatedAt: ing.CreationTimestamp.UTC().Format(timeFormat)}
		for _, tls := range ing.Spec.TLS {
			row.Hosts = append(row.Hosts, tls.Hosts...)
		}
		for _, r := range ing.Spec.Rules {
			if !containsStr(row.Hosts, r.Host) && r.Host != "" {
				row.Hosts = append(row.Hosts, r.Host)
			}
			if r.HTTP == nil {
				continue
			}
			for _, pth := range r.HTTP.Paths {
				if pth.Backend.Service == nil {
					continue
				}
				rule := ingressRule{Host: r.Host, Path: pth.Path, BackendSvc: pth.Backend.Service.Name}
				if pth.Backend.Service.Port.Number != 0 {
					rule.BackendPort = strconv.Itoa(int(pth.Backend.Service.Port.Number))
				} else if pth.Backend.Service.Port.Name != "" {
					rule.BackendPort = pth.Backend.Service.Port.Name
				}
				row.Rules = append(row.Rules, rule)
			}
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

func containsStr(arr []string, v string) bool {
	for _, s := range arr {
		if s == v {
			return true
		}
	}
	return false
}

// ---- PVC / PV / StorageClass ----

// pvcRow PVC 列表行。
type pvcRow struct {
	Name         string   `json:"name"`
	Status       string   `json:"status"`
	Capacity     string   `json:"capacity"`
	AccessModes  []string `json:"accessModes"`
	StorageClass string   `json:"storageClass,omitempty"`
	BoundPV      string   `json:"boundPV,omitempty"`
	MountedBy    []string `json:"mountedBy,omitempty"`
	CreatedAt    string   `json:"createdAt"`
}

// handlePVCs GET /namespaces/{ns}/pvcs
func (s *Server) handlePVCs(c *gin.Context) {
	s = s.forRequest(c)
	ns := c.Param("ns")
	pvcs, _ := s.cache.PVCs.PersistentVolumeClaims(ns).List(labels.Everything())
	pods := s.cache.PodsIn(ns)

	rows := []pvcRow{}
	for _, pvc := range pvcs {
		row := pvcRow{
			Name:   pvc.Name,
			Status: string(pvc.Status.Phase),
		}
		if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
			row.Capacity = q.String()
		} else if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
			row.Capacity = q.String() + "(申请)"
		}
		for _, am := range pvc.Spec.AccessModes {
			row.AccessModes = append(row.AccessModes, string(am))
		}
		if pvc.Spec.StorageClassName != nil {
			row.StorageClass = *pvc.Spec.StorageClassName
		}
		row.BoundPV = pvc.Spec.VolumeName
		row.MountedBy = pvcMounters(pods, pvc.Name)
		row.CreatedAt = pvc.CreationTimestamp.UTC().Format(timeFormat)
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

func pvcMounters(pods []*corev1.Pod, pvcName string) []string {
	var out []string
	for _, p := range pods {
		for _, vol := range p.Spec.Volumes {
			if vol.PersistentVolumeClaim != nil && vol.PersistentVolumeClaim.ClaimName == pvcName {
				out = append(out, p.Name)
				break
			}
		}
	}
	return out
}

// handlePVs GET /clusters/{cid}/persistentvolumes
func (s *Server) handlePVs(c *gin.Context) {
	s = s.forRequest(c)
	pvs, _ := s.cache.PVs.List(labels.Everything())
	type pvRow struct {
		Name          string   `json:"name"`
		Capacity      string   `json:"capacity"`
		AccessModes   []string `json:"accessModes"`
		ReclaimPolicy string   `json:"reclaimPolicy"`
		Status        string   `json:"status"`
		Claim         string   `json:"claim,omitempty"`
		StorageClass  string   `json:"storageClass,omitempty"`
		LocalPath     string   `json:"localPath,omitempty"`
		NodeAffinity  string   `json:"nodeAffinity,omitempty"`
	}
	rows := []pvRow{}
	for _, pv := range pvs {
		row := pvRow{
			Name:          pv.Name,
			ReclaimPolicy: string(pv.Spec.PersistentVolumeReclaimPolicy),
			Status:        string(pv.Status.Phase),
		}
		if q, ok := pv.Spec.Capacity[corev1.ResourceStorage]; ok {
			row.Capacity = q.String()
		}
		for _, am := range pv.Spec.AccessModes {
			row.AccessModes = append(row.AccessModes, string(am))
		}
		if pv.Spec.ClaimRef != nil {
			row.Claim = pv.Spec.ClaimRef.Namespace + "/" + pv.Spec.ClaimRef.Name
		}
		if pv.Spec.StorageClassName != "" {
			row.StorageClass = pv.Spec.StorageClassName
		}
		if pv.Spec.Local != nil {
			row.LocalPath = pv.Spec.Local.Path
		}
		if pv.Spec.NodeAffinity != nil {
			for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
				for _, m := range term.MatchExpressions {
					if m.Key == "kubernetes.io/hostname" && len(m.Values) > 0 {
						row.NodeAffinity = m.Values[0]
					}
				}
			}
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

// handleStorageClasses GET /clusters/{cid}/storageclasses
func (s *Server) handleStorageClasses(c *gin.Context) {
	s = s.forRequest(c)
	scs, _ := s.cache.StorageClasses.List(labels.Everything())
	type scRow struct {
		Name        string `json:"name"`
		Provisioner string `json:"provisioner"`
		Expandable  bool   `json:"expandable"`
		IsDefault   bool   `json:"isDefault"`
	}
	rows := []scRow{}
	for _, sc := range scs {
		rows = append(rows, scRow{
			Name:        sc.Name,
			Provisioner: sc.Provisioner,
			Expandable:  sc.AllowVolumeExpansion != nil && *sc.AllowVolumeExpansion,
			IsDefault:   sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true",
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

// ---- ConfigMaps ----

// handleConfigMaps GET /namespaces/{ns}/configmaps
func (s *Server) handleConfigMaps(c *gin.Context) {
	s = s.forRequest(c)
	ns := c.Param("ns")
	cms, _ := s.cache.ConfigMaps.ConfigMaps(ns).List(labels.Everything())
	type cmRow struct {
		Name      string   `json:"name"`
		Keys      []string `json:"keys"`
		DataBytes int      `json:"dataBytes"`
		CreatedAt string   `json:"createdAt"`
	}
	rows := []cmRow{}
	for _, cm := range cms {
		row := cmRow{Name: cm.Name, CreatedAt: cm.CreationTimestamp.UTC().Format(timeFormat)}
		total := 0
		for k, v := range cm.Data {
			row.Keys = append(row.Keys, k)
			total += len(v)
		}
		for k := range cm.BinaryData {
			row.Keys = append(row.Keys, k+"(binary)")
		}
		sort.Strings(row.Keys)
		row.DataBytes = total
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

// handleConfigMapDetail GET /namespaces/{ns}/configmaps/{name} —— ConfigMap 值为明文，可展示。
func (s *Server) handleConfigMapDetail(c *gin.Context) {
	s = s.forRequest(c)
	ns, name := c.Param("ns"), c.Param("name")
	cm, err := s.cache.ConfigMaps.ConfigMaps(ns).Get(name)
	if err != nil {
		Fail(c, http.StatusNotFound, "ConfigMap %s/%s 不存在", ns, name)
		return
	}
	s.OK(c, gin.H{
		"name":      cm.Name,
		"namespace": cm.Namespace,
		"data":      cm.Data,
		"createdAt": cm.CreationTimestamp.UTC().Format(timeFormat),
	})
}

// ---- Secrets（仅元数据与键名，绝不回显值）----

// handleSecrets GET /namespaces/{ns}/secrets
func (s *Server) handleSecrets(c *gin.Context) {
	s = s.forRequest(c)
	if s.cache.SecretMeta == nil {
		s.OK(c, []any{})
		return
	}
	ns := c.Param("ns")
	objs, err := s.cache.SecretMeta.ByNamespace(ns).List(labels.Everything())
	if err != nil {
		Fail(c, http.StatusInternalServerError, "列举 Secret 失败: %v", err)
		return
	}
	type secRow struct {
		Name      string            `json:"name"`
		Labels    map[string]string `json:"labels,omitempty"`
		CreatedAt string            `json:"createdAt"`
	}
	rows := []secRow{}
	for _, obj := range objs {
		meta := asPartialMeta(obj)
		if meta == nil {
			continue
		}
		rows = append(rows, secRow{
			Name:      meta.Name,
			Labels:    meta.Labels,
			CreatedAt: meta.CreationTimestamp.UTC().Format(timeFormat),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	s.OK(c, rows)
}

// handleSecretDetail GET /namespaces/{ns}/secrets/{name}
// 键名通过按需单次 GET 获取（metadata informer 拿不到 data keys），只提取 keys 后立即丢弃。
func (s *Server) handleSecretDetail(c *gin.Context) {
	s = s.forRequest(c)
	ns, name := c.Param("ns"), c.Param("name")
	sec, err := s.clientset.CoreV1().Secrets(ns).Get(c.Request.Context(), name, metav1.GetOptions{})
	if err != nil {
		Fail(c, http.StatusNotFound, "Secret %s/%s 不存在", ns, name)
		return
	}
	keys := make([]string, 0, len(sec.Data))
	for k := range sec.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// 白名单序列化：只有下方字段，无 data 值
	s.OK(c, gin.H{
		"name":      sec.Name,
		"namespace": sec.Namespace,
		"type":      string(sec.Type),
		"keys":      keys,
		"labels":    sec.Labels,
		"createdAt": sec.CreationTimestamp.UTC().Format(timeFormat),
		"protected": true,
	})
}

func asPartialMeta(obj runtime.Object) *metav1.PartialObjectMetadata {
	if m, ok := obj.(*metav1.PartialObjectMetadata); ok {
		return m
	}
	return nil
}

// ---- Events ----

// handleNamespaceEvents GET /namespaces/{ns}/events?hours=24&severity=warning
func (s *Server) handleNamespaceEvents(c *gin.Context) {
	s = s.forRequest(c)
	ns := c.Param("ns")
	hours := parseHours(c, 24)
	severity := c.Query("severity")
	events, _ := s.cache.Events.List(labels.Everything())

	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour)
	rows := []aggregate.EventSummary{}
	for _, e := range events {
		if e.Regarding.Namespace != ns {
			continue
		}
		if aggregate.EventTime(e).Before(cutoff) {
			continue
		}
		if severity == "warning" && e.Type != "Warning" {
			continue
		}
		rows = append(rows, aggregate.SummarizeEvent(e))
	}
	aggregate.SortEventsByLastSeen(rows)
	if len(rows) > 500 {
		rows = rows[:500]
	}
	s.OK(c, rows)
}
