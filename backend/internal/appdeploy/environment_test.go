package appdeploy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestEnvironmentEditsPreserveOrderReferencesAndUnknownVariables(t *testing.T) {
	field := corev1.EnvVar{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}}
	existing := []corev1.EnvVar{{Name: "HOST", Value: "old"}, field, {Name: "REMOVE", Value: "yes"}, {Name: "KEEP", Value: "untouched"}}
	before, _ := json.Marshal(existing)
	edits := []EnvironmentEdit{{Name: "HOST", Variable: corev1.EnvVar{Name: "HOST", Value: "192.0.2.15"}}, {Name: "REMOVE", Delete: true}, {Name: "NEW", Variable: corev1.EnvVar{Name: "NEW", Value: "'''\n$(literal)"}}}
	got := EditEnvironment(existing, edits)
	if len(got) != 4 || got[0].Name != "HOST" || got[1].Name != "POD_NAME" || got[2].Name != "KEEP" || got[3].Name != "NEW" || !reflect.DeepEqual(got[1], field) {
		t.Fatal("unexpected environment rewrite", got)
	}
	after, _ := json.Marshal(existing)
	if string(before) != string(after) {
		t.Fatal("mutated source environment")
	}
	duplicate := EditEnvironment([]corev1.EnvVar{{Name: "X", Value: "a"}, {Name: "X", Value: "b"}}, []EnvironmentEdit{{Name: "X", Variable: corev1.EnvVar{Name: "X", Value: "new"}}})
	if len(duplicate) != 1 || duplicate[0].Value != "new" {
		t.Fatal("duplicate override survived")
	}
}

func TestManagedEnvironmentPersistsWithoutApplyingUnrelatedPendingResources(t *testing.T) {
	spec, pipeline := publishFixture(t)
	manifest, err := ReadManagedManifest(pipeline, spec)
	if err != nil {
		t.Fatal(err)
	}
	podDoc := runtimeDoc(t, manifest)
	containers, _, _ := unstructured.NestedSlice(podDoc.Object, "spec", "template", "spec", "containers")
	name := containers[0].(map[string]any)["name"].(string)
	settings, err := ReadRuntimeSettings(manifest)
	if err != nil {
		t.Fatal(err)
	}
	settings.MemoryLimit = "3Gi"
	pending, err := UpdateRuntimeManifest(manifest, spec, *settings)
	if err != nil {
		t.Fatal(err)
	}
	edits := []EnvironmentEdit{{Container: name, Name: "DATABASE_HOST", Variable: corev1.EnvVar{Name: "DATABASE_HOST", Value: "192.0.2.15"}}}
	changed, err := UpdateManagedEnvironment(pending, spec, edits)
	if err != nil {
		t.Fatal(err)
	}
	result, err := ReadRuntimeSettings(changed)
	if err != nil {
		t.Fatal(err)
	}
	if result.MemoryLimit != "3Gi" {
		t.Fatal("saved resource draft was lost")
	}
	found := false
	for _, v := range result.Env {
		if v.Name == "DATABASE_HOST" && v.Value == "192.0.2.15" {
			found = true
		}
	}
	if !found {
		t.Fatal("environment edit was lost")
	}
	next, err := ReplaceManagedManifest(pipeline, spec, changed)
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := ReadManagedManifest(next, spec)
	if err != nil || Hash(roundtrip) != Hash(changed) {
		t.Fatal("next release would lose environment change", err)
	}
	for _, variable := range []string{"SW_AGENT_NAME", "SW_AGENT_AUTHENTICATION"} {
		changed, err := UpdateManagedEnvironment(manifest, spec, []EnvironmentEdit{{Container: name, Name: variable, Variable: corev1.EnvVar{Name: variable, Value: "override"}}})
		if err != nil || string(changed) != string(manifest) {
			t.Fatal("tracing override changed its pipeline default", err)
		}
	}
	if _, err := UpdateManagedEnvironment(manifest, spec, []EnvironmentEdit{{Container: "foreign", Name: "X", Variable: corev1.EnvVar{Name: "X", Value: "x"}}}); err == nil {
		t.Fatal("foreign container was accepted")
	}
	if strings.Contains(next, "192.0.2.15") {
		t.Fatal("environment value was interpolated into Groovy source")
	}
}

