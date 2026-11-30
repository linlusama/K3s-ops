// Package registry 阶段1的 Environment Registry：从种子 YAML 加载"环境↔命名空间"映射。
// 环境是平台管理对象，不等同于命名空间（设计文档 §2.2）；
// 未映射命名空间归入"未分配"，不自动继承任何环境的语义。
// 阶段2起支持运行期变更：创建环境登记、冻结/解冻（冻结只禁止平台写入，不影响运行中服务）。
package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// Kind 环境类型：business 业务环境 / system 系统域。
type Kind string

const (
	KindBusiness Kind = "business"
	KindSystem   Kind = "system"
)

// State 环境生命周期（阶段2子集：active 使用中 / frozen 冻结）。
type State string

const (
	StateActive State = "active"
	StateFrozen State = "frozen"
)

// Environment 一个环境定义（可含多个命名空间）。
type Environment struct {
	ID          string   `yaml:"id" json:"id"`
	Name        string   `yaml:"name" json:"name"`
	Kind        Kind     `yaml:"kind" json:"kind"`
	State       State    `yaml:"state,omitempty" json:"state"`
	Owner       string   `yaml:"owner,omitempty" json:"owner"`
	Namespaces  []string `yaml:"namespaces" json:"namespaces"`
	Description string   `yaml:"description" json:"description"`
}

type seedFile struct {
	ClusterID         string              `yaml:"clusterId"`
	Environments      []Environment       `yaml:"environments"`
	NamespaceMetadata map[string]Metadata `yaml:"namespaceMetadata,omitempty"`
}

// Registry 环境注册表。
type Registry struct {
	mu           sync.RWMutex
	ClusterID    string
	Environments []Environment
	nsToEnv      map[string]string
	path         string
	metadata     map[string]Metadata
}

// Load 解析种子文件。
func Load(path string) (*Registry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取环境种子: %w", err)
	}
	var sf seedFile
	if err := yaml.Unmarshal(raw, &sf); err != nil {
		return nil, fmt.Errorf("解析环境种子 %s: %w", path, err)
	}
	if len(sf.Environments) == 0 {
		return nil, fmt.Errorf("环境种子 %s 未定义任何环境", path)
	}
	r := &Registry{ClusterID: sf.ClusterID, nsToEnv: map[string]string{}, path: path, metadata: sf.NamespaceMetadata}
	for _, e := range sf.Environments {
		if e.State == "" {
			e.State = StateActive
		}
		r.Environments = append(r.Environments, e)
		for _, ns := range e.Namespaces {
			r.nsToEnv[ns] = e.ID
		}
	}
	return r, nil
}

// UnassignedID 未归属环境的固定标识。
const UnassignedID = "unassigned"

// ResolveNamespace 返回命名空间归属的环境 ID；未映射返回 UnassignedID。
func (r *Registry) ResolveNamespace(ns string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if id, ok := r.nsToEnv[ns]; ok {
		return id
	}
	return UnassignedID
}

// NamespaceFrozen 命名空间所属环境是否冻结（写操作门禁）。
func (r *Registry) NamespaceFrozen(ns string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.nsToEnv[ns]
	if !ok {
		return false
	}
	for _, e := range r.Environments {
		if e.ID == id {
			return e.State == StateFrozen
		}
	}
	return false
}

// EnvironmentByID 按 ID 查找环境（副本）。
func (r *Registry) EnvironmentByID(id string) (Environment, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.Environments {
		if e.ID == id {
			return cloneEnvironment(e), true
		}
	}
	return Environment{}, false
}

// BusinessCount 业务环境数量（首页数字卡用）。
func (r *Registry) BusinessCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, e := range r.Environments {
		if e.Kind == KindBusiness {
			n++
		}
	}
	return n
}

// AddEnvironment 登记新环境并持久化种子文件。
func (r *Registry) AddEnvironment(e Environment) error {
	if e.State == "" {
		e.State = StateActive
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, old := range r.Environments {
		if old.ID == e.ID {
			return fmt.Errorf("环境 ID 已存在")
		}
	}
	for _, ns := range e.Namespaces {
		if _, dup := r.nsToEnv[ns]; dup {
			return fmt.Errorf("命名空间 %s 已映射到其他环境", ns)
		}
	}
	return r.commitLocked(append(cloneEnvironments(r.Environments), cloneEnvironment(e)), r.metadata)
}

// SetState 冻结/解冻环境并持久化。
func (r *Registry) SetState(envID string, st State) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st != StateActive && st != StateFrozen {
		return fmt.Errorf("环境状态无效")
	}
	next := cloneEnvironments(r.Environments)
	found := false
	for i := range next {
		if next[i].ID == envID {
			next[i].State = st
			found = true
		}
	}
	if !found {
		return fmt.Errorf("环境 %s 不存在", envID)
	}
	return r.commitLocked(next, r.metadata)
}

// EnvironmentsSnapshot 并发安全的列表副本。
func (r *Registry) EnvironmentsSnapshot() []Environment {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneEnvironments(r.Environments)
}

func cloneEnvironment(e Environment) Environment {
	e.Namespaces = append([]string{}, e.Namespaces...)
	return e
}
func cloneEnvironments(envs []Environment) []Environment {
	out := make([]Environment, len(envs))
	for i, e := range envs {
		out[i] = cloneEnvironment(e)
	}
	return out
}
func (r *Registry) commitLocked(envs []Environment, metadata map[string]Metadata) error {
	data, err := yaml.Marshal(&seedFile{ClusterID: r.ClusterID, Environments: envs, NamespaceMetadata: metadata})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(r.path), ".environment-*")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), r.path)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPersistence, err)
	}
	r.Environments = cloneEnvironments(envs)
	r.nsToEnv = map[string]string{}
	for _, e := range envs {
		for _, ns := range e.Namespaces {
			r.nsToEnv[ns] = e.ID
		}
	}
	r.metadata = map[string]Metadata{}
	for ns, m := range metadata {
		r.metadata[ns] = m
	}
	return nil
}

// Filter keeps environment navigation and aggregates inside a request's namespace scope.
func (r *Registry) Filter(allow func(string) bool) *Registry {
	out := &Registry{ClusterID: r.ClusterID, nsToEnv: map[string]string{}, metadata: map[string]Metadata{}}
	for _, e := range r.EnvironmentsSnapshot() {
		nss := []string{}
		for _, ns := range e.Namespaces {
			if allow(ns) {
				nss = append(nss, ns)
				out.nsToEnv[ns] = e.ID
			}
		}
		if len(nss) > 0 {
			e.Namespaces = nss
			e.Description = "仅统计当前角色授权的业务资源"
			e.Owner = ""
			out.Environments = append(out.Environments, e)
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ns, m := range r.metadata {
		if allow(ns) {
			out.metadata[ns] = m
		}
	}
	return out
}
