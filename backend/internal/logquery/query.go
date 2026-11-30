// Package logquery parses and filters bounded container-log snapshots.
package logquery

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type FieldFilter struct {
	Key      string `json:"key"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}
type Filter struct {
	Keyword string
	TraceID string
	Level   string
	Fields  []FieldFilter
}
type Entry struct {
	ID        string            `json:"id"`
	Timestamp string            `json:"timestamp"`
	Namespace string            `json:"namespace"`
	Workload  string            `json:"workload"`
	Pod       string            `json:"pod"`
	Container string            `json:"container"`
	Level     string            `json:"level"`
	Message   string            `json:"message"`
	Raw       string            `json:"raw"`
	Fields    map[string]string `json:"fields"`
	Line      int               `json:"line"`
	EndLine   int               `json:"endLine"`
	Before    []string          `json:"before"`
	After     []string          `json:"after"`
	Truncated bool              `json:"truncated"`
}

var levelPattern = regexp.MustCompile(`\b(TRACE|DEBUG|INFO|WARN(?:ING)?|ERROR|FATAL)\b`)
var pairPattern = regexp.MustCompile(`(?:^|[\s,;\[({])([a-zA-Z_][a-zA-Z0-9_.-]{0,63})\s*[=:]\s*("(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;\]\)}]+)`)
var stackPattern = regexp.MustCompile(`^(\s+(?:at\s|\.\.\.|Suppressed:)|Caused by:|Suppressed:|[\w.$]+(?:Exception|Error)(?::|$))`)

func NormalizeLevel(v string) string {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "WARNING" {
		return "WARN"
	}
	return v
}
func Validate(f Filter) error {
	if len(f.TraceID) > 256 || strings.ContainsAny(f.TraceID, "\r\n\x00") {
		return fmt.Errorf("Trace ID 最多 256 字节，不能包含换行或控制字符")
	}
	if len(f.Keyword) > 256 || len(f.Fields) > 6 {
		return fmt.Errorf("关键词最多 256 字节，键值条件最多 6 个")
	}
	switch f.Level {
	case "", "TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL", "UNKNOWN":
	default:
		return fmt.Errorf("日志级别无效")
	}
	for _, v := range f.Fields {
		if strings.TrimSpace(v.Key) == "" || len(v.Key) > 128 || len(v.Value) > 256 {
			return fmt.Errorf("字段名必填且最多 128 字节，字段值最多 256 字节")
		}
		switch v.Operator {
		case "equals", "contains", "notEquals", "exists":
		default:
			return fmt.Errorf("字段运算符无效")
		}
	}
	return nil
}

func splitTimestamp(raw string) (string, string) {
	if head, tail, ok := strings.Cut(raw, " "); ok {
		if t, e := time.Parse(time.RFC3339Nano, head); e == nil {
			return t.UTC().Format(time.RFC3339Nano), tail
		}
	}
	return "", raw
}

// Parse keeps Java stack traces with their parent record. Metadata and context
// come from this one container only; records are never joined across sources.
func Parse(lines []string, namespace, workload, pod, container string) []Entry {
	entries := []Entry{}
	for i, line := range lines {
		ts, body := splitTimestamp(line)
		if len(entries) > 0 && stackPattern.MatchString(body) {
			e := &entries[len(entries)-1]
			e.Raw += "\n" + body
			e.EndLine = i + 1
			continue
		}
		e := Entry{ID: namespace + "/" + pod + "/" + container + fmt.Sprint(":", i+1), Timestamp: ts, Namespace: namespace, Workload: workload, Pod: pod, Container: container, Raw: body, Fields: map[string]string{}, Line: i + 1, EndLine: i + 1, Before: []string{}, After: []string{}}
		entries = append(entries, e)
	}
	for i := range entries {
		e := &entries[i]
		parseFields(e)
		for n := max(0, e.Line-4); n < e.Line-1; n++ {
			e.Before = append(e.Before, lines[n])
		}
		for n := e.EndLine; n < min(len(lines), e.EndLine+3); n++ {
			e.After = append(e.After, lines[n])
		}
	}
	return entries
}

func parseFields(e *Entry) {
	e.Level = "UNKNOWN"
	e.Message = e.Raw
	first, _, _ := strings.Cut(e.Raw, "\n")
	jsonText := strings.TrimSpace(first)
	if pos := strings.Index(jsonText, "{"); pos >= 0 {
		jsonText = jsonText[pos:]
	}
	var object map[string]any
	decoder := json.NewDecoder(strings.NewReader(jsonText))
	decoder.UseNumber()
	if strings.HasPrefix(jsonText, "{") && decoder.Decode(&object) == nil && object != nil {
		flatten(e.Fields, "", object, 0)
		for _, key := range []string{"message", "msg", "log", "body"} {
			if value, ok := e.Fields[key]; ok {
				e.Message = value
				break
			}
		}
	}
	for _, m := range pairPattern.FindAllStringSubmatch(e.Raw, 128) {
		value := strings.Trim(m[2], "\"'")
		if strings.HasPrefix(m[2], "\"") {
			var decoded string
			if json.Unmarshal([]byte(m[2]), &decoded) == nil {
				value = decoded
			}
		}
		if _, ok := e.Fields[m[1]]; !ok {
			e.Fields[m[1]] = value
		}
	}
	for _, key := range []string{"level", "severity", "log.level", "logLevel"} {
		if v, ok := e.Fields[key]; ok {
			level := NormalizeLevel(v)
			switch level {
			case "TRACE", "DEBUG", "INFO", "WARN", "ERROR", "FATAL":
				e.Level = level
			}
			if e.Level != "UNKNOWN" {
				break
			}
		}
	}
	if e.Level == "UNKNOWN" {
		if level := levelPattern.FindString(first); level != "" {
			e.Level = NormalizeLevel(level)
		}
	}
	// Container identity cannot be spoofed by a JSON field with the same name.
	e.Fields["namespace"] = e.Namespace
	e.Fields["pod"] = e.Pod
	e.Fields["container"] = e.Container
	e.Fields["workload"] = e.Workload
	e.Fields["level"] = e.Level
}
func flatten(out map[string]string, prefix string, value any, depth int) {
	if depth > 6 || len(out) >= 128 {
		return
	}
	if obj, ok := value.(map[string]any); ok {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			flatten(out, path, obj[key], depth+1)
		}
		return
	}
	if prefix == "" {
		return
	}
	switch v := value.(type) {
	case string:
		out[prefix] = v
	case nil:
		out[prefix] = "null"
	default:
		b, _ := json.Marshal(v)
		out[prefix] = string(b)
	}
}
func Match(e Entry, f Filter) bool {
	if f.TraceID != "" && !strings.Contains(e.Raw, f.TraceID) {
		return false
	}
	if f.Level != "" && e.Level != f.Level {
		return false
	}
	if f.Keyword != "" && !strings.Contains(strings.ToLower(e.Raw), strings.ToLower(f.Keyword)) {
		return false
	}
	for _, v := range f.Fields {
		value, ok := e.Fields[v.Key]
		if !ok {
			return false
		}
		switch v.Operator {
		case "equals":
			if value != v.Value {
				return false
			}
		case "notEquals":
			if value == v.Value {
				return false
			}
		case "contains":
			if !strings.Contains(strings.ToLower(value), strings.ToLower(v.Value)) {
				return false
			}
		}
	}
	return true
}

// Compact bounds returned details after matching the complete scanned record.
func Compact(e Entry) Entry {
	clip := func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		e.Truncated = true
		s = s[:n]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		return s + "…"
	}
	e.Raw = clip(e.Raw, 16384)
	e.Message = clip(e.Message, 4096)
	fields := make(map[string]string)
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fieldBytes := 0
	for _, k := range keys {
		v := clip(e.Fields[k], 4096)
		if fieldBytes+len(k)+len(v) > 16384 {
			e.Truncated = true
			continue
		}
		fields[k] = strings.Clone(v)
		fieldBytes += len(k) + len(v)
	}
	e.Fields = fields
	for i, v := range e.Before {
		e.Before[i] = clip(v, 2048)
	}
	for i, v := range e.After {
		e.After[i] = clip(v, 2048)
	}
	return e
}
