// Package audit 审计日志：只追加 JSONL（audit.jsonl）。
// 设计文档 §8：记录操作者身份、集群/环境/命名空间、资源、动作、参数摘要、结果与关联 jobId；
// 对 Secret 仅记录键名；存储只追加并设保留期（阶段2默认全量保留）。
package audit

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Entry 审计条目。
type Entry struct {
	ID             string    `json:"id,omitempty"`
	Event          string    `json:"event,omitempty"`
	Label          string    `json:"label,omitempty"`
	Category       string    `json:"category,omitempty"`
	Business       string    `json:"business,omitempty"`
	ResourceKind   string    `json:"resourceKind,omitempty"`
	Method         string    `json:"method,omitempty"`
	Route          string    `json:"route,omitempty"`
	StatusCode     int       `json:"statusCode,omitempty"`
	DurationMS     int64     `json:"durationMs,omitempty"`
	AttemptedActor string    `json:"attemptedActor,omitempty"`
	ActorUserID    string    `json:"actorUserId,omitempty"`
	TokenID        string    `json:"tokenId,omitempty"`
	Source         string    `json:"source,omitempty"`
	Client         string    `json:"client,omitempty"`
	PlanID         string    `json:"planId,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	At             time.Time `json:"at"`
	Actor          string    `json:"actor"`
	Action         string    `json:"action"` // scale.execute / configmap.change / env.create ...
	ClusterID      string    `json:"clusterId,omitempty"`
	Namespace      string    `json:"namespace,omitempty"`
	Target         string    `json:"target,omitempty"`
	Summary        string    `json:"summary,omitempty"` // 参数/结果摘要（脱敏）
	JobID          string    `json:"jobId,omitempty"`
	Result         string    `json:"result"` // ok / denied / failed
	SourceIP       string    `json:"sourceIp,omitempty"`
}

// Log 追加式审计器。
type Log struct {
	mu sync.Mutex
	w  *bufio.Writer
	f  *os.File
}

// Open 打开审计文件。
func Open(path string) (*Log, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &Log{f: f, w: bufio.NewWriter(f)}, nil
}

// Close 关闭。
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.w.Flush()
	return l.f.Close()
}

// Record 写一条审计。
func (l *Log) Record(e Entry) {
	_ = l.record(e, false)
}

// RecordRequired persists an operation intent before any external mutation.
func (l *Log) RecordRequired(e Entry) error { return l.record(e, true) }
func (l *Log) record(e Entry, durable bool) error {
	if e.ID == "" {
		var b [12]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		e.ID = "audit-" + hex.EncodeToString(b[:])
	}
	if e.Event == "" {
		e.Event = "execution"
		if e.Source == "mcp" && e.Action != "mcp.request" {
			e.Event = "operation"
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e.At = time.Now().UTC()
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if _, err = l.w.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = l.w.Flush(); err != nil {
		return err
	}
	if durable {
		return l.f.Sync()
	}
	return nil
}

// Query preserves the original API for internal callers and historical entries.
func (l *Log) Query(actor, action, target string, limit int) []Entry {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	page, err := l.Search(Filter{Actor: actor, Action: action, Target: target, Page: 1, Size: limit})
	if err != nil {
		return nil
	}
	return page.Entries
}

// ClientIP 从请求提取来源 IP（脱代理头取第一个）。
func ClientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}
