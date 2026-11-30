package releaserecords

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

var ErrConflict = errors.New("记录已变化，请重新加载后再保存")
var idPattern = regexp.MustCompile(`^rec-[a-f0-9]{32}$`)

type BuildSnapshot struct {
	Number    int64     `json:"number"`
	Branch    string    `json:"branch"`
	Actor     string    `json:"actor"`
	Result    string    `json:"result"`
	Building  bool      `json:"building"`
	Timestamp int64     `json:"timestamp"`
	Duration  int64     `json:"duration"`
	URL       string    `json:"url"`
	SyncedAt  time.Time `json:"syncedAt"`
}
type Project struct {
	Name        string         `json:"name"`
	Source      string         `json:"source"`
	Branch      string         `json:"branch"`
	Commit      string         `json:"commit"`
	Image       string         `json:"image"`
	JenkinsJob  string         `json:"jenkinsJob"`
	BuildNumber int64          `json:"buildNumber"`
	ReleaseID   string         `json:"releaseId"`
	Build       *BuildSnapshot `json:"build,omitempty"`
	SyncError   string         `json:"syncError,omitempty"`
}
type ConfigChange struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Summary string `json:"summary"`
	Result  string `json:"result"`
}
type SQLChange struct {
	Database   string   `json:"database"`
	Dialect    string   `json:"dialect"`
	Content    string   `json:"content"`
	Rollback   string   `json:"rollback"`
	Execution  string   `json:"execution"`
	Operator   string   `json:"operator"`
	ExecutedAt string   `json:"executedAt"`
	Result     string   `json:"result"`
	Audit      SQLAudit `json:"audit"`
}
type Content struct {
	Title          string         `json:"title"`
	Business       string         `json:"business"`
	Environment    string         `json:"environment"`
	DeploymentType string         `json:"deploymentType"`
	Namespace      string         `json:"namespace"`
	Server         string         `json:"server"`
	Operator       string         `json:"operator"`
	Summary        string         `json:"summary"`
	RollbackPlan   string         `json:"rollbackPlan"`
	Status         string         `json:"status"`
	Verification   string         `json:"verification"`
	PublishedAt    string         `json:"publishedAt"`
	Projects       []Project      `json:"projects"`
	Configs        []ConfigChange `json:"configs"`
	SQL            []SQLChange    `json:"sql"`
}
type Record struct {
	Content
	ID                string    `json:"id"`
	Version           int       `json:"version"`
	CreatedBy         string    `json:"createdBy"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedBy         string    `json:"updatedBy"`
	UpdatedAt         time.Time `json:"updatedAt"`
	CreateFingerprint string    `json:"createFingerprint,omitempty"`
}
type Summary struct {
	ID             string    `json:"id"`
	Version        int       `json:"version"`
	Title          string    `json:"title"`
	Business       string    `json:"business"`
	Environment    string    `json:"environment"`
	DeploymentType string    `json:"deploymentType"`
	Namespace      string    `json:"namespace"`
	Server         string    `json:"server"`
	Operator       string    `json:"operator"`
	Status         string    `json:"status"`
	Projects       []Project `json:"projects"`
	ConfigCount    int       `json:"configCount"`
	SQLCount       int       `json:"sqlCount"`
	SQLRisk        string    `json:"sqlRisk"`
	CreatedBy      string    `json:"createdBy"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	PublishedAt    string    `json:"publishedAt"`
}

func summarize(r Record) Summary {
	risk := "none"
	rank := map[string]int{"none": 0, "info": 1, "warning": 2, "unknown": 2, "high": 3, "critical": 4}
	for _, sql := range r.SQL {
		if rank[sql.Audit.Risk] > rank[risk] {
			risk = sql.Audit.Risk
		}
	}
	projects := append([]Project(nil), r.Projects...)
	for i := range projects {
		if projects[i].Build != nil {
			copy := *projects[i].Build
			projects[i].Build = &copy
		}
	}
	return Summary{r.ID, r.Version, r.Title, r.Business, r.Environment, r.DeploymentType, r.Namespace, r.Server, r.Operator, r.Status, projects, len(r.Configs), len(r.SQL), risk, r.CreatedBy, r.CreatedAt, r.UpdatedAt, r.PublishedAt}
}

