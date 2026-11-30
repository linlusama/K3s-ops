package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/k8s"
)

const timeFormat = "2006-01-02T15:04:05Z07:00" // RFC3339

// clusterBrief /clusters 列表项。
type clusterBrief struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	APIServer string `json:"apiServer"`
	Version   string `json:"version"`
	NodeCount int    `json:"nodeCount"`
}

// handleClusters GET /api/v1/clusters —— 阶段1恒为单集群。
func (s *Server) handleClusters(c *gin.Context) {
	s = s.forRequest(c)
	nodes, _ := s.cache.Nodes.List(labels.Everything())
	s.OK(c, []clusterBrief{{
		ID:        s.cfg.ClusterID,
		Name:      s.cfg.ClusterName,
		APIServer: s.apiServer,
		Version:   s.version,
		NodeCount: len(nodes),
	}})
}

// handleOverview GET /clusters/{cid}/overview
func (s *Server) handleOverview(c *gin.Context) {
	s = s.forRequest(c)
	info := aggregate.ClusterInfo{
		ID: s.cfg.ClusterID, Name: s.cfg.ClusterName,
		Version: s.version, APIServer: s.apiServer,
	}
	data := aggregate.BuildOverview(s.cache, s.state, s.metrics.Snapshot(), s.reg, info)
	if s.scope != nil {
		data.Components = []aggregate.ComponentStatus{}
		out := []aggregate.AttentionItem{}
		for _, a := range data.Attention {
			if a.Namespace != "" {
				out = append(out, a)
			}
		}
		data.Attention = out
		data.Resources = aggregate.NamespaceResources(s.cache.AllPods(), s.metrics.Snapshot())
	}
	s.OK(c, data)
}

// handleHealthComponents GET /clusters/{cid}/health/components
func (s *Server) handleHealthComponents(c *gin.Context) {
	s = s.forRequest(c)
	if s.scope != nil {
		s.OK(c, []aggregate.ComponentStatus{})
		return
	}
	s.OK(c, aggregate.HealthComponents(s.cache, s.state, s.metrics.Snapshot()))
}

// handleSyncStatus GET /clusters/{cid}/sync-status
func (s *Server) handleSyncStatus(c *gin.Context) {
	s = s.forRequest(c)
	snap := s.state.Snapshot()
	s.OK(c, gin.H{
		"connected":    snap.Connected,
		"stale":        snap.Stale,
		"lastSyncAt":   snap.LastSyncAt,
		"lastProbeAt":  snap.LastProbeAt,
		"lastProbeErr": snap.LastProbeErr,
		"etcdOk":       snap.EtcdOK,
		"informers":    s.cache.InformerSyncStatus(),
	})
}

// handleClusterUsage GET /clusters/{cid}/metrics/usage
func (s *Server) handleClusterUsage(c *gin.Context) {
	s = s.forRequest(c)
	nodes, _ := s.cache.Nodes.List(labels.Everything())
	if s.scope != nil {
		s.OK(c, aggregate.NamespaceResources(s.cache.AllPods(), s.metrics.Snapshot()))
		return
	}
	s.OK(c, aggregate.ClusterResources(nodes, s.cache.AllPods(), s.metrics.Snapshot()))
}

// handleEventsTimeline GET /clusters/{cid}/events/timeline?hours=24
func (s *Server) handleEventsTimeline(c *gin.Context) {
	s = s.forRequest(c)
	hours := parseHours(c, 24)
	if hours < 1 || hours > 168 {
		Fail(c, http.StatusBadRequest, "hours 取值 1-168")
		return
	}
	events, _ := s.cache.Events.List(labels.Everything())
	s.OK(c, aggregate.TimelineBucket(events, hours, time.Now()))
}

// nodeRow 节点列表行。
type nodeRow struct {
	Name           string                   `json:"name"`
	Roles          []string                 `json:"roles"`
	InternalIP     string                   `json:"internalIP"`
	Ready          bool                     `json:"ready"`
	Unschedulable  bool                     `json:"unschedulable"`
	Version        string                   `json:"version"`
	OSImage        string                   `json:"osImage"`
	Taints         []string                 `json:"taints"`
	PodCount       int                      `json:"podCount"`
	PodCapacity    int                      `json:"podCapacity"`
	Resources      aggregate.ResourceTriple `json:"resources"`
	MemoryPressure bool                     `json:"memoryPressure"`
	DiskPressure   bool                     `json:"diskPressure"`
	CreatedAt      string                   `json:"createdAt"`
}

