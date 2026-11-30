// Package jobstore 阶段2写操作的任务状态机与持久化。
// 设计文档 §7.2：已创建 → 预检中 → 待审批(可选) → 待执行 → 执行中 → 验证中 → 成功；
// 失败分为 预检失败/执行失败/验证失败/部分成功/需人工处理。
// 持久化采用追加式 JSONL（jobs.jsonl）：每条状态变更 append 一行，启动时重放重建内存态——
// 单实例阶段够用且天然可审计；阶段4再演进为独立数据库。
package jobstore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// State 任务状态。
type State string

const (
	StateCreated         State = "created"
	StatePreflight       State = "preflight"
	StatePendingApproval State = "pending_approval"
	StateReady           State = "ready" // 待执行
	StateExecuting       State = "executing"
	StateVerifying       State = "verifying"
	StateSucceeded       State = "succeeded"
	StateFailedPreflight State = "failed_preflight"
	StateFailedExecute   State = "failed_execute"
	StateFailedVerify    State = "failed_verify"
	StatePartial         State = "partial" // 部分成功（如扩容失败已回滚）
	StateCancelled       State = "cancelled"
	StateCancelling      State = "cancelling"
)

// Terminal 已终态。
func (s State) Terminal() bool {
	switch s {
	case StateSucceeded, StateFailedPreflight, StateFailedExecute, StateFailedVerify, StatePartial, StateCancelled:
		return true
	}
	return false
}

