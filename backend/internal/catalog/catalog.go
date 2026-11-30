// Package catalog 服务台账（ServiceCatalog，设计文档 §2.4）：扩缩容的操作门禁。
// 每个（命名空间, 工作负载）登记：多实例验收状态、最小/最大副本、负责人、Jenkins Job。
// 未登记的服务按"待验证"处理——只读可见，扩容被阻断并给出改造提示。
package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MultiInstanceState 多实例验收状态。
type MultiInstanceState string

const (
	MITested     MultiInstanceState = "tested"      // 已通过多实例验收，可扩容
	MIPending    MultiInstanceState = "pending"     // 待多实例验证（默认）
	MISingleOnly MultiInstanceState = "single-only" // 有状态/单实例约束（MySQL/ES/Redis/Nacos）
)

// Entry 台账条目。Key = namespace + "/" + kind + "/" + name。
type Entry struct {
	DirectoryCode     string             `yaml:"directoryCode,omitempty" json:"directoryCode,omitempty"`
	DirectoryCategory string             `yaml:"directoryCategory,omitempty" json:"directoryCategory,omitempty"`
	DirectoryPurpose  string             `yaml:"directoryPurpose,omitempty" json:"directoryPurpose,omitempty"`
	ImageRepository   string             `yaml:"imageRepository,omitempty" json:"imageRepository,omitempty"`
	DisplayName       string             `yaml:"displayName,omitempty" json:"displayName,omitempty"`
	Namespace         string             `yaml:"namespace" json:"namespace"`
	Kind              string             `yaml:"kind" json:"kind"` // deployment|statefulset
	Name              string             `yaml:"name" json:"name"`
	Owner             string             `yaml:"owner" json:"owner,omitempty"`
	BusinessGroup     string             `yaml:"businessGroup,omitempty" json:"businessGroup,omitempty"`
	JenkinsJob        string             `yaml:"jenkinsJob" json:"jenkinsJob,omitempty"`
	MultiInstance     MultiInstanceState `yaml:"multiInstance" json:"multiInstance"`
	MinReplicas       int                `yaml:"minReplicas" json:"minReplicas"`
	MaxReplicas       int                `yaml:"maxReplicas" json:"maxReplicas"`
	Notes             string             `yaml:"notes" json:"notes,omitempty"` // 待改造原因（会话/定时任务/幂等…）
}

type file struct {
	Entries []Entry `yaml:"entries"`
}

// Catalog 台账（内存 + 文件回写）。
type Catalog struct {
	mu    sync.RWMutex
	byKey map[string]Entry
	path  string
}

func key(ns, kind, name string) string { return ns + "/" + kind + "/" + name }

// Load 读取台账文件；文件不存在时返回空台账（未登记=待验证）。
func Load(path string) (*Catalog, error) {
	c := &Catalog{byKey: map[string]Entry{}, path: path}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("解析台账 %s: %w", path, err)
	}
	for _, e := range f.Entries {
		c.byKey[key(e.Namespace, e.Kind, e.Name)] = e
	}
	return c, nil
}

// Lookup 查询条目；未登记时返回隐式"待验证"条目（Min=当前值语义由调用方处理）。
func (c *Catalog) Lookup(ns, kind, name string) Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if e, ok := c.byKey[key(ns, kind, name)]; ok {
		return e
	}
	return Entry{Namespace: ns, Kind: kind, Name: name, MultiInstance: MIPending}
}

// Upsert 新增/更新条目并回写文件（admin 操作）。
func (c *Catalog) Upsert(e Entry) error {
	if e.MultiInstance == "" {
		e.MultiInstance = MIPending
	}
	if e.MinReplicas < 0 || e.MaxReplicas < 0 || (e.MaxReplicas > 0 && e.MaxReplicas < e.MinReplicas) {
		return fmt.Errorf("minReplicas/maxReplicas 取值非法")
	}
	if err := ValidateDirectory(e); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changeLocked(key(e.Namespace, e.Kind, e.Name), &e)
}

// Delete 删除条目。
func (c *Catalog) Delete(ns, kind, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changeLocked(key(ns, kind, name), nil)
}

