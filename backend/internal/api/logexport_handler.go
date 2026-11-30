package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/logquery"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// 导出与检索共用读取并发闸与 7 天窗口约束；文件体积与行数上限保护平台
// 内存与浏览器，达到上限即截断并在文末注明。
const (
	maxExportLines    = 100000
	maxExportBytes    = 64 << 20
	exportScanTimeout = 5 * time.Minute
)

var errExportBudget = errors.New("export budget reached")

type exportStats struct {
	exported  int
	scanned   int
	bytes     int64
	truncated bool
}

func (s *Server) handleLogExport(c *gin.Context) {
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
	source := resolveLogSource(rows, c.Query("source"), f.Namespace, c.Query("pod"))
	if source == nil {
		Fail(c, 404, "应用或实例不在当前范围内，或没有可读取的 Pod")
		return
	}
	targets := logQueryTargets(c, source)
	if len(targets) == 0 {
		Fail(c, 404, "实例或容器不在所选应用内")
		return
	}
	if len(targets) > 10 {
		Fail(c, 400, "单次最多导出 10 个容器，请选择实例或容器缩小范围")
		return
	}
	if s.clientset == nil {
		Fail(c, 503, "Kubernetes 日志连接尚未就绪")
		return
	}

	now := time.Now()
	c.Writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.Writer.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": exportLogFilename(source, now)}))
	c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
	c.Writer.WriteHeader(http.StatusOK)

	ctx, cancel := context.WithTimeout(c.Request.Context(), exportScanTimeout)
	defer cancel()

	stats := &exportStats{}
	warnings := []string{}
	write := func(text string) {
		n, _ := io.WriteString(c.Writer, text)
		stats.bytes += int64(n)
	}
	write("# k3s-ops 日志导出\n")
	write("# 导出于 " + now.Format("2006-01-02 15:04:05 -0700 MST") + "\n")
	write("# 应用: " + source.Key + " · 业务: " + sourceBusinessName(source.Business) + "\n")
	write("# 范围: " + exportTargetSummary(targets, previous) + "\n")
	write("# 时间窗: " + describeLogWindow(window) + "\n")
	write("# 筛选: " + describeLogFilter(filter) + "\n")
	write(fmt.Sprintf("# 上限: %d 行 / %d MB，达到后截断\n", maxExportLines, maxExportBytes/(1<<20)))
	write("# 说明: 仅导出节点仍保留的容器日志；日志轮转、容器重建或实例被替换后较早记录可能已不存在。\n")
	if window.Range == "all" {
		write("# 提示: 本次未限定开始时间，将从节点保留的全部日志开始扫描。\n")
	}
	flushResponse(c)

	for _, t := range targets {
		if stats.truncated {
			break
		}
		write("\n===== " + t.pod + " / " + t.container + " =====\n")
		scanned, err := s.streamLogTarget(ctx, source, t, window, filter, previous, stats, write)
		stats.scanned += scanned
		if err != nil {
			if errors.Is(err, errExportBudget) {
				stats.truncated = true
				break
			}
			message := err.Error()
			if ctx.Err() != nil {
				message = "导出用时较长，扫描未完成"
				stats.truncated = true
			}
			warnings = append(warnings, t.pod+" / "+t.container+"："+message)
		}
		flushResponse(c)
	}

	write("\n# ---- 导出结束 ----\n")
	write("# 导出行数: " + strconv.Itoa(stats.exported) + " 行 · 扫描: " + strconv.Itoa(stats.scanned) + " 行 · 大小: " + strconv.FormatInt(stats.bytes>>10, 10) + " KB\n")
	if stats.truncated {
		write("# 截断: 达到行数或体积上限，未导出的部分请缩小时间范围或增加筛选条件后再次导出。\n")
	}
	for _, w := range warnings {
		write("# 警告: " + strings.ReplaceAll(strings.ReplaceAll(w, "\r", " "), "\n", " ") + "\n")
	}
	flushResponse(c)
}

