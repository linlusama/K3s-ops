package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/logquery"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

var logReadSlots = make(chan struct{}, 6)

type logPod struct {
	Name       string   `json:"name"`
	Containers []string `json:"containers"`
}
type logTarget struct{ pod, container string }
type logSource struct {
	Key       string   `json:"key"`
	Namespace string   `json:"namespace"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Business  string   `json:"business"`
	Pods      []logPod `json:"pods"`
}

func (s *Server) logSources(f observationFilter) ([]logSource, error) {
	if s.cache == nil || s.cache.Pods == nil {
		return nil, fmt.Errorf("Pod 列表尚未就绪")
	}
	pods, err := s.cache.Pods.List(labels.Everything())
	if err != nil {
		return nil, err
	}
	byKey := map[string]*logSource{}
	for _, p := range pods {
		if !f.namespace(p.Namespace) || s.scope != nil && !s.scope.allowed("pod", p.Namespace, p.Name) {
			continue
		}
		kind, name, ok := s.cache.OwningWorkload(p)
		if !ok {
			kind, name = "pod", p.Name
		}
		business := s.business(p.Namespace, kind, name)
		if f.Business != "" && f.Business != business {
			continue
		}
		key := p.Namespace + "/" + kind + "/" + name
		if byKey[key] == nil {
			byKey[key] = &logSource{Key: key, Namespace: p.Namespace, Kind: kind, Name: name, Business: business, Pods: []logPod{}}
		}
		containers := []string{}
		for _, c := range p.Spec.Containers {
			containers = append(containers, c.Name)
		}
		byKey[key].Pods = append(byKey[key].Pods, logPod{p.Name, containers})
	}
	rows := []logSource{}
	for _, v := range byKey {
		sort.Slice(v.Pods, func(i, j int) bool { return v.Pods[i].Name < v.Pods[j].Name })
		rows = append(rows, *v)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })
	return rows, nil
}
func (s *Server) handleLogSources(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationScope(c)
	if !ok {
		return
	}
	rows, err := s.logSources(f)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	s.OK(c, gin.H{"sources": rows})
}
// parseLogQuery validates the shared time window, filter and run-selection
// parameters for log retrieval and export. On error the response is already
// written and ok is false.
func (s *Server) parseLogQuery(c *gin.Context, f observationFilter) (logquery.TimeWindow, logquery.Filter, bool, bool) {
	window, windowErr := logquery.ParseTimeWindow(f.Range, c.Query("start"), c.Query("end"), time.Now())
	if windowErr != nil {
		Fail(c, 400, "%s", windowErr)
		return window, logquery.Filter{}, false, false
	}
	filter := logquery.Filter{Keyword: strings.TrimSpace(c.Query("keyword")), TraceID: strings.TrimSpace(c.Query("traceId")), Level: logquery.NormalizeLevel(c.Query("level"))}
	if fields := c.Query("fields"); fields != "" {
		if len(fields) > 8192 || json.Unmarshal([]byte(fields), &filter.Fields) != nil {
			Fail(c, 400, "键值条件格式无效")
			return window, filter, false, false
		}
	}
	if err := logquery.Validate(filter); err != nil {
		Fail(c, 400, "%s", err)
		return window, filter, false, false
	}
	// Older clients may still send a tail preference. Search always scans the
	// selected retained time window before limiting the displayed matches.
	if v := c.Query("tailLines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000000 {
			Fail(c, 400, "旧版 tailLines 参数无效，请刷新页面后重试")
			return window, filter, false, false
		}
	}
	previous := c.Query("previous") == "true"
	if v := c.Query("previous"); v != "" && v != "true" && v != "false" {
		Fail(c, 400, "previous 取值 true|false")
		return window, filter, false, false
	}
	return window, filter, previous, true
}

// logQueryTargets narrows a source to the pod/container pairs selected by the
// request; empty selectors mean all pods and all business containers.
func logQueryTargets(c *gin.Context, source *logSource) []logTarget {
	targets := []logTarget{}
	for _, p := range source.Pods {
		if name := c.Query("pod"); name != "" && p.Name != name {
			continue
		}
		for _, name := range p.Containers {
			if selected := c.Query("container"); selected == "" || name == selected {
				targets = append(targets, logTarget{p.Name, name})
			}
		}
	}
	return targets
}

func (s *Server) handleLogQuery(c *gin.Context) {
	s = s.forRequest(c)
	f, ok := s.observationScope(c)
	if !ok {
		return
	}
	window, filter, previous, ok := s.parseLogQuery(c, f)
	if !ok {
		return
	}
	rows, err := s.logSources(f)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	var source *logSource
	for i := range rows {
		if rows[i].Key == c.Query("source") {
			source = &rows[i]
			break
		}
	}
	if source == nil {
		Fail(c, 404, "应用不在当前范围内，或没有可读取的 Pod")
		return
	}
	if s.clientset == nil {
		Fail(c, 503, "Kubernetes 日志连接尚未就绪")
		return
	}
	targets := logQueryTargets(c, source)
	if len(targets) == 0 {
		Fail(c, 404, "实例或容器不在所选应用内")
		return
	}
	if len(targets) > 10 {
		Fail(c, 400, "单次最多检索 10 个容器，请选择实例或容器缩小范围")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	type result struct {
		logquery.SearchResult
		target logTarget
	}
	results := make([]result, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t logTarget) {
			defer wg.Done()
			results[i].target = t
			select {
			case logReadSlots <- struct{}{}:
				defer func() { <-logReadSlots }()
			case <-ctx.Done():
				results[i].Err = ctx.Err()
				return
			}
			opts := &corev1.PodLogOptions{Container: t.container, Timestamps: true, Previous: previous}
			if window.Start != nil {
				opts.SinceTime = &metav1.Time{Time: *window.Start}
			}
			stream, err := s.clientset.CoreV1().Pods(source.Namespace).GetLogs(t.pod, opts).Stream(ctx)
			if err != nil {
				results[i].Err = err
				return
			}
			defer stream.Close()
			results[i].SearchResult = logquery.Search(ctx, stream, logquery.SearchIdentity{Namespace: source.Namespace, Workload: source.Name, Pod: t.pod, Container: t.container}, filter, window, 200)
		}(i, t)
	}
	wg.Wait()
	entries := []logquery.Entry{}
	warnings := []string{}
	scanned, success, matched := 0, 0, 0
	limited := false
	for _, r := range results {
		if r.Err != nil {
			message := r.Err.Error()
			if ctx.Err() != nil {
				message = "查询用时较长，扫描未完成，请缩小时间范围后重试"
			}
			warnings = append(warnings, r.target.pod+" / "+r.target.container+"："+message)
			limited = true
		}
		if r.Err == nil || r.ScannedLines > 0 {
			success++
		}
		scanned += r.ScannedLines
		matched += r.Matched
		entries = append(entries, r.Entries...)
	}
	if success == 0 {
		Fail(c, 502, "所有容器日志读取失败：%s", strings.Join(warnings, "；"))
		return
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return logquery.Newer(entries[i], entries[j])
	})
	if len(entries) > 200 {
		entries = entries[:200]
	}
	for i := range entries {
		entries[i] = logquery.Compact(entries[i])
	}
	s.OK(c, gin.H{"entries": entries, "matched": matched, "scannedLines": scanned, "sources": len(targets), "successfulSources": success, "warnings": warnings, "scanMode": "timeWindow", "complete": !limited, "scanLimited": limited, "resultLimited": matched > 200, "tailLines": 0, "range": f.Range, "timeWindow": window, "previous": previous, "queriedAt": time.Now().UTC().Format(time.RFC3339)})
}
