// Package tsdb 平台内置环形时序存储：每 30s 采样集群/节点资源与磁盘水位，保留 7 天。
// 数据口径与 UI 完全一致（used=metrics-server 实测、requested=Pod spec 求和、capacity=Allocatable）——
// 不把瞬时值伪装成历史：落盘的每个点都是当时的真实采样。
// 阶段4b 如需 PromQL/Grafana 可再引入 Prometheus，本包届时可平移为远端查询。
package tsdb

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/k8s"
)

// Point 单个采样点 [unix秒, 值]。
type Point [2]float64

// Series 一条序列。
type Series struct {
	Name   string  `json:"name"`
	Points []Point `json:"points"`
}

// nodeSample 节点级采样（CPU/内存 millicores/bytes + 磁盘可用 bytes）。
type nodeSample struct {
	CPUUsedMilli  float64 `json:"cu"`
	CPUReqMilli   float64 `json:"cr"`
	CPUCapMilli   float64 `json:"cc"`
	MemUsedBytes  float64 `json:"mu"`
	MemReqBytes   float64 `json:"mr"`
	MemCapBytes   float64 `json:"mc"`
	DiskRootAvail float64 `json:"dr"`
	DiskRootTotal float64 `json:"drt"`
	DiskDataAvail float64 `json:"dd"`
	DiskDataTotal float64 `json:"ddt"`
}

// record JSONL 落盘记录（集群 + 全部节点一起写一行，重放简单）。
type record struct {
	At      int64                  `json:"at"`
	Cluster map[string]float64     `json:"cluster,omitempty"` // cpuUsed/cpuReq/cpuCap/memUsed/memReq/memCap
	Nodes   map[string]*nodeSample `json:"nodes,omitempty"`
}

// Store 环形采样器。
type Store struct {
	mu     sync.RWMutex
	path   string
	window time.Duration
	maxPts int

	cluster map[string][]Point            // 序列名 → 点
	nodes   map[string]map[string][]Point // node → 序列名 → 点

	f *os.File
	w *bufio.Writer

	NodeExporterPort int // 0=不采集磁盘
}

const seriesCount = 6