// streamLogTarget acquires a read slot, streams one pod/container log through
// the export filter, and releases the slot when done.
func (s *Server) streamLogTarget(ctx context.Context, source *logSource, t logTarget, window logquery.TimeWindow, filter logquery.Filter, previous bool, stats *exportStats, write func(string)) (int, error) {
	select {
	case logReadSlots <- struct{}{}:
		defer func() { <-logReadSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	opts := &corev1.PodLogOptions{Container: t.container, Timestamps: true, Previous: previous}
	if window.Start != nil {
		opts.SinceTime = &metav1.Time{Time: *window.Start}
	}
	stream, err := s.clientset.CoreV1().Pods(source.Namespace).GetLogs(t.pod, opts).Stream(ctx)
	if err != nil {
		return 0, err
	}
	defer stream.Close()
	_, scanned, err := logquery.ExportScan(ctx, stream, logquery.SearchIdentity{Namespace: source.Namespace, Workload: source.Name, Pod: t.pod, Container: t.container}, filter, window, func(line string) error {
		if stats.exported >= maxExportLines || stats.bytes >= maxExportBytes {
			stats.truncated = true
			return errExportBudget
		}
		stats.exported++
		write(line + "\n")
		return nil
	})
	return scanned, err
}

// resolveLogSource matches the explicit source key first; a bare namespace+pod
// pair (instance log viewer) maps to the workload that owns the pod.
func resolveLogSource(rows []logSource, sourceKey, namespace, pod string) *logSource {
	if sourceKey != "" {
		for i := range rows {
			if rows[i].Key == sourceKey {
				return &rows[i]
			}
		}
		return nil
	}
	if pod == "" {
		return nil
	}
	for i := range rows {
		if rows[i].Namespace != namespace {
			continue
		}
		for _, p := range rows[i].Pods {
			if p.Name == pod {
				return &rows[i]
			}
		}
	}
	return nil
}

func flushResponse(c *gin.Context) {
	if f, ok := c.Writer.(http.Flusher); ok {
		f.Flush()
	}
}

func exportLogFilename(source *logSource, now time.Time) string {
	parts := []string{"logs", source.Namespace, source.Name, now.UTC().Format("20060102-150405")}
	for i, p := range parts {
		parts[i] = sanitizeFilenamePart(p)
	}
	return strings.Join(parts, "_") + ".log"
}

func sanitizeFilenamePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

func describeLogWindow(window logquery.TimeWindow) string {
	format := func(t *time.Time) string {
		if t == nil {
			return "不限"
		}
		return t.UTC().Format(time.RFC3339)
	}
	if window.Range == "all" {
		return "全部保留日志（不设开始时间）"
	}
	start, end := format(window.Start), format(window.End)
	if window.End == nil {
		end = "现在"
	}
	return start + " ~ " + end + "（UTC，" + window.Range + "）"
}

func describeLogFilter(filter logquery.Filter) string {
	clean := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "), "\t", " ")
	}
	parts := []string{}
	if filter.Keyword != "" {
		parts = append(parts, "关键词="+clean(filter.Keyword))
	}
	if filter.TraceID != "" {
		parts = append(parts, "TraceID="+clean(filter.TraceID))
	}
	if filter.Level != "" {
		parts = append(parts, "级别="+filter.Level)
	}
	for _, v := range filter.Fields {
		operator := map[string]string{"equals": "=", "contains": "包含", "notEquals": "≠", "exists": "存在"}[v.Operator]
		if operator == "" {
			operator = v.Operator
		}
		parts = append(parts, clean(v.Key)+operator+clean(v.Value))
	}
	if len(parts) == 0 {
		return "无（导出时间窗内全部日志记录）"
	}
	return strings.Join(parts, " · ")
}

func exportTargetSummary(targets []logTarget, previous bool) string {
	pods := map[string]bool{}
	containers := map[string]bool{}
	for _, t := range targets {
		pods[t.pod] = true
		containers[t.container] = true
	}
	podText := "全部实例（" + strconv.Itoa(len(pods)) + " 个在范围内）"
	if len(pods) == 1 {
		podText = targets[0].pod
	}
	containerText := "全部业务容器（" + strconv.Itoa(len(containers)) + " 个）"
	if len(containers) == 1 {
		containerText = targets[0].container
	}
	if previous {
		return podText + " · " + containerText + " · 上次容器运行"
	}
	return podText + " · " + containerText
}

func sourceBusinessName(business string) string {
	if business == "" {
		return "未分组"
	}
	return business
}
