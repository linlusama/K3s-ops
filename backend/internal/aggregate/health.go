package aggregate

import (
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/k8s"
)

// ComponentStatus 首页健康条的单个组件状态。
type ComponentStatus struct {
	Key    string `json:"key"`    // api|etcd|traefik|dns|metrics|storage|nodes
	Status string `json:"status"` // healthy|degraded|down|unknown
	Detail string `json:"detail"`
}

// 组件状态值
const (
	CompHealthy  = "healthy"
	CompDegraded = "degraded"
	CompDown     = "down"
	CompUnknown  = "unknown"
)

// StateProvider 提供集群连通快照（*k8s.ClusterState 实现之）。
type StateProvider interface {
	Snapshot() k8s.StateSnapshot
}

// HealthComponents 计算健康条 7 组件。
// 规则（设计文档 §3.3）：stale 时全部强制 unknown——灰色表示未知，绝不用绿色替代。
func HealthComponents(cache *k8s.Cache, state StateProvider, snap *k8s.MetricsSnapshot) []ComponentStatus {
	st := state.Snapshot()
	comps := make([]ComponentStatus, 0, 7)

	// API Server：探活结果
	api := ComponentStatus{Key: "api", Status: CompHealthy, Detail: "API Server 正常"}
	if !st.Connected {
		api.Status = CompDown
		api.Detail = "探活失败: " + truncate(st.LastProbeErr, 80)
	}
	comps = append(comps, maskWhenStale(api, st.Stale))

	// etcd：readyz etcd 条目 + 控制面节点 Ready
	etcd := ComponentStatus{Key: "etcd"}
	cpReady, cpTotal := controlPlaneStats(cache)
	switch {
	case st.EtcdOK && cpReady == cpTotal && cpTotal > 0:
		etcd.Status = CompHealthy
		etcd.Detail = "etcd ok；控制面 " + strconv.Itoa(cpReady) + "/" + strconv.Itoa(cpTotal) + " Ready"
	case cpReady == 0 && !st.EtcdOK:
		etcd.Status = CompDown
		etcd.Detail = "etcd readyz=fail；控制面 0/" + strconv.Itoa(cpTotal) + " Ready"
	default:
		etcd.Status = CompDegraded
		etcd.Detail = "etcd readyz=" + boolText(st.EtcdOK) + "；控制面 " + strconv.Itoa(cpReady) + "/" + strconv.Itoa(cpTotal) + " Ready"
	}
	comps = append(comps, maskWhenStale(etcd, st.Stale))

	// Traefik / CoreDNS：Deployment 就绪副本
	comps = append(comps, maskWhenStale(deploymentComponent(cache, "traefik", "kube-system", "traefik", "Ingress 控制器"), st.Stale))
	comps = append(comps, maskWhenStale(deploymentComponent(cache, "dns", "kube-system", "coredns", "CoreDNS"), st.Stale))

	// metrics-server：Deployment 就绪 + 快照新鲜度
	mc := deploymentComponent(cache, "metrics", "kube-system", "metrics-server", "即时指标")
	if mc.Status == CompHealthy && snap != nil && snap.Fresh() {
		mc.Detail += "；采样 " + shortTime(snap.SampledAt)
	} else if mc.Status == CompHealthy {
		mc.Status = CompDegraded
		mc.Detail += "；指标快照缺失/过期"
	}
	comps = append(comps, maskWhenStale(mc, st.Stale))

	// 存储：local-path-provisioner
	sc := deploymentComponent(cache, "storage", "kube-system", "local-path-provisioner", "local-path 存储")
	comps = append(comps, maskWhenStale(sc, st.Stale))

	// 节点
	nodes, _ := cache.Nodes.List(labels.Everything())
	ready := 0
	for _, n := range nodes {
		if k8s.NodeReady(n) {
			ready++
		}
	}
	nc := ComponentStatus{Key: "nodes", Detail: strconv.Itoa(ready) + "/" + strconv.Itoa(len(nodes)) + " Ready"}
	switch {
	case len(nodes) == 0:
		nc.Status = CompUnknown
	case ready == len(nodes):
		nc.Status = CompHealthy
	case ready == 0:
		nc.Status = CompDown
	default:
		nc.Status = CompDegraded
	}
	comps = append(comps, maskWhenStale(nc, st.Stale))

	return comps
}

// deploymentComponent 按命名空间/名称探测 Deployment 就绪状态。
func deploymentComponent(cache *k8s.Cache, key, ns, name, display string) ComponentStatus {
	c := ComponentStatus{Key: key, Detail: display}
	d, err := cache.Deployments.Deployments(ns).Get(name)
	if err != nil {
		c.Status = CompUnknown
		c.Detail += "（未发现）"
		return c
	}
	desired := int32(0)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	c.Detail += " " + strconv.Itoa(int(d.Status.ReadyReplicas)) + "/" + strconv.Itoa(int(desired))
	switch {
	case desired > 0 && d.Status.ReadyReplicas == desired:
		c.Status = CompHealthy
	case d.Status.ReadyReplicas > 0:
		c.Status = CompDegraded
	default:
		c.Status = CompDown
	}
	return c
}

// controlPlaneStats 统计 control-plane 节点 Ready 情况。
func controlPlaneStats(cache *k8s.Cache) (ready, total int) {
	nodes, _ := cache.Nodes.List(labels.Everything())
	for _, n := range nodes {
		_, cp := n.Labels["node-role.kubernetes.io/control-plane"]
		_, legacy := n.Labels["node-role.kubernetes.io/master"]
		if cp || legacy {
			total++
			if k8s.NodeReady(n) {
				ready++
			}
		}
	}
	return
}

func maskWhenStale(c ComponentStatus, stale bool) ComponentStatus {
	if stale {
		c.Status = CompUnknown
		c.Detail = "数据可能过期"
	}
	return c
}

func boolText(b bool) string {
	if b {
		return "ok"
	}
	return "fail"
}

func shortTime(t time.Time) string {
	s := t.Format("15:04:05")
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