// List 全量（按 ns/name 排序）。
func (c *Catalog) List() []Entry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Entry, 0, len(c.byKey))
	for _, e := range c.byKey {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func ValidateDisplayName(name string) error {
	if name != strings.TrimSpace(name) || utf8.RuneCountInString(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("业务名称最多 80 个字符，不能包含控制字符或首尾空格")
	}
	return nil
}

func ValidateDirectory(e Entry) error {
	if err := ValidateDisplayName(e.DisplayName); err != nil {
		return err
	}
	if e.DirectoryCode != "" {
		if len(e.DirectoryCode) > 80 {
			return fmt.Errorf("业务标识最多 80 个字符")
		}
		for _, r := range e.DirectoryCode {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return fmt.Errorf("业务标识仅支持字母、数字、横线、下划线和点")
			}
		}
	}
	if e.DirectoryPurpose != strings.TrimSpace(e.DirectoryPurpose) || utf8.RuneCountInString(e.DirectoryPurpose) > 240 || strings.IndexFunc(e.DirectoryPurpose, unicode.IsControl) >= 0 {
		return fmt.Errorf("用途说明最多 240 个字符，不能包含控制字符或首尾空格")
	}
	switch e.DirectoryCategory {
	case "", "frontend", "backend", "tools", "connection":
	default:
		return fmt.Errorf("服务类型无效")
	}
	return nil
}

// CompareAndSwap preserves unrelated fields and rejects stale edits.
func (c *Catalog) CompareAndSwap(before Entry, after *Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := key(before.Namespace, before.Kind, before.Name)
	old, ok := c.byKey[k]
	if !ok {
		old = Entry{Namespace: before.Namespace, Kind: before.Kind, Name: before.Name, MultiInstance: MIPending}
	}
	if old != before {
		return fmt.Errorf("应用信息已变化，请刷新后重试")
	}
	if after != nil {
		if key(after.Namespace, after.Kind, after.Name) != k {
			return fmt.Errorf("不能修改资源标识")
		}
		if err := ValidateDirectory(*after); err != nil {
			return err
		}
	}
	return c.changeLocked(k, after)
}

// Commit memory only after an atomic, durable file replacement.
func (c *Catalog) changeLocked(k string, next *Entry) error {
	return c.commitLocked(map[string]*Entry{k: next})
}

// Move atomically changes the resource key after a verified resource migration.
func (c *Catalog) Move(before, after Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	oldKey, newKey := key(before.Namespace, before.Kind, before.Name), key(after.Namespace, after.Kind, after.Name)
	old, exists := c.byKey[oldKey]
	if !exists || old != before || oldKey == newKey || before.Namespace != after.Namespace || before.Kind != after.Kind {
		return fmt.Errorf("原应用登记已变化，请重新核对")
	}
	if _, exists := c.byKey[newKey]; exists {
		return fmt.Errorf("新资源名称已有台账登记")
	}
	if err := ValidateDirectory(after); err != nil {
		return err
	}
	return c.commitLocked(map[string]*Entry{oldKey: nil, newKey: &after})
}
func (c *Catalog) commitLocked(changes map[string]*Entry) error {
	updated := make(map[string]Entry, len(c.byKey)+1)
	for id, e := range c.byKey {
		updated[id] = e
	}
	for id, e := range changes {
		if e == nil {
			delete(updated, id)
		} else {
			updated[id] = *e
		}
	}
	entries := make([]Entry, 0, len(updated))
	for _, e := range updated {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		return key(entries[i].Namespace, entries[i].Kind, entries[i].Name) < key(entries[j].Namespace, entries[j].Kind, entries[j].Name)
	})
	b, err := yaml.Marshal(file{Entries: entries})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(c.path), ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err == nil {
		err = os.Rename(f.Name(), c.path)
	}
	if err != nil {
		return err
	}
	c.byKey = updated
	return nil
}

// Filter returns a read-only request snapshot; never used to persist mutations.
func (c *Catalog) Filter(allow func(Entry) bool) *Catalog {
	out := &Catalog{byKey: map[string]Entry{}}
	for _, e := range c.List() {
		if allow(e) {
			out.byKey[key(e.Namespace, e.Kind, e.Name)] = e
		}
	}
	return out
}

// RegisterNew durably registers a new app and never reclassifies an existing entry.
func (c *Catalog) RegisterNew(e Entry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := key(e.Namespace, e.Kind, e.Name)
	if old, ok := c.byKey[k]; ok {
		if old.BusinessGroup == e.BusinessGroup && old.JenkinsJob == e.JenkinsJob {
			return nil
		}
		return fmt.Errorf("同名台账记录已存在")
	}
	return c.changeLocked(k, &e)
}