// Stage 单个执行阶段。
type Stage struct {
	Name      string     `json:"name"`
	State     State      `json:"state"`
	StartedAt *time.Time `json:"startedAt,omitempty"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Detail    string     `json:"detail,omitempty"` // 结果摘要/错误
}

// LogLine 任务日志行（可公开）。
type LogLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// Job 任务实体。PrevSnapshot 保存回滚所需的前置状态。
type Job struct {
	ID              string         `json:"id"`
	Type            string         `json:"type"`  // scale|configmap-change|environment-create
	Actor           string         `json:"actor"` // 发起人
	ClusterID       string         `json:"clusterId"`
	Namespace       string         `json:"namespace,omitempty"`
	Target          string         `json:"target"` // kind/name 或 cm 名称
	Params          map[string]any `json:"params,omitempty"`
	Reason          string         `json:"reason,omitempty"` // 操作原因（审计用）
	State           State          `json:"state"`
	Stages          []Stage        `json:"stages"`
	Logs            []LogLine      `json:"logs"`
	PrevSnapshot    map[string]any `json:"prevSnapshot,omitempty"` // 回滚快照（如旧副本数/旧CM数据）
	Result          string         `json:"result,omitempty"`
	CreatedAt       time.Time      `json:"createdAt"`
	UpdatedAt       time.Time      `json:"updatedAt"`
	ApprovedBy      string         `json:"approvedBy,omitempty"`
	RequireApproval bool           `json:"requireApproval,omitempty"`
}

// Store 内存态 + JSONL 追加持久化。
type Store struct {
	mu    sync.Mutex
	jobs  map[string]*Job
	order []string // 创建顺序
	file  *os.File
	w     *bufio.Writer
}

// Open 打开（或创建）任务存储并重放历史。
func Open(path string) (*Store, error) {
	s := &Store{jobs: map[string]*Job{}}
	// 重放
	if raw, err := os.ReadFile(path); err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		for {
			var j Job
			if err := dec.Decode(&j); err != nil {
				break
			}
			if _, exists := s.jobs[j.ID]; !exists {
				s.order = append(s.order, j.ID)
			}
			// 进程重启时中断的活跃任务标记为需人工处理（不做自动续跑，防半执行）
			if !j.State.Terminal() && j.State != StatePendingApproval && j.Type != "application-create" && j.Type != "application-config" {
				j.State = StatePartial
				j.Result = "平台重启时任务中断，标记为部分成功/需人工处理"
			}
			cp := j
			s.jobs[j.ID] = &cp
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开任务存储 %s: %w", path, err)
	}
	s.file = f
	s.w = bufio.NewWriter(f)
	return s, nil
}

// Close 落盘关闭。
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.w.Flush(); err != nil {
		return err
	}
	return s.file.Close()
}

// Create 新建任务（持久化首条记录）。
func (s *Store) Create(j *Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.ID == "" {
		return fmt.Errorf("job id 不能为空")
	}
	if _, dup := s.jobs[j.ID]; dup {
		return fmt.Errorf("job %s 已存在", j.ID)
	}
	now := time.Now()
	j.CreatedAt, j.UpdatedAt, j.State = now, now, StateCreated
	if j.Logs == nil {
		j.Logs = []LogLine{} // JSON 序列化为 [] 而非 null（前端直接 .length）
	}
	if j.Stages == nil {
		j.Stages = []Stage{}
	}
	s.jobs[j.ID] = j
	s.order = append(s.order, j.ID)
	return s.persist(j)
}

// Mutate 原子修改任务并持久化。
func (s *Store) Mutate(id string, fn func(*Job) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return fmt.Errorf("job %s 不存在", id)
	}
	if err := fn(j); err != nil {
		return err
	}
	j.UpdatedAt = time.Now()
	return s.persist(j)
}

// Get 取任务副本。
func (s *Store) Get(id string) (*Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return nil, false
	}
	return cloneJob(j), true
}

// List 倒序列出（新任务在前），limit<=0 时默认 200。
func (s *Store) List(limit int) []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 200
	}
	out := make([]*Job, 0, limit)
	for i := len(s.order) - 1; i >= 0 && len(out) < limit; i-- {
		if j, ok := s.jobs[s.order[i]]; ok {
			out = append(out, cloneJob(j))
		}
	}
	return out
}

// LatestTargets returns one creation record per resource, including records older
// than the task page's limit. Visibility is applied before returning metadata.
func (s *Store) LatestTargets(typ string, allow func(*Job) bool) []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*Job{}
	seen := map[string]bool{}
	for i := len(s.order) - 1; i >= 0; i-- {
		j := s.jobs[s.order[i]]
		if j == nil || (typ != "" && j.Type != typ) || (allow != nil && !allow(j)) {
			continue
		}
		key := j.Namespace + "/" + j.Target
		if !seen[key] {
			seen[key] = true
			out = append(out, cloneJob(j))
		}
	}
	return out
}

// ActiveCount 非终态任务数（TopBar 任务指示用）。
func (s *Store) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, j := range s.jobs {
		if !j.State.Terminal() {
			n++
		}
	}
	return n
}

// AppendLog 追加公开日志行。
func (s *Store) AppendLog(id, text string) {
	_ = s.Mutate(id, func(j *Job) error {
		j.Logs = append(j.Logs, LogLine{At: time.Now(), Text: text})
		if len(j.Logs) > 500 {
			j.Logs = j.Logs[len(j.Logs)-500:]
		}
		return nil
	})
}

// SetStage 标记阶段开始/结束。
func (s *Store) StartStage(id, name string) {
	_ = s.Mutate(id, func(j *Job) error {
		if j.State == StateCancelled || j.State == StateCancelling {
			return nil
		}
		now := time.Now()
		for i := range j.Stages {
			if j.Stages[i].Name == name {
				j.Stages[i].State = StateExecuting
				j.Stages[i].StartedAt = &now
				return nil
			}
		}
		j.Stages = append(j.Stages, Stage{Name: name, State: StateExecuting, StartedAt: &now})
		return nil
	})
}

// EndStage 标记阶段结束（ok 时 state=succeeded，否则 failedState 并记录 detail）。
func (s *Store) EndStage(id, name string, ok bool, failedState State, detail string) {
	_ = s.Mutate(id, func(j *Job) error {
		if j.State == StateCancelled || j.State == StateCancelling {
			return nil
		}
		now := time.Now()
		for i := range j.Stages {
			if j.Stages[i].Name == name {
				j.Stages[i].EndedAt = &now
				if ok {
					j.Stages[i].State = StateSucceeded
					j.Stages[i].Detail = detail
				} else {
					j.Stages[i].State = failedState
					j.Stages[i].Detail = detail
				}
				return nil
			}
		}
		st := StateSucceeded
		if !ok {
			st = failedState
		}
		j.Stages = append(j.Stages, Stage{Name: name, State: st, EndedAt: &now, Detail: detail})
		return nil
	})
}

// SetState 更新任务状态。
func (s *Store) SetState(id string, st State, result string) {
	_ = s.Mutate(id, func(j *Job) error {
		if j.State == StateCancelled || j.State == StateCancelling && st != StateCancelled && st != StateCancelling {
			return nil
		}
		j.State = st
		j.Result = result
		return nil
	})
}

func (s *Store) persist(j *Job) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if _, err := s.w.Write(append(data, '\n')); err != nil {
		return err
	}
	return s.w.Flush()
}

// ScopedList applies visibility before limit and counts every visible active task.
func (s *Store) ScopedList(limit int, allow func(*Job) bool) ([]*Job, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	out := []*Job{}
	active := 0
	for i := len(s.order) - 1; i >= 0; i-- {
		j, ok := s.jobs[s.order[i]]
		if !ok || !allow(j) {
			continue
		}
		if !j.State.Terminal() {
			active++
		}
		if len(out) < limit {
			out = append(out, cloneJob(j))
		}
	}
	return out, active
}

// API readers receive detached maps/slices while background tasks update tracking fields.
func cloneJob(j *Job) *Job {
	b, _ := json.Marshal(j)
	var out Job
	_ = json.Unmarshal(b, &out)
	return &out
}
