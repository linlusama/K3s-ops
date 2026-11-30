package executor

import (
	"bytes"
	"encoding/json"
	"os"
	"sync"
	"time"
)

// NodeAssetEvent 节点资产事件（nodes.jsonl，只追加）：
// 加入/封堵/排水/退役/入群尝试均留痕，供节点页"资产与历史"展示。
type NodeAssetEvent struct {
	At    time.Time `json:"at"`
	Node  string    `json:"node"`
	Event string    `json:"event"` // join-ready / cordon / uncordon / drain / drain-done / retire / join-failed / retire-blocked
	Actor string    `json:"actor,omitempty"`
	JobID string    `json:"jobId,omitempty"`
	Note  string    `json:"note,omitempty"`
}

// AssetLog 资产日志。
type AssetLog struct {
	mu   sync.Mutex
	path string
}

// NewAssetLog 打开（不存在则创建）资产日志。
func NewAssetLog(path string) (*AssetLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &AssetLog{path: path}, f.Close()
}

// Record 追加一条资产事件。
func (a *AssetLog) Record(e NodeAssetEvent) {
	if a == nil {
		return
	}
	e.At = time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	data, _ := json.Marshal(e)
	f.Write(append(data, '\n'))
}

// History 节点资产历史（倒序，limit 默认 200；node 为空查全部）。
func (a *AssetLog) History(node string, limit int) []NodeAssetEvent {
	if a == nil {
		return []NodeAssetEvent{}
	}
	if limit <= 0 {
		limit = 200
	}
	raw, err := os.ReadFile(a.path)
	if err != nil {
		return []NodeAssetEvent{}
	}
	var all []NodeAssetEvent
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var e NodeAssetEvent
		if dec.Decode(&e) != nil {
			break
		}
		all = append(all, e)
	}
	out := make([]NodeAssetEvent, 0)
	for i := len(all) - 1; i >= 0 && len(out) < limit; i-- {
		if node == "" || all[i].Node == node {
			out = append(out, all[i])
		}
	}
	return out
}
