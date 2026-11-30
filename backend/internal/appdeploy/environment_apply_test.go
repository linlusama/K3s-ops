package appdeploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
)

func TestEnvironmentApplyReplacesTheReferenceKindWithoutLastApplied(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	refs := []corev1.EnvVarSource{
		{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "settings"}, Key: "value"}},
		{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "credentials"}, Key: "value"}},
		{FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.name"}},
		{ResourceFieldRef: &corev1.ResourceFieldSelector{Resource: "limits.cpu"}},
	}
	for beforeIndex, beforeRef := range refs {
		for nextIndex, nextRef := range refs {
			if beforeIndex == nextIndex {
				continue
			}
			live := appsv1.Deployment{}
			live.APIVersion, live.Kind = "apps/v1", "Deployment"
			live.Name, live.Namespace = "app", "dev"
			live.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app", Image: "registry/app:next", Env: []corev1.EnvVar{{Name: "BINDING", ValueFrom: beforeRef.DeepCopy()}, {Name: "KEEP", Value: "unchanged"}}}}
			desired := live.DeepCopy()
			desired.Spec.Template.Spec.Containers[0].Env[0].ValueFrom = nextRef.DeepCopy()
			dir := t.TempDir()
			script, desiredPath, livePath := filepath.Join(dir, "overlay.py"), filepath.Join(dir, "desired.json"), filepath.Join(dir, "live.json")
			liveRaw, _ := json.Marshal(live)
			desiredRaw, _ := json.Marshal(desired)
			os.WriteFile(script, []byte(environmentOverlayScript), 0600)
			os.WriteFile(livePath, liveRaw, 0600)
			os.WriteFile(desiredPath, desiredRaw, 0600)
			for range 2 {
				if output, err := exec.Command(python, script, desiredPath, livePath).CombinedOutput(); err != nil {
					t.Fatalf("reference %d -> %d: %v %s", beforeIndex, nextIndex, err, output)
				}
			}
			modified, _ := os.ReadFile(desiredPath)
			schema, _ := strategicpatch.NewPatchMetaFromStruct(appsv1.Deployment{})
			patch, err := strategicpatch.CreateThreeWayMergePatch([]byte(`{}`), modified, liveRaw, schema, true)
			if err != nil {
				t.Fatal(err)
			}
			merged, err := strategicpatch.StrategicMergePatchUsingLookupPatchMeta(liveRaw, patch, schema)
			if err != nil {
				t.Fatal(err)
			}
			var got appsv1.Deployment
			if err := json.Unmarshal(merged, &got); err != nil {
				t.Fatal(err)
			}
			gotJSON, _ := json.Marshal(got.Spec.Template.Spec.Containers)
			wantJSON, _ := json.Marshal(desired.Spec.Template.Spec.Containers)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("reference %d -> %d kept an old binding or changed unrelated fields", beforeIndex, nextIndex)
			}
		}
	}
}

