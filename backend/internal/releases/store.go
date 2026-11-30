// Package releases persists Jenkins operations before dispatch so browser sessions
// and backend restarts do not lose their identity or permit accidental resubmission.
package releases

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"
)

type Target struct {
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	Container       string `json:"container"`
	UID             string `json:"uid"`
	ResourceVersion string `json:"resourceVersion"`
	Image           string `json:"image"`
	Digest          string `json:"digest"`
	ConfigHash      string `json:"configHash"`
	Replicas        int32  `json:"replicas"`
	Ready           bool   `json:"ready"`
	ImagePullError  string `json:"-"`
}
type Status struct {
	Job    string `json:"job"`
	Phase  string `json:"phase"`
	Detail string `json:"detail"`
	Number int64  `json:"number"`
}
type Record struct {
	JenkinsURL        string            `json:"jenkinsUrl,omitempty"`
	Branch            string            `json:"branch,omitempty"`
	Parameters        map[string]string `json:"parameters,omitempty"`
	ActorUserID       string            `json:"actorUserId,omitempty"`
	TokenID           string            `json:"tokenId,omitempty"`
	Source            string            `json:"source,omitempty"`
	PlanID            string            `json:"planId,omitempty"`
	Commit            string            `json:"commit,omitempty"`
	WorkloadImage     string            `json:"workloadImage,omitempty"`
	ID                string            `json:"id"`
	Fingerprint       string            `json:"-"`
	App               string            `json:"app"`
	Job               string            `json:"job"`
	ExecutionJob      string            `json:"executionJob"`
	Namespace         string            `json:"namespace"`
	Mode              string            `json:"mode"`
	Actor             string            `json:"actor"`
	Reason            string            `json:"reason"`
	CreatedAt         time.Time         `json:"createdAt"`
	FinishedAt        *time.Time        `json:"finishedAt,omitempty"`
	VerifySince       *time.Time        `json:"verifySince,omitempty"`
	QueueURL          string            `json:"queueUrl"`
	Number            int64             `json:"number"`
	Status            Status            `json:"status"`
	Before            []Target          `json:"before"`
	After             []Target          `json:"after"`
	TargetDigest      string            `json:"targetDigest,omitempty"`
	TargetLabel       string            `json:"targetLabel,omitempty"`
	BuildOnly         bool              `json:"buildOnly"`
	CancelRequestedAt *time.Time        `json:"cancelRequestedAt,omitempty"`
	CancelActor       string            `json:"cancelActor,omitempty"`
}

func Active(r Record) bool {
	switch r.Status.Phase {
	case "queued", "building", "verifying", "unknown", "cancelling":
		return true
	}
	return false
}

type diskRecord struct {
	Record
	Fingerprint string `json:"fingerprint"`
}
type Store struct {
	mu      sync.Mutex
	path    string
	records []Record
}

func Open(path string) (*Store, error) {
	s := &Store{path: path, records: []Record{}}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil {
		return nil, e
	}
	var rows []diskRecord
	if e = json.Unmarshal(b, &rows); e != nil {
		return nil, fmt.Errorf("发布历史损坏: %w", e)
	}
	for _, r := range rows {
		r.Record.Fingerprint = r.Fingerprint
		s.records = append(s.records, r.Record)
	}
	return s, nil
}
func clone(r Record) Record {
	if r.Parameters != nil {
		values := map[string]string{}
		for k, v := range r.Parameters {
			values[k] = v
		}
		r.Parameters = values
	}
	r.Before = append([]Target{}, r.Before...)
	r.After = append([]Target{}, r.After...)
	return r
}
func (s *Store) List() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.records))
	for i := len(s.records) - 1; i >= 0; i-- {
		out = append(out, clone(s.records[i]))
	}
	return out
}
func (s *Store) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.ID == id {
			return clone(r), true
		}
	}
	return Record{}, false
}
func overlaps(a, b Record) bool {
	if a.Job == b.Job {
		return true
	}
	for _, x := range a.Before {
		for _, y := range b.Before {
			if x.Namespace == y.Namespace && x.Name == y.Name {
				return true
			}
		}
	}
	return false
}

// Begin atomically deduplicates requests and reserves all affected workloads.
func (s *Store) Begin(r Record) (Record, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, old := range s.records {
		if old.ID == r.ID {
			if old.Actor != r.Actor || old.Fingerprint != r.Fingerprint {
				return Record{}, false, fmt.Errorf("请求编号已用于其他操作")
			}
			return clone(old), false, nil
		}
	}
	for _, old := range s.records {
		if Active(old) && overlaps(old, r) {
			return Record{}, false, fmt.Errorf("目标已有执行中或状态待核对的任务 %s，请先查看变更任务", old.ID)
		}
	}
	next := append(append([]Record{}, s.records...), clone(r))
	if e := s.persist(next); e != nil {
		return Record{}, false, e
	}
	s.records = next
	return clone(r), true, nil
}
func (s *Store) Update(id string, fn func(*Record)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := append([]Record{}, s.records...)
	for i, r := range next {
		if r.ID == id {
			r = clone(r)
			fn(&r)
			if reflect.DeepEqual(r, next[i]) {
				return nil
			}
			next[i] = r
			if e := s.persist(next); e != nil {
				return e
			}
			s.records = next
			return nil
		}
	}
	return fmt.Errorf("发布记录不存在")
}
func (s *Store) persist(rows []Record) error {
	out := make([]diskRecord, 0, len(rows))
	for _, r := range rows {
		out = append(out, diskRecord{r, r.Fingerprint})
	}
	b, e := json.Marshal(out)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(s.path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(s.path), ".releases-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(name, s.path)
}
