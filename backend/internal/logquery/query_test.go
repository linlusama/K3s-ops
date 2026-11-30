package logquery

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestJSONFieldsPreserveIDsAndRespectContainerIdentity(t *testing.T) {
	rows := Parse([]string{`2026-10-26T09:00:00.000000001Z {"level":"warning","message":"付款失败","user":{"id":9007199254740993},"ok":false,"namespace":"private","traceId":"abc"}`}, "dev", "api", "api-1", "app")
	row := rows[0]
	if row.Level != "WARN" || row.Message != "付款失败" || row.Fields["user.id"] != "9007199254740993" || row.Fields["ok"] != "false" || row.Fields["namespace"] != "dev" {
		t.Fatalf("invalid parsed record: %+v", row)
	}
	filter := Filter{Keyword: "失败", Level: "WARN", Fields: []FieldFilter{{"user.id", "equals", "9007199254740993"}, {"traceId", "exists", ""}}}
	if !Match(row, filter) {
		t.Fatal("nested fields and multi-condition matching failed")
	}
	filter.Fields = append(filter.Fields, FieldFilter{"missing", "notEquals", "x"})
	if Match(row, filter) {
		t.Fatal("absent fields should not satisfy inequality")
	}
}
func TestJavaStacksAndContextRemainTogether(t *testing.T) {
	lines := []string{"2026-10-26T09:00:00Z INFO before", `2026-10-26T09:00:01Z ERROR job failed traceId=abc userId=123 task="Course Remind"`, "2026-10-26T09:00:01Z java.lang.RuntimeException: boom", "2026-10-26T09:00:01Z \tat com.example.Job.run(Job.java:12)", "2026-10-26T09:00:01Z Caused by: java.io.IOException: reset", "2026-10-26T09:00:02Z INFO after"}
	rows := Parse(lines, "test-b", "cyan", "cyan-1", "app")
	if len(rows) != 3 || rows[1].EndLine != 5 || len(rows[1].Before) != 1 || len(rows[1].After) != 1 {
		t.Fatalf("lost stack or context: %+v", rows)
	}
	if !Match(rows[1], Filter{Keyword: "IOException", Fields: []FieldFilter{{"task", "equals", "Course Remind"}, {"traceId", "contains", "AB"}}}) {
		t.Fatal("stack content and quoted KV should be searchable")
	}
	if Match(rows[1], Filter{Keyword: "INFO after"}) {
		t.Fatal("context must not produce a false match")
	}
}
func TestFiltersAreLiteralAndValidated(t *testing.T) {
	row := Parse([]string{`INFO path=/a?x=[1].* userId=12`}, "dev", "api", "p", "app")[0]
	if !Match(row, Filter{Keyword: "[1].*"}) || Match(row, Filter{Fields: []FieldFilter{{"userId", "equals", "1"}}}) {
		t.Fatal("literal and exact match changed")
	}
	for _, filter := range []Filter{{Keyword: strings.Repeat("a", 257)}, {Level: "SQL"}, {Fields: []FieldFilter{{"a", "regex", ".*"}}}, {Fields: []FieldFilter{{"", "exists", ""}}}} {
		if Validate(filter) == nil {
			t.Fatalf("accepted invalid filter: %+v", filter)
		}
	}
}
func TestLongUnicodeRecordsAreMarkedAndBounded(t *testing.T) {
	row := Parse([]string{strings.Repeat("中", 10000)}, "dev", "api", "p", "app")[0]
	compact := Compact(row)
	if !compact.Truncated || len(compact.Raw) > 16387 || !utf8.ValidString(compact.Raw) {
		t.Fatal("invalid compact record")
	}
	if Match(row, Filter{Level: "ERROR"}) {
		t.Fatal("unknown text turned into an error record")
	}
}
