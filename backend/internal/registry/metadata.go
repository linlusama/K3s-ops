package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrConflict = errors.New("登记信息已变化，请重新读取")
var ErrPersistence = errors.New("登记信息暂时无法保存")

type Metadata struct {
	DisplayName string `yaml:"displayName,omitempty" json:"displayName"`
	Owner       string `yaml:"owner,omitempty" json:"owner"`
	Description string `yaml:"description,omitempty" json:"description"`
}

func ValidateMetadata(m Metadata, required bool) error {
	for _, v := range []struct {
		value     string
		limit     int
		multiline bool
	}{{m.DisplayName, 80, false}, {m.Owner, 100, false}, {m.Description, 1000, true}} {
		if v.value != strings.TrimSpace(v.value) || utf8.RuneCountInString(v.value) > v.limit || strings.IndexFunc(v.value, func(c rune) bool { return unicode.IsControl(c) && !(v.multiline && (c == '\n' || c == '\t')) }) >= 0 {
			return fmt.Errorf("名称最多 80 字、负责人最多 100 字、说明最多 1000 字，不能包含非法控制字符或首尾空格")
		}
	}
	if required && m.DisplayName == "" {
		return fmt.Errorf("环境名称不能为空")
	}
	return nil
}
func (r *Registry) revisionLocked() string {
	meta := r.metadata
	if len(meta) == 0 {
		meta = nil
	}
	raw, _ := json.Marshal(seedFile{ClusterID: r.ClusterID, Environments: r.Environments, NamespaceMetadata: meta})
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}
func (r *Registry) Revision() string { r.mu.RLock(); defer r.mu.RUnlock(); return r.revisionLocked() }
func (r *Registry) InformationSnapshot() ([]Environment, map[string]Metadata, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	meta := map[string]Metadata{}
	for ns, m := range r.metadata {
		meta[ns] = m
	}
	return cloneEnvironments(r.Environments), meta, r.revisionLocked()
}
func (r *Registry) NamespaceMetadata(ns string) Metadata {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.metadata[ns]
}
func (r *Registry) UpdateEnvironmentInfo(id string, m Metadata, revision string) error {
	if err := ValidateMetadata(m, true); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if revision == "" || revision != r.revisionLocked() {
		return ErrConflict
	}
	next := cloneEnvironments(r.Environments)
	found := false
	for i := range next {
		if next[i].ID == id {
			next[i].Name = m.DisplayName
			next[i].Owner = m.Owner
			next[i].Description = m.Description
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("环境不存在")
	}
	return r.commitLocked(next, r.metadata)
}
func (r *Registry) UpdateNamespaceInfo(ns string, m Metadata, environment, revision string) error {
	if err := ValidateMetadata(m, false); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if revision == "" || revision != r.revisionLocked() {
		return ErrConflict
	}
	source := r.nsToEnv[ns]
	next := cloneEnvironments(r.Environments)
	var sourceEnv, targetEnv *Environment
	for i := range next {
		if next[i].ID == source {
			sourceEnv = &next[i]
		}
		if next[i].ID == environment {
			targetEnv = &next[i]
		}
	}
	if environment != "" && targetEnv == nil {
		return fmt.Errorf("目标环境不存在")
	}
	if source != environment {
		if (sourceEnv != nil && sourceEnv.Kind == KindSystem) || (targetEnv != nil && targetEnv.Kind == KindSystem) || ns == "kube-system" || ns == "kube-public" || ns == "kube-node-lease" {
			return fmt.Errorf("系统命名空间的环境归属不可调整")
		}
		if (sourceEnv != nil && sourceEnv.State == StateFrozen) || (targetEnv != nil && targetEnv.State == StateFrozen) {
			return fmt.Errorf("请先解冻原环境及目标环境，再调整归属")
		}
		if sourceEnv != nil {
			kept := []string{}
			for _, v := range sourceEnv.Namespaces {
				if v != ns {
					kept = append(kept, v)
				}
			}
			sourceEnv.Namespaces = kept
		}
		if targetEnv != nil {
			targetEnv.Namespaces = append(targetEnv.Namespaces, ns)
		}
	}
	meta := map[string]Metadata{}
	for k, v := range r.metadata {
		meta[k] = v
	}
	if m == (Metadata{}) {
		delete(meta, ns)
	} else {
		meta[ns] = m
	}
	return r.commitLocked(next, meta)
}
