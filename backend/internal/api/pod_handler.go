package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/logquery"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const maxLogLines = 5000 // 一次性日志上限，防超大响应

// handlePodDetail GET /namespaces/{ns}/pods/{name}
func (s *Server) handlePodDetail(c *gin.Context) {
	s = s.forRequest(c)
	ns, name := c.Param("ns"), c.Param("pod")
	p, err := s.cache.Pods.Pods(ns).Get(name)
	if err != nil {
		Fail(c, http.StatusNotFound, "Pod %s/%s 不存在", ns, name)
		return
	}
	cpu, mem, _ := s.metrics.Snapshot().PodUsage(ns, name)
	summary := aggregate.SummarizePod(p, cpu, mem)
	kind, owner, _ := s.cache.OwningWorkload(p)
	events, _ := s.cache.Events.List(labels.Everything())
	podSet := map[string]struct{}{name: {}}
	var evs []aggregate.EventSummary
	for _, e := range aggregate.EventsForTarget(events, ns, "pod", name, podSet) {
		evs = append(evs, aggregate.SummarizeEvent(e))
	}
	aggregate.SortEventsByLastSeen(evs)
	s.OK(c, gin.H{
		"pod":       summary,
		"ownerKind": kind,
		"ownerName": owner,
		"node":      p.Spec.NodeName,
		"labels":    p.Labels,
		"events":    evs,
	})
}

// handlePodLogs GET /namespaces/{ns}/pods/{name}/logs?container=&tailLines=&previous=
func (s *Server) handlePodLogs(c *gin.Context) {
	s = s.forRequest(c)
	ns, name := c.Param("ns"), c.Param("pod")
	opts, err := parseLogOptions(c)
	if err != nil {
		Fail(c, http.StatusBadRequest, "%s", err.Error())
		return
	}
	window, _ := logquery.ParseTimeWindow(c.Query("range"), c.Query("start"), c.Query("end"), time.Now())
	lines, truncated, err := s.readPodLogs(c.Request.Context(), ns, name, opts, window)
	if err != nil {
		Fail(c, http.StatusBadGateway, "读取日志失败: %v", err)
		return
	}
	s.OK(c, gin.H{
		"pod":        name,
		"container":  opts.Container,
		"lines":      lines,
		"truncated":  truncated,
		"timeWindow": window,
		"timestamps": opts.Timestamps,
	})
}

