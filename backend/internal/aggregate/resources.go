package aggregate

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"k3s-ops/backend/internal/k8s"
)

// ResourceTriple 资源水位三元组：capacity（Allocatable）/ requested（spec 求和）/ used（实测）。
// 三者语义不同，绝不混成一个百分比（设计文档 §6.2）。
type ResourceTriple struct {
	CapacityMilli  int64  `json:"capacityMilli"` // CPU millicores
	RequestedMilli int64  `json:"requestedMilli"`
	UsedMilli      int64  `json:"usedMilli"`
	CapacityBytes  int64  `json:"capacityBytes"` // 内存 bytes
	RequestedBytes int64  `json:"requestedBytes"`
	UsedBytes      int64  `json:"usedBytes"`
	SampledAt      string `json:"sampledAt,omitempty"` // metrics 采样时间（used 的）
	UsageKnown     bool   `json:"usageKnown"`          // false 时 used 字段不可信（前端显示 unknown）
}

// podScheduledAndAlive 仅统计已调度且非终态的 Pod（对齐调度语义）。
func podScheduledAndAlive(p *corev1.Pod) bool {
	if p.Spec.NodeName == "" {
		return false
	}
	return p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed
}

// PodRequests 返回 Pod 的容器 requests 求和（简化：不含 initContainers 的 max 语义，注释说明）。
// kubectl 的 Allocated resources 计算取 max(sum(containers), max(initContainers))；
// 平台场景 init 普遍为空或低于常驻容器，取 containers 求和足够近似。
func PodRequests(p *corev1.Pod) (cpuMilli, memBytes int64) {
	for _, c := range p.Spec.Containers {
		if c.Resources.Requests != nil {
			cpuMilli += c.Resources.Requests.Cpu().MilliValue()
			memBytes += c.Resources.Requests.Memory().Value()
		}
	}
	return
}

// ClusterResources 集群级水位：capacity=ΣAllocatable；requested=Σ已调度 Pod requests；used=ΣNodeMetrics。
func ClusterResources(nodes []*corev1.Node, pods []*corev1.Pod, snap *k8s.MetricsSnapshot) ResourceTriple {
	t := ResourceTriple{}
	for _, n := range nodes {
		t.CapacityMilli += n.Status.Allocatable.Cpu().MilliValue()
		t.CapacityBytes += n.Status.Allocatable.Memory().Value()
	}
	for _, p := range pods {
		if !podScheduledAndAlive(p) {
			continue
		}
		c, m := PodRequests(p)
		t.RequestedMilli += c
		t.RequestedBytes += m
	}
	if snap != nil && snap.Fresh() {
		for _, nm := range snap.NodeMetrics {
			t.UsedMilli += nm.Usage.Cpu().MilliValue()
			t.UsedBytes += nm.Usage.Memory().Value()
		}
		t.SampledAt = snap.SampledAt.UTC().Format(timeFormat)
		t.UsageKnown = len(snap.NodeMetrics) > 0
	}
	return t
}

// NodeResources 节点级水位（Allocatable / 本节点 Pod requests / NodeMetrics）。
func NodeResources(n *corev1.Node, podsOnNode []*corev1.Pod, snap *k8s.MetricsSnapshot) ResourceTriple {
	t := ResourceTriple{
		CapacityMilli: n.Status.Allocatable.Cpu().MilliValue(),
		CapacityBytes: n.Status.Allocatable.Memory().Value(),
	}
	for _, p := range podsOnNode {
		if !podScheduledAndAlive(p) {
			continue
		}
		c, m := PodRequests(p)
		t.RequestedMilli += c
		t.RequestedBytes += m
	}
	if c, m, ok := snap.NodeUsage(n.Name); ok && snap.Fresh() {
		t.UsedMilli = c
		t.UsedBytes = m
		t.SampledAt = snap.SampledAt.UTC().Format(timeFormat)
		t.UsageKnown = true
	}
	return t
}

// NamespaceResources 命名空间级水位（无节点容量概念，Capacity 为 0；used 按 PodMetrics 聚合）。
func NamespaceResources(podsInNS []*corev1.Pod, snap *k8s.MetricsSnapshot) ResourceTriple {
	t := ResourceTriple{}
	for _, p := range podsInNS {
		if !podScheduledAndAlive(p) {
			continue
		}
		c, m := PodRequests(p)
		t.RequestedMilli += c
		t.RequestedBytes += m
	}
	if snap != nil && snap.Fresh() {
		known := false
		for _, p := range podsInNS {
			if c, m, ok := snap.PodUsage(p.Namespace, p.Name); ok {
				t.UsedMilli += c
				t.UsedBytes += m
				known = true
			}
		}
		t.UsageKnown = known
		if known {
			t.SampledAt = snap.SampledAt.UTC().Format(timeFormat)
		}
	}
	return t
}

// NodePodCount 返回节点上的非终态 Pod 数。
func NodePodCount(pods []*corev1.Pod, node string) int {
	n := 0
	for _, p := range pods {
		if p.Spec.NodeName == node && podScheduledAndAlive(p) {
			n++
		}
	}
	return n
}

// QuantityString 资源量转可读字符串（表格展示用）。
func QuantityString(q resource.Quantity) string { return q.String() }

const timeFormat = "2006-01-02T15:04:05Z07:00" // RFC3339
