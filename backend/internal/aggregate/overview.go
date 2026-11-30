package aggregate

import (
	"sort"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/registry"
)

// OverviewStats 全局数字卡。
type OverviewStats struct {
	Nodes        NodeStats `json:"nodes"`
	Namespaces   int       `json:"namespaces"`
	Environments int       `json:"environments"` // 业务环境数
	Pods         PodStats  `json:"pods"`
}

// NodeStats 节点统计。
type NodeStats struct {
	Total int `json:"total"`
	Ready int `json:"ready"`
}

// PodStats Pod 统计（attention = danger + warning）。
type PodStats struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Attention int `json:"attention"`
}

// AttentionItem "需要处理"列表条目。
type AttentionItem struct {
	Kind      string   `json:"kind"` // pod|pvc|component
	Severity  Severity `json:"severity"`
	Namespace string   `json:"namespace,omitempty"`
	Name      string   `json:"name"`
	Reason    string   `json:"reason"`
	Message   string   `json:"message,omitempty"`
	LastSeen  string   `json:"lastSeen,omitempty"`
}

// OverviewData GET /overview 的 data 载荷。
type OverviewData struct {
	Cluster    ClusterInfo       `json:"cluster"`
	Components []ComponentStatus `json:"components"`
	Stats      OverviewStats     `json:"stats"`
	Resources  ResourceTriple    `json:"resources"`
	Attention  []AttentionItem   `json:"attention"`
}

// ClusterInfo 集群基本信息。
type ClusterInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	APIServer string `json:"apiServer"`
}

// BuildOverview 聚合首页数据。version 由调用方注入（启动时缓存）。
func BuildOverview(cache *k8s.Cache, state StateProvider, snap *k8s.MetricsSnapshot, reg *registry.Registry, info ClusterInfo) OverviewData {
	nodes, _ := cache.Nodes.List(labels.Everything())
	nss, _ := cache.Namespaces.List(labels.Everything())
	pods := cache.AllPods()

	out := OverviewData{Cluster: info}

	// 健康条
	out.Components = HealthComponents(cache, state, snap)

	// 数字卡
	ns := NodeStats{Total: len(nodes)}
	for _, n := range nodes {
		if k8s.NodeReady(n) {
			ns.Ready++
		}
	}
	ps := PodStats{Total: len(pods)}
	for _, p := range pods {
		switch p.Status.Phase {
		case corev1.PodRunning, corev1.PodPending:
			ps.Running++ // 活跃口径：非终态
		}
		if sev, _ := PodAttention(p); sev == SevDanger || sev == SevWarning {
			ps.Attention++
		}
	}
	out.Stats = OverviewStats{
		Nodes:        ns,
		Namespaces:   len(nss),
		Environments: reg.BusinessCount(),
		Pods:         ps,
	}

	// 资源水位
	out.Resources = ClusterResources(nodes, pods, snap)

	// 需要处理：异常 Pod + 异常 PVC + 异常组件，danger 优先
	out.Attention = buildAttention(cache, pods, out.Components)
	if out.Attention == nil {
		out.Attention = []AttentionItem{} // JSON 序列化为 [] 而非 null
	}
	return out
}

func buildAttention(cache *k8s.Cache, pods []*corev1.Pod, comps []ComponentStatus) []AttentionItem {
	var items []AttentionItem
	for _, p := range pods {
		sev, reason := PodAttention(p)
		if sev != SevDanger && sev != SevWarning {
			continue
		}
		msg := ""
		for _, cs := range p.Status.ContainerStatuses {
			if cs.State.Waiting != nil && cs.State.Waiting.Message != "" {
				msg = cs.State.Waiting.Message
				break
			}
		}
		items = append(items, AttentionItem{
			Kind: "pod", Severity: sev, Namespace: p.Namespace, Name: p.Name,
			Reason: reason, Message: truncate(msg, 160), LastSeen: p.CreationTimestamp.UTC().Format(timeFormat),
		})
	}
	pvcs, _ := cache.PVCs.List(labels.Everything())
	for _, pvc := range pvcs {
		if pvc.Status.Phase == corev1.ClaimLost || pvc.Status.Phase == corev1.ClaimPending {
			items = append(items, AttentionItem{
				Kind: "pvc", Severity: SevWarning, Namespace: pvc.Namespace, Name: pvc.Name,
				Reason: string(pvc.Status.Phase), LastSeen: pvc.CreationTimestamp.UTC().Format(timeFormat),
			})
		}
	}
	for _, c := range comps {
		if c.Status == CompDown {
			items = append(items, AttentionItem{Kind: "component", Severity: SevDanger, Name: c.Key, Reason: "down", Message: c.Detail})
		} else if c.Status == CompDegraded {
			items = append(items, AttentionItem{Kind: "component", Severity: SevWarning, Name: c.Key, Reason: "degraded", Message: c.Detail})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Severity != items[j].Severity {
			return items[i].Severity == SevDanger
		}
		return items[i].LastSeen > items[j].LastSeen
	})
	return items
}

// EventsTimelineHour 事件时间线的按小时分桶。
type EventsTimelineHour struct {
	HourStart string `json:"hourStart"` // RFC3339，整点
	Warning   int    `json:"warning"`
	Normal    int    `json:"normal"`
}