// handlePodLogStream GET .../logs/stream —— SSE follow。
// 事件格式：event:open → data:{line} → (:ping 心跳 15s) → event:error；
// 绑定 request context，客户端断开即取消，防 goroutine 泄漏。
func (s *Server) handlePodLogStream(c *gin.Context) {
	s = s.forRequest(c)
	ns, name := c.Param("ns"), c.Param("pod")
	opts, err := parseLogOptions(c)
	if err != nil {
		Fail(c, http.StatusBadRequest, "%s", err.Error())
		return
	}
	opts.Follow = true
	window, _ := logquery.ParseTimeWindow(c.Query("range"), c.Query("start"), c.Query("end"), time.Now())
	if window.End != nil || opts.Previous {
		Fail(c, 400, "固定起止时间和上一次运行日志不支持实时跟随")
		return
	}

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	flusher, ok := c.Writer.(interface{ Flush() })
	if !ok {
		Fail(c, http.StatusInternalServerError, "流式响应不可用")
		return
	}

	stream, err := s.clientset.CoreV1().Pods(ns).GetLogs(name, opts).Stream(c.Request.Context())
	if err != nil {
		writeSSE(c.Writer, "error", gin.H{"message": "打开日志流失败: " + err.Error()})
		flusher.Flush()
		return
	}
	defer stream.Close()

	writeSSE(c.Writer, "open", gin.H{"pod": name, "container": opts.Container})
	flusher.Flush()

	ctx := c.Request.Context()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	lines := make(chan string)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stream)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	authorized := func() bool {
		_, valid := s.auth.Validate(c.GetString("authToken"))
		scopeOK := true
		grant := s.accessScope(c)
		if grant.Restricted() {
			root := s
			if s.scope != nil {
				root = s.scope.root
			}
			scopeOK = root.newRequestScope(grant).allowed("pod", ns, name)
		}
		return valid && scopeOK && s.auth.Can(actor(c), "logs.read") && s.allowedPage(actor(c), []string{"applications", "workloads", "overview", "observability"})
	}
	for {
		select {
		case <-ctx.Done():
			return
		case line, ok := <-lines:
			if !authorized() {
				writeSSE(c.Writer, "error", gin.H{"message": "日志权限或登录已失效"})
				flusher.Flush()
				return
			}
			if !ok {
				writeSSE(c.Writer, "end", gin.H{"message": "日志流结束"})
				flusher.Flush()
				return
			}
			writeSSE(c.Writer, "log", gin.H{"line": line})
			flusher.Flush()
		case <-ping.C:
			if !authorized() {
				writeSSE(c.Writer, "error", gin.H{"message": "日志权限或登录已失效"})
				flusher.Flush()
				return
			}
			if _, err := io.WriteString(c.Writer, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// readPodLogs 一次性读取并按行返回。
func (s *Server) readPodLogs(ctx context.Context, ns, name string, opts *corev1.PodLogOptions, window logquery.TimeWindow) ([]string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	tail := maxLogLines
	if opts.TailLines != nil {
		tail = int(*opts.TailLines)
	}
	limit := int64(8 << 20)
	opts.LimitBytes = &limit
	if window.End != nil {
		opts.TailLines = nil
	}
	stream, err := s.clientset.CoreV1().Pods(ns).GetLogs(name, opts).Stream(ctx)
	if err != nil {
		return nil, false, err
	}
	defer stream.Close()

	lines := []string{}
	ring := 0
	scanned := 0
	size := 0
	truncated := false
	scanner := bufio.NewScanner(io.LimitReader(stream, limit+1))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		size += len(line) + 1
		scanned++
		if window.AfterEnd(line) {
			break
		}
		if size >= int(limit) || scanned > 50000 {
			truncated = true
			break
		}
		if window.End != nil && !window.ContainsLine(line) {
			continue
		}
		if len(lines) < tail {
			lines = append(lines, line)
		} else {
			lines[ring] = line
			ring = (ring + 1) % tail
			truncated = true
		}
	}
	if ring > 0 {
		lines = append(append([]string{}, lines[ring:]...), lines[:ring]...)
	}
	return lines, truncated, scanner.Err()
}

// parseLogOptions 解析 container/tailLines/previous 查询参数。
func parseLogOptions(c *gin.Context) (*corev1.PodLogOptions, error) {
	opts := &corev1.PodLogOptions{Container: c.Query("container")}
	window, err := logquery.ParseTimeWindow(c.Query("range"), c.Query("start"), c.Query("end"), time.Now())
	if err != nil {
		return nil, err
	}
	if window.Seconds > 0 {
		opts.SinceSeconds = &window.Seconds
	} else if window.Start != nil {
		opts.SinceTime = &metav1.Time{Time: *window.Start}
	}
	opts.Timestamps = c.Query("timestamps") == "true" || window.Start != nil
	if v := c.Query("tailLines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLogLines {
			return nil, errBadTail
		}
		i := int64(n)
		opts.TailLines = &i
	} else {
		i := int64(500)
		opts.TailLines = &i
	}
	if v := c.Query("previous"); v == "true" || v == "1" {
		opts.Previous = true
	}
	return opts, nil
}

var errBadTail = &badTailError{}

type badTailError struct{}

func (e *badTailError) Error() string { return "tailLines 取值 1-" + strconv.Itoa(maxLogLines) }

func writeSSE(w io.Writer, event string, payload any) {
	data, _ := json.Marshal(payload)
	io.WriteString(w, "event: "+event+"\ndata: "+string(data)+"\n\n")
}
