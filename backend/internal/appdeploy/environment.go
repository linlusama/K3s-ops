package appdeploy

import (
	"encoding/json"
	"fmt"
	corev1 "k8s.io/api/core/v1"
)

// EnvironmentInitMirrorsAnnotation opts configuration renderers into using the
// application container's environment. Other init containers are left alone.
const EnvironmentInitMirrorsAnnotation = "k3s-ops.io/environment-init-mirrors"

func MirrorInitializationEnvironment(annotations map[string]string, pod *corev1.PodSpec) error {
	raw := annotations[EnvironmentInitMirrorsAnnotation]
	if raw == "" {
		return nil
	}
	var mirrors map[string]string
	if len(raw) > 4096 || json.Unmarshal([]byte(raw), &mirrors) != nil || len(mirrors) == 0 || len(mirrors) > 16 {
		return fmt.Errorf("初始化配置的环境变量关联无效")
	}
	for initName, appName := range mirrors {
		var app *corev1.Container
		for i := range pod.Containers {
			if pod.Containers[i].Name == appName {
				app = &pod.Containers[i]
			}
		}
		index := -1
		for i := range pod.InitContainers {
			if pod.InitContainers[i].Name == initName {
				index = i
			}
		}
		if app == nil || index < 0 {
			return fmt.Errorf("初始化配置的关联容器不存在，请核对工作负载")
		}
		copy := app.DeepCopy()
		pod.InitContainers[index].Env = copy.Env
		pod.InitContainers[index].EnvFrom = copy.EnvFrom
	}
	return nil
}

// EnvironmentEdit changes only one variable; unspecified variables and their order survive.
type EnvironmentEdit struct {
	Container string        `json:"container"`
	Name      string        `json:"name"`
	Delete    bool          `json:"delete,omitempty"`
	Variable  corev1.EnvVar `json:"-"`
}

func EditEnvironment(existing []corev1.EnvVar, edits []EnvironmentEdit) []corev1.EnvVar {
	result := append([]corev1.EnvVar{}, existing...)
	for _, edit := range edits {
		found := false
		kept := make([]corev1.EnvVar, 0, len(result)+1)
		for _, variable := range result {
			if variable.Name != edit.Name {
				kept = append(kept, variable)
				continue
			}
			if !edit.Delete && !found {
				kept = append(kept, *edit.Variable.DeepCopy())
			}
			found = true
		}
		if !found && !edit.Delete {
			kept = append(kept, *edit.Variable.DeepCopy())
		}
		result = kept
	}
	return orderEnvironmentDependencies(result)
}

// UpdateManagedEnvironment updates plain runtime settings in the Jenkins base
// manifest. Generated settings keep their defaults there and receive overrides
// from the live workload's UID-bound policy during release.
func UpdateManagedEnvironment(raw []byte, spec Spec, edits []EnvironmentEdit) ([]byte, error) {
	_, pod, err := readRuntimeDoc(raw)
	if err != nil {
		return nil, err
	}
	settings, err := ReadRuntimeSettings(raw)
	if err != nil {
		return nil, err
	}
	m, err := ManifestSettings(raw)
	if err != nil {
		return nil, err
	}
	baseChanged := false
	for _, edit := range edits {
		if edit.Container != pod.Containers[0].Name {
			return nil, fmt.Errorf("发布模板中不存在容器 %s", edit.Container)
		}
		probe := corev1.EnvVar{Name: edit.Name}
		for _, v := range pod.Containers[0].Env {
			if v.Name == edit.Name {
				probe = v
			}
		}
		if protectedRuntimeEnv(probe, m.Nacos != nil) {
			continue
		}
		baseChanged = true
		value := Env{Name: edit.Name, Source: "value", Value: edit.Variable.Value}
		if ref := edit.Variable.ValueFrom; ref != nil {
			if ref.SecretKeyRef != nil {
				value.Source, value.Resource, value.Key = "secret", ref.SecretKeyRef.Name, ref.SecretKeyRef.Key
			} else if ref.ConfigMapKeyRef != nil {
				value.Source, value.Resource, value.Key = "configmap", ref.ConfigMapKeyRef.Name, ref.ConfigMapKeyRef.Key
			} else {
				return nil, fmt.Errorf("不支持新增运行时字段引用")
			}
		}
		found := false
		kept := []Env{}
		for _, env := range settings.Env {
			if env.Name != edit.Name {
				kept = append(kept, env)
			} else if !edit.Delete && !found {
				kept = append(kept, value)
				found = true
			} else {
				found = true
			}
		}
		if !found && !edit.Delete {
			kept = append(kept, value)
		}
		settings.Env = kept
	}
	if !baseChanged {
		return raw, nil
	}
	return UpdateRuntimeManifest(raw, spec, *settings)
}
