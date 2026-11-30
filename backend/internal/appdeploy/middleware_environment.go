package appdeploy

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

//go:embed middleware_environment.schema.json
var middlewareEnvironmentSchema []byte

// The immutable empty map makes unused fields editable in the platform without
// sending NAME="" to new applications and suppressing their SDK defaults.
const MiddlewareOptionalEnvironmentConfigMap = "middleware-optional-env"

func MiddlewareEnvironmentKey(name string) bool {
	var keys []string
	_ = json.Unmarshal(middlewareEnvironmentSchema, &keys)
	for _, key := range keys {
		if key == name {
			return true
		}
	}
	return false
}

func MiddlewareEnvironmentPreset(v corev1.EnvVar) bool {
	if v.ValueFrom == nil || v.ValueFrom.ConfigMapKeyRef == nil {
		return false
	}
	r := v.ValueFrom.ConfigMapKeyRef
	return r.Name == MiddlewareOptionalEnvironmentConfigMap && r.Key == v.Name && r.Optional != nil && *r.Optional && MiddlewareEnvironmentKey(v.Name)
}

func MiddlewareEnvironmentPresetField(v Env) bool {
	return v.Source == "configmap" && v.Resource == MiddlewareOptionalEnvironmentConfigMap && v.Key == v.Name && MiddlewareEnvironmentKey(v.Name)
}

var environmentDependencyPattern = regexp.MustCompile(`\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)

func configuredEnvironmentCount(env []Env) int {
	var keys []string
	_ = json.Unmarshal(middlewareEnvironmentSchema, &keys)
	optional := make(map[string]bool, len(keys))
	for _, key := range keys {
		optional[key] = true
	}
	count := 0
	for _, field := range env {
		if optional[field.Name] && field.Value == "" && field.Resource == "" && field.Key == "" && (field.Source == "" || field.Source == "value") {
			continue
		}
		if MiddlewareEnvironmentPresetField(field) {
			continue
		}
		count++
	}
	return count
}

// orderEnvironmentDependencies changes order only when an alias requires a
// variable declared later. Kubelet expands $(NAME) from preceding entries.
// References supplied by envFrom are already available and need no reordering.
func orderEnvironmentDependencies(env []corev1.EnvVar) []corev1.EnvVar {
	byName := make(map[string]int, len(env))
	for i, v := range env {
		if _, exists := byName[v.Name]; exists {
			return env // Deduplication belongs to the caller that owns the edits.
		}
		byName[v.Name] = i
	}
	state := make([]uint8, len(env))
	result := make([]corev1.EnvVar, 0, len(env))
	var visit func(int) bool
	visit = func(i int) bool {
		if state[i] == 2 {
			return true
		}
		if state[i] == 1 {
			return false
		}
		state[i] = 1
		text := strings.ReplaceAll(env[i].Value, "$$", "")
		for _, m := range environmentDependencyPattern.FindAllStringSubmatch(text, -1) {
			if dependency, ok := byName[m[1]]; ok && dependency != i {
				if !visit(dependency) {
					return false
				}
			}
		}
		state[i] = 2
		result = append(result, env[i])
		return true
	}
	for i := range env {
		if !visit(i) {
			return env // Preserve existing cyclic/self-referential configurations.
		}
	}
	return result
}

// configureMiddlewareEnvironment keeps the same optional connection fields in
// both development namespaces. Optional missing fields preserve client defaults
// and never grant a shared credential. Selected Nacos/tracing values and explicit user
// settings remain authoritative. Production and frontend templates are excluded.
func configureMiddlewareEnvironment(c *corev1.Container, s Spec) {
	if (s.Namespace != "dev" && s.Namespace != "test-b") || ApplicationType(s) != "backend" {
		return
	}
	var keys []string
	if err := json.Unmarshal(middlewareEnvironmentSchema, &keys); err != nil {
		panic("invalid embedded middleware environment schema")
	}
	existing := make(map[string]corev1.EnvVar, len(c.Env))
	for _, v := range c.Env {
		existing[v.Name] = v
	}
	for _, name := range keys {
		if _, found := existing[name]; found {
			continue
		}
		optional := true
		row := corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: MiddlewareOptionalEnvironmentConfigMap}, Key: name, Optional: &optional,
		}}}
		for _, channel := range []string{"CONFIG", "DISCOVERY"} {
			for _, field := range []string{"SERVER_ADDR", "USERNAME", "PASSWORD"} {
				if name == "NACOS_"+channel+"_"+field {
					if primary, found := existing["NACOS_"+field]; found {
						if primary.ValueFrom != nil {
							row.ValueFrom = primary.ValueFrom.DeepCopy()
						} else {
							row.ValueFrom = nil
							row.Value = "$(NACOS_" + field + ")"
						}
					}
				}
			}
		}
		c.Env = append(c.Env, row)
	}
	c.Env = orderEnvironmentDependencies(c.Env)
}

// UpgradeManagedMiddlewareEnvironment adds optional fields to an existing job
// without treating blank presets as user overrides. Future Nacos binding changes
// therefore remain authoritative instead of being overwritten by old empty values.
func UpgradeManagedMiddlewareEnvironment(raw string, s Spec) (string, error) {
	manifest, err := ReadManagedManifest(raw, s)
	if err != nil {
		return "", err
	}
	doc, pod, err := readRuntimeDoc(manifest)
	if err != nil {
		return "", err
	}
	before, _ := json.Marshal(pod.Containers[0].Env)
	configureMiddlewareEnvironment(&pod.Containers[0], s)
	after, _ := json.Marshal(pod.Containers[0].Env)
	if string(before) == string(after) {
		return raw, nil
	}
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	var env []any
	_ = json.Unmarshal(after, &env)
	containers[0].(map[string]any)["env"] = env
	_ = unstructured.SetNestedSlice(doc.Object, containers, "spec", "template", "spec", "containers")
	updated, _ := json.Marshal(doc.Object)
	settings, err := ReadRuntimeSettings(updated)
	if err != nil {
		return "", err
	}
	updated, err = UpdateRuntimeManifest(updated, s, *settings)
	if err != nil {
		return "", err
	}
	return ReplaceManagedManifest(raw, s, updated)
}
