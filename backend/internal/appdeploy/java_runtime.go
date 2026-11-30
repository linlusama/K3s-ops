package appdeploy

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func managedJavaRuntime(s Spec) bool {
	return FromGit(s) && strings.HasPrefix(s.BuildTemplate, "maven")
}

// Spring's runtime identity belongs to the Java application, independently of
// whether it uses Nacos. Explicit project overrides remain intact.
func configureJavaRuntimeEnvironment(c *corev1.Container, s Spec) {
	if !managedJavaRuntime(s) {
		return
	}
	defaults := []corev1.EnvVar{{Name: "SPRING_APPLICATION_NAME", Value: s.Name}, {Name: "SPRING_PROFILES_ACTIVE", Value: s.Namespace}}
	if s.Port > 0 {
		defaults = append(defaults, corev1.EnvVar{Name: "SERVER_PORT", Value: strconv.Itoa(int(s.Port))})
	}
	for _, v := range defaults {
		found := false
		for _, existing := range c.Env {
			found = found || existing.Name == v.Name
		}
		if !found {
			c.Env = append(c.Env, v)
		}
	}
}

// Reconcile missing Java defaults after a build-template change. Do not rewrite
// scheduling, probes, custom environment, storage, image or other Pod fields.
func UpdateJavaRuntimeManifest(raw []byte, s Spec) ([]byte, error) {
	if !managedJavaRuntime(s) {
		return raw, nil
	}
	if err := validateManagedManifest(raw, s); err != nil {
		return nil, err
	}
	doc, pod, err := readRuntimeDoc(raw)
	if err != nil {
		return nil, err
	}
	defaults := corev1.PodSpec{Containers: []corev1.Container{{Name: s.Name}}}
	configureJavaRuntimeEnvironment(&defaults.Containers[0], s)
	configureSkywalkingEnvironment(&defaults, s)
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	c := containers[0].(map[string]any)
	env, _, _ := unstructured.NestedSlice(c, "env")
	present := map[string]bool{}
	for _, v := range pod.Containers[0].Env {
		if present[v.Name] {
			return nil, fmt.Errorf("环境变量 %s 重复，请先核对", v.Name)
		}
		present[v.Name] = true
	}
	changed := false
	for _, v := range defaults.Containers[0].Env {
		if present[v.Name] {
			continue
		}
		b, _ := json.Marshal(v)
		var item map[string]any
		_ = json.Unmarshal(b, &item)
		env = append(env, item)
		changed = true
	}
	if !changed {
		return raw, nil
	}
	c["env"] = env
	if err := unstructured.SetNestedSlice(doc.Object, containers, "spec", "template", "spec", "containers"); err != nil {
		return nil, err
	}
	updated, err := json.Marshal(doc.Object)
	if err != nil {
		return nil, err
	}
	settings, err := ReadRuntimeSettings(updated)
	if err != nil {
		return nil, err
	}
	for _, path := range [][]string{{"metadata", "annotations"}, {"spec", "template", "metadata", "annotations"}} {
		annotations, _, _ := unstructured.NestedStringMap(doc.Object, path...)
		if annotations[RuntimeSettingsAnnotation] != "" {
			annotations[RuntimeSettingsAnnotation] = Hash(settings)
			_ = unstructured.SetNestedStringMap(doc.Object, annotations, path...)
		}
	}
	return json.Marshal(doc.Object)
}
