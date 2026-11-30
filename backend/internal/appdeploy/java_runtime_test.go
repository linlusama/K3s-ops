package appdeploy

import (
	"bytes"
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestJavaRuntimeWithoutNacosUsesSelectedEnvironment(t *testing.T) {
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "true")
	for _, ns := range []string{"dev", "test-a", "test-b", "custom-namespace"} {
		s := gitSpec()
		s.Namespace, s.Environment, s.BuildTemplate = ns, ns, "maven21"
		s.Nacos = nil
		p, err := Render(s, Target{Kubeconfig: "credential:kube-java", Build: buildTarget()})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := ReadManagedManifest(ConfigXML(p), s)
		if err != nil {
			t.Fatal(err)
		}
		_, pod, err := readRuntimeDoc(raw)
		if err != nil {
			t.Fatal(err)
		}
		env := map[string]corev1.EnvVar{}
		for _, v := range pod.Containers[0].Env {
			env[v.Name] = v
		}
		if env["SPRING_PROFILES_ACTIVE"].Value != ns || env["SPRING_APPLICATION_NAME"].Value != s.Name || env["SERVER_PORT"].Value != "8080" {
			t.Fatal("Java identity or listener missing without Nacos", ns)
		}
		if env["SW_AGENT_NAME"].Value != ns+"-"+s.Name || env["SW_AGENT_AUTHENTICATION"].ValueFrom.SecretKeyRef.Name != "skywalking-agent-auth" {
			t.Fatal("tracing connection missing", ns)
		}
		if _, exists := env["NACOS_SERVER"]; exists {
			t.Fatal("Nacos was enabled implicitly")
		}
		probe := pod.Containers[0].ReadinessProbe
		if probe == nil {
			t.Fatal("listener has no readiness check")
		}
		if s.ReadinessPath != "" {
			if probe.HTTPGet == nil || probe.HTTPGet.Path != s.ReadinessPath || probe.HTTPGet.Port.IntVal != s.Port {
				t.Fatal("configured HTTP readiness check was changed")
			}
		} else if probe.HTTPGet == nil || probe.HTTPGet.Path != "/readyz" || probe.HTTPGet.Port.IntVal != s.Port {
			t.Fatal("Java 21 listener has no application readiness check")
		}
	}
}

func TestJavaTemplateSwitchAddsDefaultsAndPreservesApplication(t *testing.T) {
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "true")
	s, raw := publishFixture(t)
	manifest, _ := ReadManagedManifest(raw, s)
	doc := runtimeDoc(t, manifest)
	_ = unstructured.SetNestedField(doc.Object, int64(47), "spec", "template", "spec", "terminationGracePeriodSeconds")
	_ = unstructured.SetNestedStringMap(doc.Object, map[string]string{"disk": "ssd"}, "spec", "template", "spec", "nodeSelector")
	manifest, _ = json.Marshal(doc.Object)
	raw, _ = ReplaceManagedManifest(raw, s, manifest)
	p, _ := ReadPublishSettings(raw, s)
	p.BuildTemplate = "maven21"
	next, _, err := ReplacePublishSettings(raw, s, p)
	if err != nil {
		t.Fatal(err)
	}
	updated, _ := ReadManagedManifest(next, s)
	after := runtimeDoc(t, updated)
	beforeContainers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	afterContainers, _, _ := unstructured.NestedSlice(after.Object, "spec", "template", "spec", "containers")
	env := afterContainers[0].(map[string]any)["env"].([]any)
	values := map[string]map[string]any{}
	for _, item := range env {
		v := item.(map[string]any)
		name := v["name"].(string)
		if values[name] != nil {
			t.Fatal("duplicated environment", name)
		}
		values[name] = v
	}
	if values["SPRING_PROFILES_ACTIVE"]["value"] != s.Namespace || values["SERVER_PORT"]["value"] != "8080" || values["SW_AGENT_NAME"]["value"] != s.Namespace+"-"+s.Name {
		t.Fatal("template switch omitted Java defaults")
	}
	if values["DB_PASSWORD"]["valueFrom"] == nil || values["SW_AGENT_AUTHENTICATION"]["valueFrom"] == nil {
		t.Fatal("credential references missing")
	}
	afterContainers[0].(map[string]any)["env"] = beforeContainers[0].(map[string]any)["env"]
	_ = unstructured.SetNestedSlice(after.Object, afterContainers, "spec", "template", "spec", "containers")
	want, _ := json.Marshal(doc.Object)
	got, _ := json.Marshal(after.Object)
	if !bytes.Equal(want, got) {
		t.Fatal("template switch rewrote unrelated workload fields")
	}
	effective, _ := ReadPublishSettings(next, s)
	again, _, err := ReplacePublishSettings(next, s, effective)
	if err != nil || again != next {
		t.Fatal("repeated save is not idempotent", err)
	}
}

func TestJavaRuntimeDefaultsPreserveExplicitProfileAndNonJavaManifests(t *testing.T) {
	s := gitSpec()
	s.BuildTemplate = "maven21"
	c := corev1.Container{Env: []corev1.EnvVar{{Name: "SPRING_PROFILES_ACTIVE", Value: "custom-profile"}}}
	configureJavaRuntimeEnvironment(&c, s)
	if c.Env[0].Value != "custom-profile" {
		t.Fatal("explicit project profile was overwritten")
	}
	for _, change := range []func(*Spec){func(s *Spec) { s.Source = "image" }, func(s *Spec) { s.BuildTemplate = "dockerfile" }} {
		other := s
		change(&other)
		raw := []byte("unrelated manifest")
		got, err := UpdateJavaRuntimeManifest(raw, other)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("unrelated application was changed")
		}
	}
}
