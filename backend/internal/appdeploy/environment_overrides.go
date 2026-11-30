package appdeploy

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// EnvironmentOverridesAnnotation belongs to one live workload UID. It is not a
// namespace-wide setting: replicas of another app or namespace never inherit it.
const EnvironmentOverridesAnnotation = "k3s-ops.io/environment-overrides"

type EnvironmentOverride struct {
	Container string        `json:"container"`
	Name      string        `json:"name"`
	Delete    bool          `json:"delete,omitempty"`
	Variable  corev1.EnvVar `json:"variable"`
}
type EnvironmentOverrides struct {
	Version   int                   `json:"version"`
	Namespace string                `json:"namespace"`
	Kind      string                `json:"kind"`
	Name      string                `json:"name"`
	UID       string                `json:"uid"`
	Variables []EnvironmentOverride `json:"variables"`
}

func ReadEnvironmentOverrides(annotations map[string]string, namespace, kind, name, uid string) (*EnvironmentOverrides, error) {
	raw := annotations[EnvironmentOverridesAnnotation]
	if raw == "" {
		return nil, nil
	}
	var policy EnvironmentOverrides
	if len(raw) > 65536 || json.Unmarshal([]byte(raw), &policy) != nil || policy.Version != 1 || policy.Namespace != namespace || policy.Kind != strings.ToLower(kind) || policy.Name != name || policy.UID != uid || uid == "" || len(policy.Variables) > 128 {
		return nil, fmt.Errorf("应用独立环境变量记录无效或资源已重建，请核对当前应用")
	}
	seen := map[string]bool{}
	for _, item := range policy.Variables {
		key := item.Container + "/" + item.Name
		if len(validation.IsDNS1123Label(item.Container)) > 0 || len(validation.IsEnvVarName(item.Name)) > 0 || seen[key] || !item.Delete && item.Variable.Name != item.Name {
			return nil, fmt.Errorf("应用独立环境变量记录包含无效或重复变量")
		}
		seen[key] = true
		if !item.Delete && item.Variable.ValueFrom != nil && item.Variable.Value != "" {
			return nil, fmt.Errorf("应用独立环境变量记录包含无效值来源")
		}
	}
	return &policy, nil
}

func UpdateEnvironmentOverrides(annotations map[string]string, namespace, kind, name, uid string, edits []EnvironmentEdit) (map[string]string, error) {
	policy, err := ReadEnvironmentOverrides(annotations, namespace, kind, name, uid)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		policy = &EnvironmentOverrides{Version: 1, Namespace: namespace, Kind: strings.ToLower(kind), Name: name, UID: uid, Variables: []EnvironmentOverride{}}
	}
	values := map[string]EnvironmentOverride{}
	for _, item := range policy.Variables {
		values[item.Container+"/"+item.Name] = item
	}
	for _, edit := range edits {
		value := EnvironmentOverride{Container: edit.Container, Name: edit.Name, Delete: edit.Delete, Variable: *edit.Variable.DeepCopy()}
		if edit.Delete {
			value.Variable = corev1.EnvVar{Name: edit.Name}
		}
		values[edit.Container+"/"+edit.Name] = value
	}
	policy.Variables = []EnvironmentOverride{}
	for _, value := range values {
		policy.Variables = append(policy.Variables, value)
	}
	sort.Slice(policy.Variables, func(i, j int) bool {
		a, b := policy.Variables[i], policy.Variables[j]
		return a.Container < b.Container || a.Container == b.Container && a.Name < b.Name
	})
	raw, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	if len(raw) > 65536 || len(policy.Variables) > 128 {
		return nil, fmt.Errorf("此应用独立环境变量过多，最多保留 128 项、64 KiB；大段配置请使用 ConfigMap 或 Secret 引用")
	}
	next := map[string]string{}
	for key, value := range annotations {
		next[key] = value
	}
	next[EnvironmentOverridesAnnotation] = string(raw)
	if _, err = ReadEnvironmentOverrides(next, namespace, kind, name, uid); err != nil {
		return nil, err
	}
	return next, nil
}

// ApplyEnvironmentOverrides applies saved values to a freshly rendered workload
// before publishing, while leaving the new image, replicas, ports and volumes intact.
func ApplyEnvironmentOverrides(template *corev1.PodTemplateSpec, policy *EnvironmentOverrides) error {
	if policy == nil {
		return nil
	}
	for _, item := range policy.Variables {
		index := -1
		for i, c := range template.Spec.Containers {
			if c.Name == item.Container {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("独立环境变量的容器 %s 不在本次发布中，请先核对", item.Container)
		}
		c := &template.Spec.Containers[index]
		c.Env = EditEnvironment(c.Env, []EnvironmentEdit{{Container: item.Container, Name: item.Name, Delete: item.Delete, Variable: item.Variable}})
	}
	return MirrorInitializationEnvironment(template.Annotations, &template.Spec)
}
