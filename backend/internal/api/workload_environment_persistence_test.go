package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	ktesting "k8s.io/client-go/testing"
)

func TestEnvironmentSaveRetainsApplicationScopedPolicyAndReadback(t *testing.T) {
	s, token, client := environmentFixture(t)
	original, err := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	other := original.DeepCopy()
	other.Name = "another-app"
	other.UID = "other-uid"
	if _, err := client.AppsV1().Deployments("test-b").Create(context.Background(), other, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	state := readEnvironment(t, s, token)
	req := environmentRequest(state)
	req.Changes = append(req.Changes, environmentChange{Container: "app", Name: "URL", Source: "value", Value: "http://only-this-app"}, environmentChange{Container: "app", Name: "NEW_PASSWORD", Source: "sensitive", Value: "private-application-password"})
	plan, code, err := s.planWorkloadEnvironment(context.Background(), "admin", "test-b", "deployment", "cyan-new-api", req)
	if err != nil || code != 200 {
		t.Fatal(code, err)
	}
	req.Fingerprint = plan.Fingerprint
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes", environmentJSON(req), 200)
	var job *jobstore.Job
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		job, _ = s.jobs.Get(req.RequestID)
		if job != nil && job.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job == nil || job.State != jobstore.StateSucceeded {
		t.Fatal("independent environment save failed", job)
	}
	actual, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	policy, err := appdeploy.ReadEnvironmentOverrides(actual.Annotations, "test-b", "deployment", actual.Name, string(actual.UID))
	if err != nil || policy == nil || len(policy.Variables) != 3 {
		t.Fatal("independent policy was not saved", err)
	}
	if strings.Contains(actual.Annotations[appdeploy.EnvironmentOverridesAnnotation], "private-application-password") {
		t.Fatal("sensitive override duplicated a password in metadata")
	}
	public := scopeCall(t, s.Router(), token, "GET", environmentPath, "", 200)
	var result struct{ Data workloadEnvironment }
	json.Unmarshal([]byte(public), &result)
	persisted := 0
	for _, row := range result.Data.Containers[0].Variables {
		if row.Persisted {
			persisted++
		}
	}
	if persisted != 3 || result.Data.OverrideCount != 3 || strings.Contains(public, "private-application-password") {
		t.Fatal("readback lost persisted-state labels or leaked a value")
	}
	unchanged, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), other.Name, metav1.GetOptions{})
	if unchanged.Annotations[appdeploy.EnvironmentOverridesAnnotation] != "" || unchanged.Spec.Template.Spec.Containers[0].Env[0].Value != original.Spec.Template.Spec.Containers[0].Env[0].Value {
		t.Fatal("another app was changed")
	}
	shared, _ := client.CoreV1().ConfigMaps("test-b").Get(context.Background(), "shared-endpoints", metav1.GetOptions{})
	if shared.Data["URL"] != "http://shared.invalid" {
		t.Fatal("shared ConfigMap was changed instead of an application override")
	}
}
func TestEnvironmentDoesNotReportAppliedWhenAPIReadbackDiffers(t *testing.T) {
	s, token, client := environmentFixture(t)
	client.PrependReactor("patch", "deployments", func(action ktesting.Action) (bool, runtime.Object, error) {
		if len(action.(ktesting.PatchActionImpl).GetPatchOptions().DryRun) > 0 {
			return false, nil, nil
		}
		current, err := client.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), action.GetNamespace(), action.(ktesting.PatchAction).GetName())
		return true, current, err
	})
	req := environmentRequest(readEnvironment(t, s, token))
	p, _, err := s.planWorkloadEnvironment(context.Background(), "admin", "test-b", "deployment", "cyan-new-api", req)
	if err != nil {
		t.Fatal(err)
	}
	req.Fingerprint = p.Fingerprint
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes", environmentJSON(req), 200)
	var job *jobstore.Job
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		job, _ = s.jobs.Get(req.RequestID)
		if job != nil && job.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job == nil || job.State != jobstore.StatePartial || !strings.Contains(job.Result, "重新读取") {
		t.Fatal("write acknowledgement was incorrectly reported as applied", job)
	}
	if progress := s.environmentProgress("admin", job); progress.ConfigurationApplied || progress.InstancesReady {
		t.Fatal("unverified state reported as applied")
	}
}
func TestManagedEnvironmentSaveUpgradesPersistenceWithoutLosingPendingRuntime(t *testing.T) {
	s, _, upstream, spec := publishConfigurationFixture(t, true)
	s.environmentWriter = func(string) (kubernetes.Interface, error) { return s.clientset, nil }
	live, _ := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
	live.ResourceVersion = "100"
	if _, err := s.clientset.AppsV1().Deployments(spec.Namespace).Update(context.Background(), live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	raw := upstream.raw
	upstream.mu.Unlock()
	settings, err := appdeploy.ReadPublishSettings(raw, spec)
	if err != nil {
		t.Fatal(err)
	}
	settings.Runtime.MemoryLimit = "3Gi"
	settings.Runtime.Env = append(settings.Runtime.Env, appdeploy.Env{Name: "PENDING_ONLY", Source: "value", Value: "not-live"})
	next, _, err := appdeploy.ReplacePublishSettings(raw, spec, settings)
	if err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	upstream.raw = next
	upstream.mu.Unlock()
	state, code, err := s.readWorkloadEnvironment(context.Background(), "admin", spec.Namespace, spec.Kind, spec.Name)
	if err != nil || code != 200 || !state.Editable {
		t.Fatal(code, err, state.Reason)
	}
	container := state.Containers[0].Name
	req := environmentInput{Revision: state.Revision, Action: "save-restart", Changes: []environmentChange{{Container: container, Name: "HOST", Source: "value", Value: "persistent-new-host"}}, Reason: "更新当前应用变量", RequestID: "env-persistence-12345"}
	p, code, err := s.planWorkloadEnvironment(context.Background(), "admin", spec.Namespace, spec.Kind, spec.Name, req)
	if err != nil || code != 200 {
		t.Fatal(code, err)
	}
	saved, err := appdeploy.ReadPublishSettings(p.next, spec)
	if err != nil || saved.Runtime.MemoryLimit != "3Gi" || !strings.Contains(environmentJSON(saved.Runtime.Env), "PENDING_ONLY") {
		t.Fatal("pending release settings were lost", err)
	}
	if strings.Contains(environmentJSON(p.template.Spec.Containers), "not-live") {
		t.Fatal("unrelated pending runtime was applied to running containers")
	}
	if p.annotations[appdeploy.EnvironmentOverridesAnnotation] == "" {
		t.Fatal("independent application policy missing")
	}
	if !strings.Contains(p.next, "K3S_OPS_ENVIRONMENT_PERSISTENCE_V1") {
		t.Fatal("future releases can overwrite environment values")
	}
}
