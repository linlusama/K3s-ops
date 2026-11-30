package logquery

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func exportWindow(t *testing.T, start, end string) TimeWindow {
	t.Helper()
	w, err := ParseTimeWindow("custom", start, end, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

const exportSample = `2026-11-19T08:00:00Z INFO warmup userId=1
2026-11-19T08:00:01Z ERROR job failed traceId=abc userId=123
2026-11-19T08:00:01Z java.lang.RuntimeException: boom IOException
2026-11-19T08:00:01Z 	at com.example.Job.run(Job.java:12)
2026-11-19T08:00:02Z INFO after userId=123
2026-11-19T08:00:03Z DEBUG tail`

func runExport(t *testing.T, filter Filter, window TimeWindow) (lines []string, matched, scanned int) {
	t.Helper()
	var emitErr error
	matched, scanned, emitErr = ExportScan(context.Background(), strings.NewReader(exportSample), SearchIdentity{Namespace: "test-b", Workload: "cyan-api", Pod: "cyan-api-pod", Container: "app"}, filter, window, func(line string) error {
		lines = append(lines, line)
		return nil
	})
	if emitErr != nil {
		t.Fatal(emitErr)
	}
	return lines, matched, scanned
}

func TestExportScanMirrorsSearchRecordSemantics(t *testing.T) {
	window := exportWindow(t, "2026-11-19T07:00:00Z", "2026-11-19T09:00:00Z")
	// 无筛选：全部记录与其堆栈行一起导出。
	lines, matched, scanned := runExport(t, Filter{}, window)
	if matched != 4 || scanned != 6 || len(lines) != 6 {
		t.Fatalf("unfiltered export changed shape: matched=%d scanned=%d lines=%d", matched, scanned, len(lines))
	}
	// 关键词命中在堆栈续行上时，整条记录（含首行）都导出。
	lines, matched, _ = runExport(t, Filter{Keyword: "IOException"}, window)
	if matched != 1 || len(lines) != 3 || !strings.Contains(lines[0], "ERROR job failed") || !strings.Contains(lines[2], "Job.run") {
		t.Fatalf("stack keyword did not keep the whole record: %+v", lines)
	}
	// 字段与级别来自首行解析。
	lines, matched, _ = runExport(t, Filter{Level: "INFO", Fields: []FieldFilter{{"userId", "equals", "123"}}}, window)
	if matched != 1 || len(lines) != 1 || !strings.Contains(lines[0], "INFO after") {
		t.Fatalf("level+field filter mismatch: %+v", lines)
	}
	// 与 Search 的 matched 计数一致。
	search := Search(context.Background(), strings.NewReader(exportSample), SearchIdentity{Namespace: "test-b", Workload: "cyan-api", Pod: "cyan-api-pod", Container: "app"}, Filter{Keyword: "userId"}, window, 200)
	_, matched, _ = runExport(t, Filter{Keyword: "userId"}, window)
	if matched != search.Matched {
		t.Fatalf("export matched %d but search matched %d", matched, search.Matched)
	}
}

func TestExportScanRespectsWindowBounds(t *testing.T) {
	// [08:00:01, 08:00:02)：ERROR 记录（含堆栈续行）在窗内，其余记录被排除。
	window := exportWindow(t, "2026-11-19T08:00:01Z", "2026-11-19T08:00:02Z")
	lines, matched, scanned := runExport(t, Filter{}, window)
	if matched != 1 || scanned != 5 || len(lines) != 3 || !strings.Contains(lines[0], "ERROR job failed") || !strings.Contains(lines[2], "Job.run") {
		t.Fatalf("window bounds not applied: matched=%d scanned=%d lines=%+v", matched, scanned, lines)
	}
	if strings.Contains(strings.Join(lines, "\n"), "warmup") || strings.Contains(strings.Join(lines, "\n"), "DEBUG tail") {
		t.Fatalf("lines outside the window leaked: %+v", lines)
	}
}

func TestExportScanStopsOnEmitError(t *testing.T) {
	window := exportWindow(t, "2026-11-19T07:00:00Z", "2026-11-19T09:00:00Z")
	sentinel := errors.New("stop")
	var seen []string
	_, _, err := ExportScan(context.Background(), strings.NewReader(exportSample), SearchIdentity{}, Filter{}, window, func(line string) error {
		seen = append(seen, line)
		if len(seen) == 2 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("emit error not reported: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("scan continued after emit error: %+v", seen)
	}
}