func TestManagedNacosOverrideSurvivesRegeneration(t *testing.T) {
	s := nacosSpec()
	p, err := Render(s, Target{Kubeconfig: "credential:test-b-deploy", Nacos: nacosTarget()})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadManagedManifest(ConfigXML(p), s)
	if err != nil {
		t.Fatal(err)
	}
	edits := []EnvironmentEdit{
		{Container: s.Name, Name: "NACOS_USERNAME", Variable: corev1.EnvVar{Name: "NACOS_USERNAME", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "app-nacos"}, Key: "username"}}}},
		{Container: s.Name, Name: "DB_JDBC_URL", Variable: corev1.EnvVar{Name: "DB_JDBC_URL", Value: "jdbc:mysql://mysql.test-b.svc:3306/example"}},
	}
	updated, err := UpdateManagedEnvironment(manifest, s, edits)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ReadRuntimeSettings(updated)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range settings.Env {
		if ManagedNacosVariable(e.Name) {
			t.Fatalf("generated alias was offered as an independent runtime setting: %s", e.Name)
		}
		found = found || e.Name == "DB_JDBC_URL"
	}
	if !found {
		t.Fatal("database connection edit was lost")
	}
	metadata, err := ManifestSettings(updated)
	if err != nil || metadata.Nacos == nil || metadata.Nacos.Target.ServerAddr != nacosTarget().ServerAddr {
		t.Fatal("unrelated Nacos connection changed", err)
	}
	refreshed, err := UpdateNacosManifest(updated, s, nacosTarget())
	if err != nil {
		t.Fatal(err)
	}
	_, pod, err := readRuntimeDoc(refreshed)
	if err != nil {
		t.Fatal(err)
	}
	template := &corev1.PodTemplateSpec{Spec: pod}
	for _, v := range pod.Containers[0].Env {
		if v.Name == "NACOS_USERNAME" && v.ValueFrom.SecretKeyRef.Name != nacosTarget().Secret {
			t.Fatal("generated pipeline default was replaced")
		}
	}
	annotations, err := UpdateEnvironmentOverrides(nil, s.Namespace, s.Kind, s.Name, "live-uid", edits)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := ReadEnvironmentOverrides(annotations, s.Namespace, s.Kind, s.Name, "live-uid")
	if err != nil {
		t.Fatal(err)
	}
	if err = ApplyEnvironmentOverrides(template, policy); err != nil {
		t.Fatal(err)
	}
	for _, v := range template.Spec.Containers[0].Env {
		if v.Name == "NACOS_USERNAME" {
			if reflect.DeepEqual(v, edits[0].Variable) {
				return
			}
			break
		}
	}
	t.Fatal("generated Nacos variable override was lost during refresh")
}

func TestConfigurationRendererUsesEditedApplicationEnvironment(t *testing.T) {
	pod := corev1.PodSpec{
		Containers:     []corev1.Container{{Name: "app", Env: []corev1.EnvVar{{Name: "DB_NAME", Value: "new_schema"}, {Name: "DB_PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "private"}, Key: "password"}}}}, EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "endpoints"}}}}}},
		InitContainers: []corev1.Container{{Name: "render", Image: "renderer:unchanged", Command: []string{"render-config"}, Env: []corev1.EnvVar{{Name: "DB_NAME", Value: "stale_schema"}}}, {Name: "agent", Env: []corev1.EnvVar{{Name: "KEEP", Value: "unchanged"}}}},
	}
	annotations := map[string]string{EnvironmentInitMirrorsAnnotation: `{"render":"app"}`}
	if err := MirrorInitializationEnvironment(annotations, &pod); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pod.InitContainers[0].Env, pod.Containers[0].Env) || !reflect.DeepEqual(pod.InitContainers[0].EnvFrom, pod.Containers[0].EnvFrom) {
		t.Fatal("renderer would create configuration with stale connection settings")
	}
	if pod.InitContainers[0].Image != "renderer:unchanged" || pod.InitContainers[0].Command[0] != "render-config" || pod.InitContainers[1].Env[0].Value != "unchanged" {
		t.Fatal("unrelated initialization changed")
	}
	pod.InitContainers[0].Env[1].ValueFrom.SecretKeyRef.Key = "independent-copy"
	if pod.Containers[0].Env[1].ValueFrom.SecretKeyRef.Key != "password" {
		t.Fatal("environment references share mutable state")
	}
	if err := MirrorInitializationEnvironment(map[string]string{EnvironmentInitMirrorsAnnotation: `{"missing":"app"}`}, &pod); err == nil {
		t.Fatal("invalid renderer binding was accepted")
	}
}

func TestManagedManifestKeepsRendererEnvironmentInStep(t *testing.T) {
	spec, pipeline := publishFixture(t)
	raw, err := ReadManagedManifest(pipeline, spec)
	if err != nil {
		t.Fatal(err)
	}
	doc := runtimeDoc(t, raw)
	_, pod, err := readRuntimeDoc(raw)
	if err != nil {
		t.Fatal(err)
	}
	name := pod.Containers[0].Name
	_ = unstructured.SetNestedStringMap(doc.Object, map[string]string{EnvironmentInitMirrorsAnnotation: `{"render":"` + name + `"}`}, "spec", "template", "metadata", "annotations")
	_ = unstructured.SetNestedSlice(doc.Object, []any{map[string]any{"name": "render", "image": "renderer:unchanged", "env": []any{map[string]any{"name": "DB_NAME", "value": "old"}}}}, "spec", "template", "spec", "initContainers")
	raw, _ = json.Marshal(doc.Object)
	updated, err := UpdateManagedEnvironment(raw, spec, []EnvironmentEdit{{Container: name, Name: "DB_NAME", Variable: corev1.EnvVar{Name: "DB_NAME", Value: "new"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, pod, err = readRuntimeDoc(updated)
	if err != nil || !reflect.DeepEqual(pod.InitContainers[0].Env, pod.Containers[0].Env) {
		t.Fatal("next release would render stale configuration", err)
	}
}
