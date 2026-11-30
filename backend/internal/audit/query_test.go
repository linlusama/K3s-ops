package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSearchFiltersScopeBeforePaginationAndPreservesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	var data strings.Builder
	for i := 0; i < 260; i++ {
		e := Entry{At: start.Add(time.Duration(i) * time.Minute), Actor: "admin", Action: "application.rename", Namespace: "dev", Business: "cyan", Target: "deployment/api", Result: "ok"}
		if i%2 == 0 {
			e.Namespace = "test-b"
			e.Business = "gold"
		}
		b, _ := json.Marshal(e)
		data.Write(b)
		data.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	filter := Filter{Page: 2, Size: 20, Actor: "ADMIN", Event: "operation", Result: "success", Start: start, End: start.Add(24 * time.Hour), Allow: func(e Entry) bool { return e.Namespace == "dev" && e.Business == "cyan" }}
	page, err := l.Search(filter)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 130 || len(page.Entries) != 20 || !page.Entries[0].At.Equal(start.Add(219*time.Minute)) {
		t.Fatal("incorrect scope/order/pagination", page)
	}
	filter.Query = "api cyan"
	if p, _ := l.Search(filter); p.Total != 130 {
		t.Fatal("search missed old scoped records")
	}
	filter.Actor = "another"
	if p, _ := l.Search(filter); p.Total != 0 || p.Entries == nil {
		t.Fatal("empty should be a JSON array")
	}
}
func TestOperationAndExecutionRecordsAreSeparateAndRestartPersistent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, _ := Open(path)
	l.Record(Entry{Actor: "admin", Action: "application.resources", Result: "submitted"})
	if err := l.RecordRequired(Entry{Event: "operation", Actor: "admin", Action: "application.resources", Result: "submitted", Namespace: "dev", Business: "gold"}); err != nil {
		t.Fatal(err)
	}
	l.Close()
	l, _ = Open(path)
	defer l.Close()
	p, err := l.Search(Filter{Event: "operation"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 1 || p.Entries[0].ID == "" || p.Entries[0].At.IsZero() || p.Entries[0].Business != "gold" {
		t.Fatal(p)
	}
	if got := l.Query("admin", "application", "", 100); len(got) != 2 {
		t.Fatal("old API compatibility")
	}
}
func TestSnapshotTimePreventsNewRowsFromShiftingPagination(t *testing.T) {
	l, _ := Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	defer l.Close()
	for i := 0; i < 24; i++ {
		l.Record(Entry{Event: "operation", Actor: "admin", Action: "pod.restart", Result: "ok"})
	}
	p, _ := l.Search(Filter{Event: "operation", Page: 1, Size: 20})
	l.Record(Entry{Event: "operation", Actor: "admin", Action: "pod.restart", Result: "ok"})
	next, _ := l.Search(Filter{Event: "operation", Page: 2, Size: 20, End: p.AsOf})
	if p.Total != 24 || next.Total != 24 || len(next.Entries) != 4 || next.Entries[0].ID == p.Entries[len(p.Entries)-1].ID {
		t.Fatal("snapshot shifted", p.Total, next.Total)
	}
}
func TestInvalidAuditDataIsReportedAndNotShownAsNoOperations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	os.WriteFile(path, []byte("{broken\n"), 0600)
	l, _ := Open(path)
	defer l.Close()
	if _, err := l.Search(Filter{}); err == nil {
		t.Fatal("corrupt history silently hidden")
	}
}
