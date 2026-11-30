package audit

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

type Filter struct {
	Actor, Action, Target, Query, Category, Result, Namespace, Business, Event string
	Namespaces                                                                 []string
	Start, End                                                                 time.Time
	Page, Size                                                                 int
	Allow                                                                      func(Entry) bool
}
type Page struct {
	Entries []Entry   `json:"entries"`
	Total   int       `json:"total"`
	Page    int       `json:"page"`
	Size    int       `json:"pageSize"`
	AsOf    time.Time `json:"asOf"`
}

func Outcome(e Entry) string {
	switch e.Result {
	case "ok", "saved", "succeeded", "success", "verified=true", "allowed", "cancelled":
		return "success"
	case "submitted", "accepted", "requested", "intent", "pending", "queued":
		return "submitted"
	case "denied", "forbidden":
		return "denied"
	}
	if code, err := strconv.Atoi(e.Result); err == nil {
		if code == 401 || code == 403 {
			return "denied"
		}
		if code >= 200 && code < 300 {
			return "success"
		}
	}
	return "failed"
}
func Category(e Entry) string {
	if e.Category != "" {
		return e.Category
	}
	switch strings.Split(e.Action, ".")[0] {
	case "auth":
		return "auth"
	case "application":
		return "application"
	case "workload", "pod", "scale", "sts":
		return "pod"
	case "jenkins", "release":
		return "publish"
	case "configmap", "nacos", "config":
		return "config"
	case "env", "namespace":
		return "environment"
	case "access":
		return "access"
	case "node":
		return "node"
	case "job":
		return "task"
	case "ingress":
		return "network"
	case "catalog":
		return "catalog"
	case "release-record":
		return "release-record"
	case "mcp":
		return "automation"
	default:
		return "system"
	}
}
func contains(value, part string) bool {
	return strings.Contains(strings.ToLower(value), strings.ToLower(strings.TrimSpace(part)))
}
func matches(e Entry, f Filter) bool {
	if !f.Start.IsZero() && e.At.Before(f.Start) || !f.End.IsZero() && e.At.After(f.End) {
		return false
	}
	if !contains(e.Actor+" "+e.AttemptedActor, f.Actor) || !contains(e.Action, f.Action) || !contains(e.Target, f.Target) {
		return false
	}
	if f.Namespace != "" && e.Namespace != f.Namespace || f.Business != "" && e.Business != f.Business || f.Category != "" && Category(e) != f.Category || f.Result != "" && Outcome(e) != f.Result {
		return false
	}
	if f.Namespaces != nil {
		allowed := false
		for _, ns := range f.Namespaces {
			if e.Namespace == ns {
				allowed = true
			}
		}
		if !allowed {
			return false
		}
	}
	// New handler/executor diagnostics remain available without duplicating every
	// successful web operation in the default list. Older rows have no event type.
	execution := e.Event == "execution" || e.Action == "mcp.request"
	if f.Event == "operation" && execution || f.Event == "execution" && !execution {
		return false
	}
	for _, word := range strings.Fields(f.Query) {
		if !contains(strings.Join([]string{e.Actor, e.AttemptedActor, e.Action, e.Label, e.Target, e.Namespace, e.Business, e.Summary, e.JobID, e.SourceIP, e.RequestID}, " "), word) {
			return false
		}
	}
	return f.Allow == nil || f.Allow(e)
}

// Search reads a bounded snapshot of the append-only file. Access scope and all
// filters apply before pagination, including for deleted historical resources.
func (l *Log) Search(f Filter) (Page, error) {
	if f.Page < 1 || f.Page > 10000 {
		f.Page = 1
	}
	if f.Size < 1 || f.Size > 1000 {
		f.Size = 20
	}
	if f.End.IsZero() {
		f.End = time.Now().UTC()
	}
	out := Page{Entries: []Entry{}, Page: f.Page, Size: f.Size, AsOf: f.End}
	l.mu.Lock()
	path := l.f.Name()
	info, err := l.f.Stat()
	l.mu.Unlock()
	if err != nil {
		return out, err
	}
	file, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer file.Close()
	scan := bufio.NewScanner(io.NewSectionReader(file, 0, info.Size()))
	scan.Buffer(make([]byte, 64*1024), 4*1024*1024)
	// Keep only the newest offset+size matches rather than loading the whole file.
	capacity := f.Page * f.Size
	ring := make([]Entry, 0, min(capacity, 1024))
	for scan.Scan() {
		if len(strings.TrimSpace(scan.Text())) == 0 {
			continue
		}
		var e Entry
		if err = json.Unmarshal(scan.Bytes(), &e); err != nil {
			return out, fmt.Errorf("审计文件包含无法读取的记录，请联系管理员检查")
		}
		if !matches(e, f) {
			continue
		}
		if len(ring) < capacity {
			ring = append(ring, e)
		} else {
			ring[out.Total%capacity] = e
		}
		out.Total++
	}
	if err = scan.Err(); err != nil {
		return out, err
	}
	offset := (f.Page - 1) * f.Size
	for i := offset; i < out.Total && i < offset+f.Size; i++ {
		out.Entries = append(out.Entries, ring[(out.Total-1-i)%capacity])
	}
	return out, nil
}
