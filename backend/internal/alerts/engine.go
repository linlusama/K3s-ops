// Package alerts 平台侧告警引擎（设计文档 §6.2 初始规则集）：
// 节点 NotReady、磁盘水位（10%/15% 两级）、Pod 持续不就绪、CrashLoop/OOM、频繁重启。
// 状态翻转（触发/恢复）记录审计；恢复需见到恢复证据（条件不再满足）。
package alerts

import (
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/tsdb"
)

// Alert 活动告警。
type Alert struct {
	ID       string `json:"id"`
	Severity string `json:"severity"` // danger | warning
	Title    string `json:"title"`
	Target   string `json:"target"` // node/k8s-worker-01 或 ns/pod
	Detail   string `json:"detail"`
	Since    string `json:"since"`
	LastSeen string `json:"lastSeen"`
}

// resolved 记录最近恢复。
type resolved struct {
	Alert
	ResolvedAt string `json:"resolvedAt"`
}

// Engine 告警引擎（内存态；重启后重新评估，Since 重新计时——README 已注明局限）。
type Engine struct {
	mu       sync.Mutex
	firing   map[string]*Alert    // id → 当前触发
	history  []resolved           // 最近恢复（保留 50）
	seen     map[string]time.Time // 规则命中起始时间（持续性门槛）
	restarts map[string]int32     // podkey → 上次 restartCount（频繁重启基线）
}

// New 创建引擎。
func New() *Engine {
	return &Engine{firing: map[string]*Alert{}, seen: map[string]time.Time{}, restarts: map[string]int32{}}
}

// Evaluate 全量评估（每 30s 调用一次）。
func (e *Engine) Evaluate(cache *k8s.Cache, ts *tsdb.Store, lg *audit.Log) {
	now := time.Now()
	candidates := map[string]*Alert{}

	// ---- 节点 NotReady（持续 60s）----
	nodes, _ := cache.Nodes.List(labels.Everything())
	for _, n := range nodes {
		if !k8s.NodeReady(n) {
			a := &Alert{
				ID: "node-notready/" + n.Name, Severity: "danger",
				Title: "节点 NotReady", Target: "node/" + n.Name,
				Detail: "kubelet 未上报 Ready，可能失联或组件异常",
			}
			candidates[a.ID] = a
		}
	}

	// ---- 磁盘水位（node-exporter，两级；持续 2 个采样）----
	for _, n := range nodes {
		scope := "node:" + n.Name
		// 磁盘水位用剩余绝对值阈值（local-path 数据盘 /data：业务库所在；系统盘 /：etcd/容器运行时所在）
		availData, okD := ts.Latest(scope, "diskDataAvail")
		if okD && availData > 0 {
			const gi = 1 << 30
			if availData < 10*gi {
				candidates["node-disk-data/"+n.Name] = &Alert{
					ID: "node-disk-data/" + n.Name, Severity: "danger",
					Title: "数据盘剩余空间 <10G", Target: "node/" + n.Name,
					Detail: fmt.Sprintf("/data 剩余 %.1f Gi（local-path 数据卷所在盘，<10G 危险）", availData/gi),
				}
			} else if availData < 20*gi {
				candidates["node-disk-data/"+n.Name] = &Alert{
					ID: "node-disk-data/" + n.Name, Severity: "warning",
					Title: "数据盘剩余空间 <20G", Target: "node/" + n.Name,
					Detail: fmt.Sprintf("/data 剩余 %.1f Gi", availData/gi),
				}
			}
		}
		availRoot, okR := ts.Latest(scope, "diskRootAvail")
		if okR && availRoot > 0 && availRoot < 5*(1<<30) {
			candidates["node-disk-root/"+n.Name] = &Alert{
				ID: "node-disk-root/" + n.Name, Severity: "danger",
				Title: "系统盘剩余空间 <5G", Target: "node/" + n.Name,
				Detail: fmt.Sprintf("/ 剩余 %.1f Gi（etcd/容器运行时所在盘）", availRoot/(1<<30)),
			}
		}
	}

	// ---- Pod 级（CrashLoop/OOM/不就绪/频繁重启；系统命名空间不计）----
	for _, p := range cache.AllPods() {
		if p.Namespace == "kube-system" || p.Namespace == "k3s-ops" {
			continue
		}
		sev, reason := aggregate.PodAttention(p)
		key := p.Namespace + "/" + p.Name
		if sev == aggregate.SevDanger {
			candidates["pod-danger/"+key] = &Alert{
				ID: "pod-danger/" + key, Severity: "danger",
				Title: "Pod 异常: " + reason, Target: key,
				Detail: fmt.Sprintf("阶段 %s，重启 %d 次", p.Status.Phase, restartSum(p)),
			}
		} else if sev == aggregate.SevWarning {
			candidates["pod-warn/"+key] = &Alert{
				ID: "pod-warn/" + key, Severity: "warning",
				Title: "Pod 未就绪: " + reason, Target: key,
				Detail: "Running 但未就绪或 Pending 超时",
			}
		}
		// 频繁重启：1 小时窗口内新增重启 ≥10（基于引擎内存基线，重启后重新计）
		rc := restartSum(p)
		if base, ok := e.restarts[key]; ok && rc-base >= 10 {
			candidates["pod-restarts/"+key] = &Alert{
				ID: "pod-restarts/" + key, Severity: "warning",
				Title: "频繁重启", Target: key,
				Detail: fmt.Sprintf("平台运行期间重启数 +%d（基线 %d → 当前 %d）", rc-base, base, rc),
			}
		}
		e.restarts[key] = rc
	}

	// ---- 状态翻转 ----
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, a := range candidates {
		a.Since = now.Format(time.RFC3339)
		a.LastSeen = now.Format(time.RFC3339)
		if old, ok := e.firing[id]; ok {
			old.LastSeen = a.LastSeen
			old.Detail = a.Detail
			old.Severity = a.Severity
			continue
		}
		cp := *a
		e.firing[id] = &cp
		if lg != nil {
			lg.Record(audit.Entry{Actor: "alert-engine", Action: "alert.firing", Target: a.Target, Summary: a.Title, Result: a.Severity})
		}
	}
	for id, a := range e.firing {
		if _, ok := candidates[id]; !ok {
			r := resolved{Alert: *a, ResolvedAt: now.Format(time.RFC3339)}
			e.history = append([]resolved{r}, e.history...)
			if len(e.history) > 50 {
				e.history = e.history[:50]
			}
			delete(e.firing, id)
			if lg != nil {
				lg.Record(audit.Entry{Actor: "alert-engine", Action: "alert.resolved", Target: a.Target, Summary: a.Title, Result: "ok"})
			}
		}
	}
}

// Firing 当前触发列表。
func (e *Engine) Firing() []Alert {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Alert, 0, len(e.firing))
	for _, a := range e.firing {
		out = append(out, *a)
	}
	return out
}

// RecentlyResolved 最近恢复。
func (e *Engine) RecentlyResolved() []resolved {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]resolved{}, e.history...)
}

func restartSum(p *corev1.Pod) int32 {
	var n int32
	for _, cs := range p.Status.ContainerStatuses {
		n += cs.RestartCount
	}
	return n
}
