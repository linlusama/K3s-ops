package k8s

import (
	"context"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/discovery"
)

// ClusterState 维护与 API Server 的连通状态，供"数据可能过期"标记。
// 已知局限（阶段1接受）：API 存活但 watch 静默断开的极端场景检测不到；
// 阶段2将引入 resourceVersion 前进性校验。
type ClusterState struct {
	discovery *discovery.DiscoveryClient

	mu            sync.RWMutex
	connected     bool
	lastSyncAt    time.Time // 最近一次成功探活
	lastProbeAt   time.Time
	lastProbeErr  string
	etcdOK        bool // /readyz?verbose 中 etcd 相关条目
	etcdCheckedAt time.Time
}

// StateSnapshot 暴露给响应信封 meta 的只读快照。
type StateSnapshot struct {
	Connected    bool      `json:"connected"`
	Stale        bool      `json:"stale"`
	LastSyncAt   time.Time `json:"lastSyncAt"`
	LastProbeAt  time.Time `json:"lastProbeAt"`
	LastProbeErr string    `json:"lastProbeErr,omitempty"`
	EtcdOK       bool      `json:"etcdOk"`
}

// NewClusterState 创建状态追踪器并开始后台心跳。
func NewClusterState(ctx context.Context, dc *discovery.DiscoveryClient) *ClusterState {
	s := &ClusterState{discovery: dc}
	go s.loop(ctx)
	return s
}

func (s *ClusterState) loop(ctx context.Context) {
	s.probe(ctx) // 启动即探测一次
	s.probeReadyz(ctx)
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	readyz := time.NewTicker(30 * time.Second)
	defer readyz.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.probe(ctx)
		case <-readyz.C:
			s.probeReadyz(ctx)
		}
	}
}

// probe 打 /livez；成功视为连接恢复并刷新 lastSyncAt。
func (s *ClusterState) probe(ctx context.Context) {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := s.discovery.RESTClient().Get().AbsPath("/livez").Do(pctx).Error()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastProbeAt = time.Now()
	if err != nil {
		s.connected = false
		s.lastProbeErr = err.Error()
		return
	}
	s.connected = true
	s.lastSyncAt = s.lastProbeAt
	s.lastProbeErr = ""
}

// probeReadyz 解析 /readyz?verbose 中 etcd 相关条目（healthz 端点带 [+]etcd ok 行）。
func (s *ClusterState) probeReadyz(ctx context.Context) {
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := s.discovery.RESTClient().Get().AbsPath("/readyz").Param("verbose", "true").Do(pctx).Raw()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.etcdCheckedAt = time.Now()
	if err != nil {
		s.etcdOK = false
		return
	}
	ok := true
	found := false
	for _, line := range strings.Split(string(body), "\n") {
		if strings.Contains(line, "etcd") {
			found = true
			if !strings.Contains(line, "ok") {
				ok = false
			}
		}
	}
	s.etcdOK = found && ok
}

// Snapshot 返回当前状态；stale = 断连 或 最近成功同步距今 > 30s。
func (s *ClusterState) Snapshot() StateSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stale := !s.connected || time.Since(s.lastSyncAt) > 30*time.Second
	return StateSnapshot{
		Connected:    s.connected,
		Stale:        stale,
		LastSyncAt:   s.lastSyncAt,
		LastProbeAt:  s.lastProbeAt,
		LastProbeErr: s.lastProbeErr,
		EtcdOK:       s.etcdOK,
	}
}

// InformerSyncStatus 返回各 informer 的同步状态（供 /sync-status）。
func (c *Cache) InformerSyncStatus() map[string]bool {
	out := make(map[string]bool, len(c.informers))
	for i, inf := range c.informers {
		out[c.informerNames[i]] = inf.HasSynced()
	}
	return out
}
