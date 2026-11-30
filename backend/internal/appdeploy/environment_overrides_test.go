package appdeploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func overrideFixture(t *testing.T) (map[string]string, *EnvironmentOverrides) {
	t.Helper()
	annotations, err := UpdateEnvironmentOverrides(map[string]string{"unrelated": "keep"}, "dev", "deployment", "course-api", "uid-dev", []EnvironmentEdit{{Container: "app", Name: "HOST", Variable: corev1.EnvVar{Name: "HOST", Value: "my-new-host"}}, {Container: "app", Name: "PASSWORD", Variable: corev1.EnvVar{Name: "PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "ops-env-owned"}, Key: "password"}}}}, {Container: "app", Name: "OBSOLETE", Delete: true}})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := ReadEnvironmentOverrides(annotations, "dev", "deployment", "course-api", "uid-dev")
	if err != nil {
		t.Fatal(err)
	}
	return annotations, policy
}
func TestEnvironmentOverridesPreserveUnrelatedFieldsAndIdentity(t *testing.T) {
	annotations, policy := overrideFixture(t)
	if annotations["unrelated"] != "keep" || len(policy.Variables) != 3 || strings.Contains(annotations[EnvironmentOverridesAnnotation], "my-secret-password") {
		t.Fatal("invalid independent environment record")
	}
	for _, target := range [][4]string{{"test-b", "deployment", "course-api", "uid-dev"}, {"dev", "deployment", "another", "uid-dev"}, {"dev", "statefulset", "course-api", "uid-dev"}, {"dev", "deployment", "course-api", "new-uid"}} {
		if _, err := ReadEnvironmentOverrides(annotations, target[0], target[1], target[2], target[3]); err == nil {
			t.Fatal("foreign resource inherited overrides", target)
		}
	}
	pod := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{EnvironmentInitMirrorsAnnotation: `{"config-render":"app"}`}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "repo:next", Env: []corev1.EnvVar{{Name: "HOST", Value: "from-pipeline"}, {Name: "OBSOLETE", Value: "must-not-return"}, {Name: "UNRELATED", Value: "keep"}}}, {Name: "sidecar", Image: "helper:v2", Env: []corev1.EnvVar{{Name: "HOST", Value: "sidecar-host"}}}}, InitContainers: []corev1.Container{{Name: "config-render", Env: []corev1.EnvVar{{Name: "HOST", Value: "old-renderer"}}}, {Name: "unrelated-init", Env: []corev1.EnvVar{{Name: "HOST", Value: "init-host"}}}}}}
	before := pod.DeepCopy()
	if err := ApplyEnvironmentOverrides(&pod, policy); err != nil {
		t.Fatal(err)
	}
	got := map[string]corev1.EnvVar{}
	for _, env := range pod.Spec.Containers[0].Env {
		got[env.Name] = env
	}
	if got["HOST"].Value != "my-new-host" || got["OBSOLETE"].Name != "" || got["UNRELATED"].Value != "keep" || got["PASSWORD"].ValueFrom.SecretKeyRef.Name != "ops-env-owned" {
		t.Fatal("incorrect merge")
	}
	if pod.Spec.Containers[0].Image != "repo:next" || !reflect.DeepEqual(pod.Spec.Containers[1], before.Spec.Containers[1]) || !reflect.DeepEqual(pod.Spec.InitContainers[1], before.Spec.InitContainers[1]) {
		t.Fatal("environment edit changed another container or image")
	}
	if !reflect.DeepEqual(pod.Spec.Containers[0].Env, pod.Spec.InitContainers[0].Env) {
		t.Fatal("renderer did not receive the edited environment")
	}
	again := pod.DeepCopy()
	if err := ApplyEnvironmentOverrides(&pod, policy); err != nil || !reflect.DeepEqual(again, &pod) {
		t.Fatal("overlay is not idempotent", err)
	}
}
func TestEnvironmentOverridesRejectCorruptOversizedAndAmbiguousPolicies(t *testing.T) {
	annotations, _ := overrideFixture(t)
	for _, raw := range []string{"broken", `{"version":1}`, strings.Repeat("x", 65537)} {
		annotations[EnvironmentOverridesAnnotation] = raw
		if _, err := ReadEnvironmentOverrides(annotations, "dev", "deployment", "course-api", "uid-dev"); err == nil {
			t.Fatal("invalid record accepted")
		}
	}
	_, err := UpdateEnvironmentOverrides(nil, "dev", "deployment", "course-api", "uid-dev", []EnvironmentEdit{{Container: "app", Name: "LONG", Variable: corev1.EnvVar{Name: "LONG", Value: strings.Repeat("x", 65537)}}})
	if err == nil {
		t.Fatal("metadata bound was not enforced")
	}
}
func TestRenderedEnvironmentOverlayPreservesReleaseImageAcrossRepeatedPublishes(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	annotations, _ := overrideFixture(t)
	desired := map[string]any{"kind": "Deployment", "metadata": map[string]any{"name": "course-api", "namespace": "dev", "annotations": map[string]string{"other": "keep"}}, "spec": map[string]any{"replicas": 2, "template": map[string]any{"metadata": map[string]any{"annotations": map[string]string{EnvironmentInitMirrorsAnnotation: `{"config-render":"app"}`}}, "spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "registry/app:new", "env": []any{map[string]any{"name": "HOST", "value": "old-pipeline"}, map[string]any{"name": "OBSOLETE", "value": "old"}, map[string]any{"name": "EXTRA", "value": "keep"}}}, map[string]any{"name": "sidecar", "image": "helper:v1"}}, "initContainers": []any{map[string]any{"name": "config-render", "env": []any{}}}}}}}
	current := map[string]any{"kind": "Deployment", "metadata": map[string]any{"name": "course-api", "namespace": "dev", "uid": "uid-dev", "annotations": annotations}}
	dir := t.TempDir()
	script := filepath.Join(dir, "overlay.py")
	os.WriteFile(script, []byte(environmentOverlayScript), 0600)
	run := func(want, live any) ([]byte, error) {
		d, _ := json.Marshal(want)
		l, _ := json.Marshal(live)
		dp, lp := filepath.Join(dir, "desired.json"), filepath.Join(dir, "current.json")
		os.WriteFile(dp, d, 0600)
		os.WriteFile(lp, l, 0600)
		cmd := exec.Command(python, script, dp, lp)
		if output, err := cmd.CombinedOutput(); err != nil {
			return nil, fmtEnvironmentError(output)
		}
		return os.ReadFile(dp)
	}
	for range 2 {
		data, err := run(desired, current)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Spec struct {
				Replicas int
				Template corev1.PodTemplateSpec
			}
		}
		if json.Unmarshal(data, &doc) != nil {
			t.Fatal("invalid result")
		}
		if doc.Spec.Replicas != 2 || doc.Spec.Template.Spec.Containers[0].Image != "registry/app:new" {
			t.Fatal("release parameters were overwritten")
		}
		env := map[string]corev1.EnvVar{}
		for _, v := range doc.Spec.Template.Spec.Containers[0].Env {
			env[v.Name] = v
		}
		if env["HOST"].Value != "my-new-host" || env["OBSOLETE"].Name != "" || env["PASSWORD"].ValueFrom.SecretKeyRef.Name != "ops-env-owned" || env["EXTRA"].Value != "keep" {
			t.Fatal("saved environment was not preserved across a publish")
		}
		if !reflect.DeepEqual(doc.Spec.Template.Spec.Containers[0].Env, doc.Spec.Template.Spec.InitContainers[0].Env) {
			t.Fatal("renderer was not mirrored")
		}
	}
	current["metadata"].(map[string]any)["namespace"] = "test-b"
	if _, err := run(desired, current); err == nil {
		t.Fatal("cross-namespace policy accepted")
	}
}
func fmtEnvironmentError(output []byte) error { return &environmentScriptError{string(output)} }

type environmentScriptError struct{ output string }

func (e *environmentScriptError) Error() string { return e.output }
func TestManagedEnvironmentPipelineUpgradeIsSurgicalAndIdempotent(t *testing.T) {
	s := spec()
	p, err := Render(s, Target{Kubeconfig: "credential:test-b"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(p.Jenkinsfile, environmentOverlayMarker) != 1 {
		t.Fatal("new pipelines do not preserve independent environment values")
	}
	raw := ConfigXML(p)
	first, err := UpgradeManagedEnvironmentPersistence(raw, s)
	if err != nil || first != raw {
		t.Fatal("upgraded pipeline changed again", err)
	}
	preflight := workloadPreflightCommand(s.Namespace)
	deploy := workloadDeployCommand(s.Namespace)
	oldScript := strings.Replace(p.Jenkinsfile, guardedWorkloadCommand(preflight, workloadPreflightLabel), "          "+preflight+"\n", 1)
	oldScript = strings.Replace(oldScript, guardedWorkloadCommand(deploy, workloadDeployLabel), "          "+deploy+"\n", 1)
	start := strings.Index(oldScript, "          "+environmentOverlayMarker)
	end := strings.Index(oldScript[start:], "          "+preflight) + start
	if end <= start {
		t.Fatal("legacy preflight command not found")
	}
	oldScript = oldScript[:start] + oldScript[end:]
	old, err := replacePipelineScript(raw, oldScript)
	if err != nil {
		t.Fatal(err)
	}
	first, err = UpgradeManagedEnvironmentPersistence(old, s)
	if err != nil || first != raw {
		t.Fatal(err)
	}
	second, err := UpgradeManagedEnvironmentPersistence(first, s)
	if err != nil || second != first {
		t.Fatal("upgrade is not idempotent", err)
	}
	before, _ := ReadManagedManifest(old, s)
	after, _ := ReadManagedManifest(first, s)
	if string(before) != string(after) {
		t.Fatal("upgrader altered variable values or release defaults")
	}
	if _, err := UpgradeManagedEnvironmentPersistence(old, Spec{Namespace: "foreign", Name: s.Name, Kind: s.Kind, Business: s.Business}); err == nil {
		t.Fatal("foreign pipeline upgraded")
	}
}