type Store struct {
	mu   sync.Mutex
	dir  string
	rows map[string]Summary
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, rows: map[string]Summary{}}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		id := file.Name()[:len(file.Name())-5]
		if !idPattern.MatchString(id) {
			continue
		}
		row, err := s.read(id, 0)
		if err != nil {
			return nil, fmt.Errorf("发布单 %s 无法读取: %w", id, err)
		}
		s.rows[id] = summarize(row)
	}
	return s, nil
}
func (s *Store) read(id string, version int) (Record, error) {
	var r Record
	if !idPattern.MatchString(id) {
		return r, os.ErrNotExist
	}
	path := filepath.Join(s.dir, id+".json")
	if version > 0 {
		path = filepath.Join(s.dir, "history", fmt.Sprintf("%s-v%d.json", id, version))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if len(raw) > 2<<20 {
		return r, fmt.Errorf("发布单数据超过限制")
	}
	err = json.Unmarshal(raw, &r)
	if err == nil && (r.ID != id || r.Version < 1) {
		err = fmt.Errorf("发布单标识无效")
	}
	return r, err
}
func (s *Store) Get(id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read(id, 0)
}
func (s *Store) Version(id string, version int) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.read(id, 0)
	if err != nil {
		return current, err
	}
	if current.Version == version {
		return current, nil
	}
	return s.read(id, version)
}
func (s *Store) List() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Summary{}
	for _, r := range s.rows {
		b, _ := json.Marshal(r)
		var copy Summary
		json.Unmarshal(b, &copy)
		out = append(out, copy)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}
func atomicJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > 2<<20 {
		return fmt.Errorf("发布单内容超过 2 MiB，请拆分记录")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}
func (s *Store) Create(content Content, actor, requestID string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sha256.Sum256([]byte(actor + "\x00" + requestID))
	id := "rec-" + hex.EncodeToString(key[:16])
	b, _ := json.Marshal(content)
	sum := sha256.Sum256(b)
	fingerprint := hex.EncodeToString(sum[:])
	if _, exists := s.rows[id]; exists {
		old, err := s.read(id, 0)
		if err != nil {
			return old, err
		}
		if old.CreateFingerprint != fingerprint {
			return Record{}, ErrConflict
		}
		return old, nil
	}
	now := time.Now().UTC()
	r := Record{Content: content, ID: id, Version: 1, CreatedBy: actor, CreatedAt: now, UpdatedBy: actor, UpdatedAt: now, CreateFingerprint: fingerprint}
	if err := atomicJSON(filepath.Join(s.dir, id+".json"), r); err != nil {
		return Record{}, err
	}
	s.rows[id] = summarize(r)
	return r, nil
}
func (s *Store) Update(id string, expected int, content Content, actor string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.read(id, 0)
	if err != nil {
		return r, err
	}
	if expected != r.Version {
		return Record{}, ErrConflict
	}
	history := filepath.Join(s.dir, "history")
	if err = os.MkdirAll(history, 0700); err != nil {
		return r, err
	}
	backup := filepath.Join(history, fmt.Sprintf("%s-v%d.json", id, r.Version))
	if _, err = os.Stat(backup); os.IsNotExist(err) {
		if err = atomicJSON(backup, r); err != nil {
			return r, err
		}
	} else if err != nil {
		return r, err
	}
	r.Content = content
	r.Version++
	r.UpdatedBy = actor
	r.UpdatedAt = time.Now().UTC()
	if err = atomicJSON(filepath.Join(s.dir, id+".json"), r); err != nil {
		return Record{}, err
	}
	s.rows[id] = summarize(r)
	return r, nil
}
