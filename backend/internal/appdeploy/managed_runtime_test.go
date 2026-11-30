package appdeploy

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "k8s.io/apimachinery/pkg/util/json"
)

func runtimeDoc(t *testing.T, b []byte) *unstructured.Unstructured {
	t.Helper()
	v := &unstructured.Unstructured{}
	if err := kubejson.Unmarshal(b, &v.Object); err != nil {
		t.Fatal(err)
	}
	return v
}
func TestPublishRuntimeUpdatesWorkloadNetworkAndKeepsCustomFields(t *testing.T) {
	s, raw := publishFixture(t)
	manifest, _ := ReadManagedManifest(raw, s)
	doc := runtimeDoc(t, manifest)
	_ = unstructured.SetNestedField(doc.Object, int64(47), "spec", "template", "spec", "terminationGracePeriodSeconds")
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	c := containers[0].(map[string]any)
	_ = unstructured.SetNestedField(c, "1", "resources", "limits", "example.com/accelerator")
	env, _, _ := unstructured.NestedSlice(c, "env")
	env = append(env, map[string]any{"name": "SW_AGENT_NAME", "value": "managed-agent"}, map[string]any{"name": "POD_NAME", "valueFrom": map[string]any{"fieldRef": map[string]any{"fieldPath": "metadata.name"}}})
	c["env"] = env
	_ = unstructured.SetNestedSlice(doc.Object, containers, "spec", "template", "spec", "containers")
	manifest, _ = json.Marshal(doc.Object)
	raw, _ = ReplaceManagedManifest(raw, s, manifest)
	p, err := ReadPublishSettings(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range p.Runtime.Env {
		if e.Name == "SW_AGENT_NAME" || e.Name == "POD_NAME" {
			t.Fatal("protected environment was editable")
		}
	}
	p.Runtime.Replicas = 3
	p.Runtime.Port = 9090
	p.Runtime.CPURequest = "250m"
	p.Runtime.CPULimit = "1"
	p.Runtime.MemoryLimit = "1Gi"
	p.Runtime.ReadinessMode = "http"
	p.Runtime.ReadinessPath = "/ready"
	p.Runtime.ImagePullSecrets = []string{"new-registry"}
	injected := "''' ${danger()} \n $(touch /tmp/no)"
	p.Runtime.Env[0].Value = injected
	p.Runtime.Env = append(p.Runtime.Env, Env{Name: "NEW_CONFIG", Source: "configmap", Resource: "new-config", Key: "value"})
	next, resources, err := ReplacePublishSettings(raw, s, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPublishSettings(next, s)
	if err != nil {
		t.Fatal(err)
	}
	if Hash(got.Runtime) != Hash(p.Runtime) || got.Runtime.Port != 9090 {
		t.Fatalf("runtime values did not roundtrip: %+v", got.Runtime)
	}
	script, _ := PipelineScript(next)
	if !PublishParametersMatch(next, p) || !strings.Contains(script, `string(name:'REPLICAS', defaultValue:"3"`) {
		t.Fatal("next execution would override saved replicas with the previous Jenkins parameter default")
	}
	withoutReplicas := strings.Replace(next, `<name>REPLICAS</name>`, `<name>OLD_REPLICAS</name>`, 1)
	if withoutReplicas == next || PublishParametersMatch(withoutReplicas, p) {
		t.Fatal("missing replicas parameter was accepted during Jenkins readback")
	}
	if strings.Contains(next, injected) {
		t.Fatal("environment value was interpolated into Groovy")
	}
	changed, _ := ReadManagedManifest(next, s)
	actual := runtimeDoc(t, changed)
	grace, _, _ := unstructured.NestedInt64(actual.Object, "spec", "template", "spec", "terminationGracePeriodSeconds")
	if grace != 47 || !strings.Contains(string(changed), "managed-agent") || !strings.Contains(string(changed), "example.com/accelerator") {
		t.Fatal("custom or protected fields were lost")
	}
	for _, r := range resources {
		if r.Kind == "service" && !strings.Contains(string(r.JSON), `"targetPort":9090`) {
			t.Fatal("service port was not synchronized")
		}
	}
}
func TestPendingRuntimeMergePreservesExternalChangesAndMultipleSavedDrafts(t *testing.T) {
	s, raw := publishFixture(t)
	original, _ := ReadManagedManifest(raw, s)
	r, _ := ReadRuntimeSettings(original)
	r.MemoryLimit = "2Gi"
	first, err := UpdateRuntimeManifest(original, s, *r)
	if err != nil {
		t.Fatal(err)
	}
	secondSettings, _ := ReadRuntimeSettings(first)
	secondSettings.Env = secondSettings.Env[1:]
	secondSettings.Env = append(secondSettings.Env, Env{Name: "NEW_FLAG", Source: "value", Value: "yes"})
	second, err := UpdateRuntimeManifest(first, s, *secondSettings)
	if err != nil {
		t.Fatal(err)
	}
	live := runtimeDoc(t, original)
	containers, _, _ := unstructured.NestedSlice(live.Object, "spec", "template", "spec", "containers")
	c := containers[0].(map[string]any)
	_ = unstructured.SetNestedField(c, "300m", "resources", "requests", "cpu")
	env, _, _ := unstructured.NestedSlice(c, "env")
	c["env"] = append(env, map[string]any{"name": "EXTERNAL_FLAG", "value": "preserve-me"})
	_ = unstructured.SetNestedSlice(live.Object, containers, "spec", "template", "spec", "containers")
	liveBytes, _ := json.Marshal(live.Object)
	merged, err := PreservePendingRuntime(second, liveBytes, s)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ReadRuntimeSettings(merged)
	if got.MemoryLimit != "2Gi" || got.CPURequest != "300m" {
		t.Fatalf("pending and external resource changes not merged: %+v", got)
	}
	seen := map[string]string{}
	for _, e := range got.Env {
		seen[e.Name] = e.Value
	}
	if seen["NEW_FLAG"] != "yes" || seen["EXTERNAL_FLAG"] != "preserve-me" {
		t.Fatal("pending or external env lost", seen)
	}
	if _, found := seen["APP_ENV"]; found {
		t.Fatal("explicitly deleted variable returned")
	}
}
func TestRuntimeValidationRejectsUnsafeOrInvalidInputs(t *testing.T) {
	s, raw := publishFixture(t)
	m, _ := ReadManagedManifest(raw, s)
	r, _ := ReadRuntimeSettings(m)
	for _, mutate := range []func(*RuntimeSettings){func(v *RuntimeSettings) { v.Replicas = 21 }, func(v *RuntimeSettings) { v.Port = 65536 }, func(v *RuntimeSettings) { v.CPURequest = "2"; v.CPULimit = "1" }, func(v *RuntimeSettings) { v.Env = append(v.Env, v.Env[0]) }, func(v *RuntimeSettings) {
		v.Env = append(v.Env, Env{Name: "SW_AGENT_AUTHENTICATION", Source: "value", Value: "override"})
	}, func(v *RuntimeSettings) { v.ReadinessMode = "http"; v.ReadinessPath = "bad-path" }, func(v *RuntimeSettings) { v.StorageSize = "10Gi" }} {
		b, _ := json.Marshal(r)
		var value RuntimeSettings
		_ = json.Unmarshal(b, &value)
		mutate(&value)
		if err := ValidateRuntimeSettings(value, "deployment"); err == nil {
			t.Fatal("invalid runtime configuration accepted", value)
		}
	}
}
