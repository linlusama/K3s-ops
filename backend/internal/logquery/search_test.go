package logquery

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

var searchIdentity = SearchIdentity{"dev", "api", "api-pod", "app"}

func TestStreamingSearchPreservesStackFiltersAndNearbyContext(t *testing.T) {
	lines := []string{"2026-10-26T09:00:00Z INFO before", `2026-10-26T09:00:01Z ERROR traceId="literal[1].*" userId=12 failed`, "2026-10-26T09:00:01Z java.lang.RuntimeException: boom", "2026-10-26T09:00:01Z \tat com.example.Task.run(Task.java:1)", "2026-10-26T09:00:01Z Caused by: java.io.IOException: reset", "2026-10-26T09:00:02Z INFO after", "2026-10-26T09:00:03Z INFO context-two", "2026-10-26T09:00:04Z INFO context-three"}
	f := Filter{TraceID: "literal[1].*", Keyword: "IOException", Level: "ERROR", Fields: []FieldFilter{{"userId", "equals", "12"}}}
	r := Search(context.Background(), strings.NewReader(strings.Join(lines, "\n")), searchIdentity, f, TimeWindow{}, 200)
	if !r.Complete || r.Err != nil || r.ScannedLines != len(lines) || r.Matched != 1 || len(r.Entries) != 1 {
		t.Fatal(r)
	}
	e := r.Entries[0]
	if e.Line != 2 || e.EndLine != 5 || len(e.Before) != 1 || len(e.After) != 3 || !strings.Contains(e.Raw, "IOException") || e.Fields["traceId"] != "literal[1].*" {
		t.Fatal(e)
	}
	f.Keyword = "context-two"
	if r := Search(context.Background(), strings.NewReader(strings.Join(lines, "\n")), searchIdentity, f, TimeWindow{}, 200); r.Matched != 0 {
		t.Fatal("neighbouring context caused a false trace match", r)
	}
}

func TestStreamingSearchBoundsResultsAfterCountingAndMatchingFullRecords(t *testing.T) {
	var text strings.Builder
	for i := 0; i < 1500; i++ {
		text.WriteString("2026-10-26T09:00:00Z INFO ready\n")
	}
	r := Search(context.Background(), strings.NewReader(text.String()), searchIdentity, Filter{}, TimeWindow{}, 200)
	if r.Matched != 1500 || len(r.Entries) != 200 || !r.Complete || r.ScannedLines != 1500 {
		t.Fatal(r)
	}
	for _, e := range r.Entries {
		if e.Line < 1301 {
			t.Fatal("latest matches were replaced by earlier output", e.Line)
		}
	}
	long := "2026-10-26T09:00:00Z ERROR traceId=opaque\n" + strings.Repeat("2026-10-26T09:00:00Z \tat example.Task.run(Task.java:1)\n", 10000) + "2026-10-26T09:00:00Z Caused by: IOException: unique-end\n"
	r = Search(context.Background(), strings.NewReader(long), searchIdentity, Filter{TraceID: "opaque", Keyword: "unique-end"}, TimeWindow{}, 200)
	if r.Matched != 1 || !r.Entries[0].Truncated || len(r.Entries[0].Raw) > 16387 || !r.Complete {
		t.Fatal("long stack was truncated before matching", r.Matched)
	}
}

func TestStreamingSearchAppliesTimeBeforeMatchingAndDoesNotReportErrorsAsEmptySuccess(t *testing.T) {
	a := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	b := a.Add(time.Minute)
	lines := "2026-10-26T08:59:59Z ERROR tid=abc\n2026-10-26T09:00:00Z ERROR tid=abc\n2026-10-26T09:01:00Z ERROR tid=abc\n"
	r := Search(context.Background(), strings.NewReader(lines), searchIdentity, Filter{TraceID: "abc"}, TimeWindow{Start: &a, End: &b}, 200)
	if r.Matched != 1 || r.Entries[0].Timestamp != "2026-10-26T09:00:00Z" {
		t.Fatal(r)
	}
	r = Search(context.Background(), io.MultiReader(strings.NewReader(lines), brokenSearchReader{}), searchIdentity, Filter{TraceID: "abc"}, TimeWindow{}, 200)
	if r.Complete || r.Err == nil || r.Matched != 3 || len(r.Entries) != 3 {
		t.Fatal("partial scan discarded matches or claimed completion", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = Search(ctx, strings.NewReader(lines), searchIdentity, Filter{}, TimeWindow{}, 200)
	if r.Complete || !errors.Is(r.Err, context.Canceled) {
		t.Fatal("cancellation became a complete empty search", r)
	}
}

type brokenSearchReader struct{}

func (brokenSearchReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
