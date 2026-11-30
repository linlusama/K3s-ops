package api

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const powerPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/power"

func powerRequest(action, id string, count int32) string {
	return managementJSON(map[string]any{"action": action, "requestId": id, "workloadUID": "cyan-new-api-uid", "expectedReplicas": count, "reason": "维护期间停止与恢复"})
}
func powerFixture(t *testing.T) (*Server, string, *fake.Clientset) {
	t.Helper()
	s, _, client := failedPodFixture(t)
	token, _, e := s.auth.Login("admin", "Test-password-123")
	if e != nil {
		t.Fatal(e)
	}
	s.environmentWriter = func(string) (kubernetes.Interface, error) { return client, nil }
	client.PrependReactor("patch", "*", func(a ktesting.Action) (bool, runtime.Object, error) {
		patch := a.(ktesting.PatchAction)
		if len(a.(ktesting.PatchActionImpl).GetPatchOptions().DryRun) > 0 {
			return true, &appsv1.Deployment{}, nil
		}
		var operations []map[string]any
		if json.Unmarshal(patch.GetPatch(), &operations) != nil || operations[0]["path"] != "/metadata/uid" || operations[1]["path"] != "/metadata/resourceVersion" {
			t.Fatal("patch must bind identity and version")
		}
		return false, nil, nil
	})
	return s, token, client
}
func TestWorkloadPowerStopResumeAndReplayKeepResources(t *testing.T) {
	s, token, client := powerFixture(t)
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	n := int32(3)
	d.Spec.Replicas = &n
	d.Annotations = map[string]string{"retain": "yes"}
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	var result struct{ Data workloadPowerResult }
	body := scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("stop", "power-stop-00001", 3), 200)
	json.Unmarshal([]byte(body), &result)
	if result.Data.Desired != 0 || result.Data.ResumeReplicas != 3 || result.Data.Runtime == nil || result.Data.Runtime.Desired != 0 {
		t.Fatal(body)
	}
	after, _ := client.AppsV1().Deployments("test-b").Get(ctx, d.Name, metav1.GetOptions{})
	if *after.Spec.Replicas != 0 || after.Annotations[resumeReplicasAnnotation] != "3" || after.Annotations["retain"] != "yes" || !reflect.DeepEqual(after.Spec.Template, d.Spec.Template) {
		t.Fatal("stop changed more than replica count and marker")
	}
	scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("stop", "power-stop-00001", 3), 200)
	scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("resume", "power-resume-0001", 0), 200)
	after, _ = client.AppsV1().Deployments("test-b").Get(ctx, d.Name, metav1.GetOptions{})
	if *after.Spec.Replicas != 3 {
		t.Fatal("did not restore original replicas")
	}
	scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("stop", "power-stop-00001", 3), 409)
	for _, a := range client.Actions() {
		if a.GetVerb() == "delete" || a.GetVerb() == "create" && a.GetResource().Resource == "pods" && a.GetSubresource() == "eviction" {
			t.Fatal("stop must not delete resources or evict pods directly")
		}
	}
	for _, name := range []string{"keep-data"} {
		if _, err := client.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.CoreV1().ConfigMaps("test-b").Get(ctx, "keep-config", metav1.GetOptions{}); err != nil {
		t.Fatal(err)
	}
	j, ok := s.jobs.Get("power-stop-00001")
	if !ok || j.State != jobstore.StateSucceeded || j.Actor != "admin" || j.Params["action"] != "stop" {
		t.Fatal("missing completed operation record", j)
	}
}
func TestWorkloadPowerRejectsStaleUnsafeAndBusyRequests(t *testing.T) {
	for _, mode := range []string{"uid", "replicas", "frozen", "hpa", "busy", "writer", "paused", "gitops", "permission"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := powerFixture(t)
			ctx := context.Background()
			d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
			code := 409
			switch mode {
			case "uid":
				d.UID = "replacement"
			case "replicas":
				n := int32(2)
				d.Spec.Replicas = &n
			case "frozen":
				s.reg.SetState("test", "frozen")
				code = 403
			case "hpa":
				client.AutoscalingV2().HorizontalPodAutoscalers("test-b").Create(ctx, &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metav1.ObjectMeta{Name: "auto"}, Spec: autoscalingv2.HorizontalPodAutoscalerSpec{ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: d.Name}}}, metav1.CreateOptions{})
			case "busy":
				s.jobs.Create(&jobstore.Job{ID: "existing-job", Type: "application-resources", Namespace: "test-b", Target: "deployment/" + d.Name})
			case "writer":
				s.environmentWriter = func(string) (kubernetes.Interface, error) { return nil, fmt.Errorf("not configured") }
				code = 403
			case "paused":
				d.Spec.Paused = true
			case "gitops":
				d.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "managed"}
			case "permission":
				token, _, _ = s.auth.Login("reader", "Reader-password-123")
				code = 401
			}
			client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("stop", "power-blocked-001", 1), code)
			for _, a := range client.Actions() {
				if a.GetVerb() == "patch" {
					t.Fatal("blocked operation wrote workload")
				}
			}
		})
	}
}
func TestWorkloadPowerPermissionsAndBusinessNamespaceScope(t *testing.T) {
	s, _, client := powerFixture(t)
	if e := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程运行维护", Permissions: []string{"page.applications", "applications.stop"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); e != nil {
		t.Fatal(e)
	}
	token, _, e := s.auth.Login("limited", "Test-password-123")
	if e != nil {
		t.Fatal(e)
	}
	scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("stop", "power-scope-0001", 1), 200)
	client.ClearActions()
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/workloads/deployment/gold-api/power", powerRequest("stop", "power-scope-0002", 1), 403)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-a/workloads/deployment/cyan-api/power", powerRequest("stop", "power-scope-0003", 1), 403)
	if e = s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读", Permissions: []string{"page.applications"}}, false); e != nil {
		t.Fatal(e)
	}
	scopeCall(t, s.Router(), token, "POST", powerPath, powerRequest("resume", "power-scope-0004", 0), 403)
	for _, a := range client.Actions() {
		if a.GetVerb() == "patch" {
			t.Fatal("scope bypass")
		}
	}
}
func TestWorkloadPowerStatefulDataRetentionAndZeroReplicaValidation(t *testing.T) {
	s, token, client := powerFixture(t)
	ctx := context.Background()
	n := int32(2)
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "test-b", UID: "db-uid", ResourceVersion: "9"}, Spec: appsv1.StatefulSetSpec{Replicas: &n, PersistentVolumeClaimRetentionPolicy: &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{WhenScaled: appsv1.DeletePersistentVolumeClaimRetentionPolicyType}}}
	client.AppsV1().StatefulSets("test-b").Create(ctx, sts, metav1.CreateOptions{})
	body := `{"action":"stop","requestId":"power-stateful-001","workloadUID":"db-uid","expectedReplicas":2,"reason":"维护停止"}`
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/workloads/statefulset/db/power", body, 409)
	// Zero is valid for resume, but missing expectedReplicas is not zero.
	scopeCall(t, s.Router(), token, "POST", powerPath, `{"action":"resume","requestId":"power-missing-001","workloadUID":"cyan-new-api-uid","reason":"恢复应用"}`, 400)
}