// Reproduce kubectl apply's three-way merge against fields introduced outside
// last-applied. Merely replacing EnvVar in the desired JSON leaves both sources.
func TestEnvironmentApplyClearsOppositeSourcesWithoutLastApplied(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	makeWorkload := func(vars []any) map[string]any {
		return map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "app", "namespace": "dev", "uid": "existing-uid"}, "spec": map[string]any{"replicas": 1, "template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "image": "registry/app:next", "env": vars}}}}}}
	}
	ref := func(name, secret string) map[string]any {
		return map[string]any{"name": name, "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": secret, "key": "password"}}}
	}
	live := makeWorkload([]any{map[string]any{"name": "TO_REF", "value": "old-literal"}, ref("TO_VALUE", "old-secret"), map[string]any{"name": "KEEP", "value": "unchanged"}})
	wanted := makeWorkload([]any{ref("TO_REF", "new-secret"), map[string]any{"name": "TO_VALUE", "value": "new-literal"}, map[string]any{"name": "KEEP", "value": "unchanged"}})
	dir := t.TempDir()
	script, desiredPath, livePath := filepath.Join(dir, "overlay.py"), filepath.Join(dir, "desired.json"), filepath.Join(dir, "live.json")
	os.WriteFile(script, []byte(environmentOverlayScript), 0600)
	liveRaw, _ := json.Marshal(live)
	wantedRaw, _ := json.Marshal(wanted)
	os.WriteFile(desiredPath, wantedRaw, 0600)
	os.WriteFile(livePath, liveRaw, 0600)
	for range 2 { // Also accepts the explicit nulls from a previous render.
		if out, err := exec.Command(python, script, desiredPath, livePath).CombinedOutput(); err != nil {
			t.Fatalf("overlay: %v %s", err, out)
		}
	}
	modified, err := os.ReadFile(desiredPath)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := strategicpatch.NewPatchMetaFromStruct(appsv1.Deployment{})
	if err != nil {
		t.Fatal(err)
	}
	patch, err := strategicpatch.CreateThreeWayMergePatch([]byte(`{}`), modified, liveRaw, schema, true)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := strategicpatch.StrategicMergePatchUsingLookupPatchMeta(liveRaw, patch, schema)
	if err != nil {
		t.Fatal(err)
	}
	var deployment appsv1.Deployment
	if err := json.Unmarshal(merged, &deployment); err != nil {
		t.Fatal(err)
	}
	got := deployment.Spec.Template.Spec.Containers[0].Env
	if len(got) != 3 || got[0].Value != "" || got[0].ValueFrom == nil || got[0].ValueFrom.SecretKeyRef.Name != "new-secret" || got[1].Value != "new-literal" || got[1].ValueFrom != nil || got[2].Value != "unchanged" {
		t.Fatal("apply kept the previous source or changed unrelated values")
	}
	if deployment.Spec.Template.Spec.Containers[0].Image != "registry/app:next" || *deployment.Spec.Replicas != 1 {
		t.Fatal("environment fix changed release image or replicas")
	}
}

func TestEnvironmentApplyRejectsAnAmbiguousSourceWithoutLoggingValues(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	script, desired := filepath.Join(dir, "overlay.py"), filepath.Join(dir, "desired.json")
	os.WriteFile(script, []byte(environmentOverlayScript), 0600)
	os.WriteFile(desired, []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"app","env":[{"name":"PASSWORD","value":"do-not-log-this","valueFrom":{"secretKeyRef":{"name":"secret","key":"password"}}}]}]}}}}`), 0600)
	out, err := exec.Command(python, script, desired, filepath.Join(dir, "absent.json")).CombinedOutput()
	if err == nil {
		t.Fatal("ambiguous source accepted")
	}
	for i := 0; i+len("do-not-log-this") <= len(out); i++ {
		if string(out[i:i+len("do-not-log-this")]) == "do-not-log-this" {
			t.Fatal("secret value printed by validation")
		}
	}
}

func TestEnvironmentApplyRejectsRepeatedNamesWithoutLoggingValues(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	script, desired := filepath.Join(dir, "overlay.py"), filepath.Join(dir, "desired.json")
	os.WriteFile(script, []byte(environmentOverlayScript), 0600)
	os.WriteFile(desired, []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"app","env":[{"name":"APP_ENV","value":"private-value"},{"name":"APP_ENV","value":"another-value"}]}]}}}}`), 0600)
	out, err := exec.Command(python, script, desired, filepath.Join(dir, "absent.json")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "duplicate environment variable name: APP_ENV") || strings.Contains(string(out), "private-value") {
		t.Fatal("invalid duplicate should report the name only")
	}
}

func TestGuardedWorkloadApplyHidesTheFailedPatch(t *testing.T) {
	command := `sh -c 'echo "patch with private-value" >&2; echo "\$setElementOrder list" >&2; exit 1'`
	dir := t.TempDir()
	cmd := exec.Command("sh", "-euc", guardedWorkloadCommand(command, "预检"))
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "合并列表的键或顺序冲突") || strings.Contains(string(out), "private-value") {
		t.Fatal("apply should print its failure reason and suppress the raw patch")
	}
	if _, err := os.Stat(filepath.Join(dir, ".ops-workload-apply-result.txt")); !os.IsNotExist(err) {
		t.Fatal("failed apply left raw output in the workspace")
	}
}