// Open 打开/重放历史并返回采样器。
func Open(path string, window time.Duration) (*Store, error) {
	s := &Store{
		path: path, window: window,
		cluster: map[string][]Point{},
		nodes:   map[string]map[string][]Point{},
	}
	s.maxPts = int(window / (30 * time.Second))
	// 重放
	if raw, err := os.ReadFile(path); err == nil {
		cutoff := time.Now().Add(-window).Unix()
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		for {
			var r record
			if dec.Decode(&r) != nil {
				break
			}
			if r.At < cutoff {
				continue
			}
			s.ingest(&r)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	s.f, s.w = f, bufio.NewWriter(f)
	return s, nil
}

// Close 关闭落盘。
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w != nil {
		_ = s.w.Flush()
	}
	if s.f != nil {
		return s.f.Close()
	}
	return nil
}

func (s *Store) ingest(r *record) {
	t := float64(r.At)
	for k, v := range r.Cluster {
		s.cluster[k] = append(s.cluster[k], Point{t, v})
	}
	for name, ns := range r.Nodes {
		if s.nodes[name] == nil {
			s.nodes[name] = map[string][]Point{}
		}
		add := func(key string, v float64) {
			if v > 0 {
				s.nodes[name][key] = append(s.nodes[name][key], Point{t, v})
			}
		}
		add("cpuUsed", ns.CPUUsedMilli)
		add("cpuReq", ns.CPUReqMilli)
		add("cpuCap", ns.CPUCapMilli)
		add("memUsed", ns.MemUsedBytes)
		add("memReq", ns.MemReqBytes)
		add("memCap", ns.MemCapBytes)
		add("diskRootAvail", ns.DiskRootAvail)
		add("diskDataAvail", ns.DiskDataAvail)
	}
}

// Sample 执行一次采样并落盘（由后台 ticker 调用）。
func (s *Store) Sample(cache *k8s.Cache, snap *k8s.MetricsSnapshot) {
	r := &record{At: time.Now().Unix(), Cluster: map[string]float64{}, Nodes: map[string]*nodeSample{}}

	nodes, _ := cache.Nodes.List(labels.Everything())
	pods := cache.AllPods()
	t := aggregate.ClusterResources(nodes, pods, snap)
	r.Cluster["cpuUsed"] = float64(t.UsedMilli)
	r.Cluster["cpuReq"] = float64(t.RequestedMilli)
	r.Cluster["cpuCap"] = float64(t.CapacityMilli)
	r.Cluster["memUsed"] = float64(t.UsedBytes)
	r.Cluster["memReq"] = float64(t.RequestedBytes)
	r.Cluster["memCap"] = float64(t.CapacityBytes)

	for _, n := range nodes {
		onNode := podsOnNode(pods, n.Name)
		nt := aggregate.NodeResources(n, onNode, snap)
		ns := &nodeSample{
			CPUUsedMilli: float64(nt.UsedMilli), CPUReqMilli: float64(nt.RequestedMilli), CPUCapMilli: float64(nt.CapacityMilli),
			MemUsedBytes: float64(nt.UsedBytes), MemReqBytes: float64(nt.RequestedBytes), MemCapBytes: float64(nt.CapacityBytes),
		}
		if s.NodeExporterPort > 0 {
			if ip := internalIP(n); ip != "" {
				ne := fetchDisk(ip, s.NodeExporterPort)
				ns.DiskRootAvail, ns.DiskRootTotal = ne.rootAvail, ne.rootTotal
				ns.DiskDataAvail, ns.DiskDataTotal = ne.dataAvail, ne.dataTotal
			}
		}
		r.Nodes[n.Name] = ns
	}

	s.mu.Lock()
	s.ingest(r)
	s.trimLocked()
	if s.w != nil {
		if data, err := json.Marshal(r); err == nil {
			s.w.Write(append(data, '\n'))
			s.w.Flush()
		}
	}
	s.mu.Unlock()
}

func (s *Store) trimLocked() {
	cutoff := float64(time.Now().Add(-s.window).Unix())
	for k, pts := range s.cluster {
		s.cluster[k] = trimPts(pts, cutoff, s.maxPts)
	}
	for name := range s.nodes {
		for k, pts := range s.nodes[name] {
			s.nodes[name][k] = trimPts(pts, cutoff, s.maxPts)
		}
	}
}

func trimPts(pts []Point, cutoff float64, max int) []Point {
	i := 0
	for i < len(pts) && pts[i][0] < cutoff {
		i++
	}
	if i > 0 {
		pts = pts[i:]
	}
	if len(pts) > max {
		pts = pts[len(pts)-max:]
	}
	return pts
}

// Query 查询序列（scope="cluster" 或 "node:<name>"），rangeWindow 内降采样至 ≤600 点。
func (s *Store) Query(scope, name string, window time.Duration) ([]Point, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pts []Point
	if scope == "cluster" {
		pts = append(pts, s.cluster[name]...)
	} else if node, ok := strings.CutPrefix(scope, "node:"); ok {
		if s.nodes[node] == nil {
			return nil, fmt.Errorf("无节点 %s 的采样", node)
		}
		pts = append(pts, s.nodes[node][name]...)
	} else {
		return nil, fmt.Errorf("scope 取值 cluster | node:<name>")
	}
	cutoff := float64(time.Now().Add(-window).Unix())
	out := make([]Point, 0, len(pts))
	for _, p := range pts {
		if p[0] >= cutoff {
			out = append(out, p)
		}
	}
	// 降采样：超过 600 点均匀抽样
	if len(out) > 600 {
		step := float64(len(out)) / 600
		down := make([]Point, 0, 601)
		for f := 0.0; f < float64(len(out)); f += step {
			down = append(down, out[int(f)])
		}
		out = down
	}
	return out, nil
}

// Latest 返回某序列最新值（告警引擎用）。
func (s *Store) Latest(scope, name string) (float64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pts []Point
	if scope == "cluster" {
		pts = s.cluster[name]
	} else if node, ok := strings.CutPrefix(scope, "node:"); ok {
		if s.nodes[node] != nil {
			pts = s.nodes[node][name]
		}
	}
	if len(pts) == 0 {
		return 0, false
	}
	return pts[len(pts)-1][1], true
}

// -------- node-exporter 磁盘采集 --------

type diskInfo struct{ rootAvail, rootTotal, dataAvail, dataTotal float64 }

var fsLineRe = regexp.MustCompile(`^node_filesystem_avail_bytes\{[^}]*mountpoint="([^"]+)"[^}]*\}\s+([0-9.e+]+)`)
var fsSizeRe = regexp.MustCompile(`^node_filesystem_size_bytes\{[^}]*mountpoint="([^"]+)"[^}]*\}\s+([0-9.e+]+)`)

func fetchDisk(ip string, port int) diskInfo {
	var d diskInfo
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://%s:%d/metrics", ip, port))
	if err != nil {
		return d
	}
	defer resp.Body.Close()
	avail := map[string]float64{}
	total := map[string]float64{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if m := fsLineRe.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[2], 64); err == nil {
				avail[m[1]] = v
			}
		}
		if m := fsSizeRe.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[2], 64); err == nil {
				total[m[1]] = v
			}
		}
	}
	d.rootAvail, d.rootTotal = avail["/"], total["/"]
	d.dataAvail, d.dataTotal = avail["/data"], total["/data"]
	return d
}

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