// handleNodes GET /clusters/{cid}/nodes
func (s *Server) handleNodes(c *gin.Context) {
	s = s.forRequest(c)
	nodes, _ := s.cache.Nodes.List(labels.Everything())
	pods := s.cache.AllPods()
	snap := s.metrics.Snapshot()

	rows := make([]nodeRow, 0, len(nodes))
	for _, n := range nodes {
		onNode := podsOnNode(pods, n.Name)
		row := nodeRow{
			Name:          n.Name,
			Roles:         k8s.NodeRoles(n),
			InternalIP:    internalIP(n),
			Ready:         k8s.NodeReady(n),
			Unschedulable: n.Spec.Unschedulable,
			Version:       n.Status.NodeInfo.KubeletVersion,
			OSImage:       n.Status.NodeInfo.OSImage,
			PodCount:      len(onNode),
			PodCapacity:   parseIntSafe(n.Status.Allocatable.Pods().String()),
			Resources:     aggregate.NodeResources(n, onNode, snap),
			CreatedAt:     n.CreationTimestamp.UTC().Format(timeFormat),
		}
		for _, t := range n.Spec.Taints {
			row.Taints = append(row.Taints, t.Key+"="+t.Value+":"+string(t.Effect))
		}
		for _, cond := range n.Status.Conditions {
			switch cond.Type {
			case corev1.NodeMemoryPressure:
				row.MemoryPressure = cond.Status == corev1.ConditionTrue
			case corev1.NodeDiskPressure:
				row.DiskPressure = cond.Status == corev1.ConditionTrue
			}
		}
		rows = append(rows, row)
	}
	s.OK(c, rows)
}

// handleNodeDetail GET /clusters/{cid}/nodes/{name}
func (s *Server) handleNodeDetail(c *gin.Context) {
	s = s.forRequest(c)
	name := c.Param("name")
	n, err := s.cache.Nodes.Get(name)
	if err != nil {
		Fail(c, http.StatusNotFound, "节点 %s 不存在", name)
		return
	}
	pods := s.cache.AllPods()
	snap := s.metrics.Snapshot()
	onNode := podsOnNode(pods, name)

	podSummaries := make([]aggregate.PodSummary, 0, len(onNode))
	for _, p := range onNode {
		cpu, mem, _ := snap.PodUsage(p.Namespace, p.Name)
		podSummaries = append(podSummaries, aggregate.SummarizePod(p, cpu, mem))
	}
	taints := make([]map[string]string, 0, len(n.Spec.Taints))
	for _, t := range n.Spec.Taints {
		taints = append(taints, map[string]string{"key": t.Key, "value": t.Value, "effect": string(t.Effect)})
	}
	s.OK(c, gin.H{
		"name":             n.Name,
		"roles":            k8s.NodeRoles(n),
		"internalIP":       internalIP(n),
		"ready":            k8s.NodeReady(n),
		"unschedulable":    n.Spec.Unschedulable,
		"version":          n.Status.NodeInfo.KubeletVersion,
		"osImage":          n.Status.NodeInfo.OSImage,
		"kernel":           n.Status.NodeInfo.KernelVersion,
		"containerRuntime": n.Status.NodeInfo.ContainerRuntimeVersion,
		"createdAt":        n.CreationTimestamp.UTC().Format(timeFormat),
		"taints":           taints,
		"labels":           n.Labels,
		"resources":        aggregate.NodeResources(n, onNode, snap),
		"pods":             podSummaries,
	})
}

// podsOnNode 节点上的非终态 Pod。
func podsOnNode(pods []*corev1.Pod, node string) []*corev1.Pod {
	var out []*corev1.Pod
	for _, p := range pods {
		if p.Spec.NodeName == node {
			out = append(out, p)
		}
	}
	return out
}

func internalIP(n *corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	return ""
}

func parseHours(c *gin.Context, def int) int {
	v := c.Query("hours")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func parseIntSafe(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}
