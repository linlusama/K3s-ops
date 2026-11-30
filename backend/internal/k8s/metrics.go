package k8s

import (
	"context"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	metricsclientset "k8s.io/metrics/pkg/client/clientset/versioned"
)

// MetricsSnapshot 即时指标快照（来自 metrics-server）。
// 语义约束：usage（metrics-server，15-60s 滞后）≠ requested（spec 求和），
// 所有对外展示必须携带 sampledAt，不得渲染为"实时精确值"。
type MetricsSnapshot struct {
	NodeMetrics map[string]*metricsv1beta1.NodeMetrics // key: node name
	PodMetrics  map[string]*metricsv1beta1.PodMetrics  // key: ns/name
	SampledAt   time.Time                              // 取条目自带 window 时间戳的最大值
	FetchedAt   time.Time
	Err         string // 最近一次拉取错误（保留旧快照时展示）
}

// MetricsPoller 周期拉取 metrics API 的内存快照持有者。
type MetricsPoller struct {
	client   *metricsclientset.Clientset
	interval time.Duration

	mu   sync.RWMutex
	snap *MetricsSnapshot
}

// NewMetricsPoller 创建并启动轮询 goroutine。
func NewMetricsPoller(ctx context.Context, client *metricsclientset.Clientset, interval time.Duration) *MetricsPoller {
	p := &MetricsPoller{client: client, interval: interval}
	go p.loop(ctx)
	return p
}

func (p *MetricsPoller) loop(ctx context.Context) {
	p.fetch(ctx)
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.fetch(ctx)
		}
	}
}

func (p *MetricsPoller) fetch(ctx context.Context) {
	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	snap := &MetricsSnapshot{
		NodeMetrics: map[string]*metricsv1beta1.NodeMetrics{},
		PodMetrics:  map[string]*metricsv1beta1.PodMetrics{},
		FetchedAt:   time.Now(),
	}

	nodes, err := p.client.MetricsV1beta1().NodeMetricses().List(fctx, metav1.ListOptions{})
	if err != nil {
		p.keepOld(err)
		return
	}
	var latest time.Time
	for i := range nodes.Items {
		nm := &nodes.Items[i]
		snap.NodeMetrics[nm.Name] = nm
		if nm.Timestamp.Time.After(latest) {
			latest = nm.Timestamp.Time
		}
	}

	pods, err := p.client.MetricsV1beta1().PodMetricses(metav1.NamespaceAll).List(fctx, metav1.ListOptions{})
	if err != nil {
		p.keepOld(err)
		return
	}
	for i := range pods.Items {
		pm := &pods.Items[i]
		snap.PodMetrics[pm.Namespace+"/"+pm.Name] = pm
		if pm.Timestamp.Time.After(latest) {
			latest = pm.Timestamp.Time
		}
	}
	snap.SampledAt = latest
	if snap.SampledAt.IsZero() {
		snap.SampledAt = snap.FetchedAt
	}

	p.mu.Lock()
	p.snap = snap
	p.mu.Unlock()
}

// keepOld 拉取失败时保留旧快照并记录错误（页面降级而非报错）。
func (p *MetricsPoller) keepOld(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.snap != nil {
		p.snap.Err = err.Error()
		p.snap.FetchedAt = time.Now()
	} else {
		p.snap = &MetricsSnapshot{FetchedAt: time.Now(), Err: err.Error()}
	}
}

// Snapshot 返回当前快照（可能为 nil：尚未完成首次拉取）。
func (p *MetricsPoller) Snapshot() *MetricsSnapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.snap
}

// Fresh 快照是否新鲜（< 2min）；超龄时相关字段应降级为 unknown。
func (s *MetricsSnapshot) Fresh() bool {
	return s != nil && !s.SampledAt.IsZero() && time.Since(s.SampledAt) < 2*time.Minute
}

// PodUsage 返回某 Pod 的 CPU(millicores)/内存(bytes) 用量。
func (s *MetricsSnapshot) PodUsage(ns, name string) (cpuMilli int64, memBytes int64, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	pm, ok := s.PodMetrics[ns+"/"+name]
	if !ok {
		return 0, 0, false
	}
	for _, c := range pm.Containers {
		cpuMilli += c.Usage.Cpu().MilliValue()
		memBytes += c.Usage.Memory().Value()
	}
	return cpuMilli, memBytes, true
}

// NodeUsage 返回某节点的 CPU/内存用量。
func (s *MetricsSnapshot) NodeUsage(node string) (cpuMilli int64, memBytes int64, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	nm, ok := s.NodeMetrics[node]
	if !ok {
		return 0, 0, false
	}
	return nm.Usage.Cpu().MilliValue(), nm.Usage.Memory().Value(), true
}
