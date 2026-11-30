package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ktesting "k8s.io/client-go/testing"
)

func TestRollingRestartKeepsOldPodAndRetriesAreIdempotent(t *testing.T) {
	s, token, client := failedPodFixture(t)
	makePodHealthy(t, client)
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Generation = 5
	d.ResourceVersion = "33"
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: 5, Replicas: 1, ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 1}
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	before := d.Spec.Template.DeepCopy()
	var result struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", podRestartPath, failedPodRequest, 200)), &result)
	if result.Data.RestartMode != "rolling" || result.Data.RestartID == "" || result.Data.State != "rolling" {
		t.Fatal(result.Data)
	}
	if _, err := client.CoreV1().Pods("test-b").Get(ctx, "cyan-new-api-old", metav1.GetOptions{}); err != nil {
		t.Fatal("healthy old Pod was removed", err)
	}
	after, _ := client.AppsV1().Deployments("test-b").Get(ctx, d.Name, metav1.GetOptions{})
	if managementJSON(before.Spec) != managementJSON(after.Spec.Template.Spec) || *after.Spec.Replicas != 1 || after.Spec.MinReadySeconds < 20 {
		t.Fatal("restart changed image/config or missed stable readiness")
	}
	if after.Spec.Strategy.RollingUpdate.MaxUnavailable.IntVal != 0 || after.Spec.Strategy.RollingUpdate.MaxSurge.IntVal != 1 {
		t.Fatal("unsafe update policy")
	}
	scopeCall(t, s.Router(), token, "POST", podRestartPath, failedPodRequest, 200)
	mutations := 0
	for _, a := range client.Actions() {
		if a.GetVerb() == "delete" || a.GetSubresource() == "eviction" {
			t.Fatal("rolling restart evicted a Pod", a)
		}
		if a.GetVerb() == "patch" && a.GetResource().Resource == "deployments" {
			mutations++
			var patch []map[string]any
			json.Unmarshal(a.(ktesting.PatchAction).GetPatch(), &patch)
			tests := map[string]bool{}
			for _, op := range patch {
				if op["op"] == "test" {
					tests[op["path"].(string)] = true
				}
			}
			if !tests["/metadata/uid"] || !tests["/metadata/resourceVersion"] || !tests["/spec/template"] {
				t.Fatal("restart lacks concurrency guards")
			}
		}
	}
	if mutations != 1 {
		t.Fatal("same source Pod restarted twice", mutations)
	}
}

func TestRollingRestartRejectsUnfinishedRolloutAndDoesNotEvictOnPatchFailure(t *testing.T) {
	for _, mode := range []string{"not-observed", "new-not-available", "superseded", "forbidden", "conflict", "recreate"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := failedPodFixture(t)
			makePodHealthy(t, client)
			ctx := context.Background()
			d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
			d.Generation = 5
			d.Status = appsv1.DeploymentStatus{ObservedGeneration: 5, Replicas: 1, ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 1}
			status := 409
			switch mode {
			case "not-observed":
				d.Status.ObservedGeneration = 4
			case "new-not-available":
				d.Status.AvailableReplicas = 0
			case "superseded":
				d.Status.UpdatedReplicas = 0
			case "recreate":
				d.Spec.Strategy.Type = appsv1.RecreateDeploymentStrategyType
			case "forbidden":
				status = 403
			}
			client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
			calls := 0
			client.PrependReactor("patch", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
				calls++
				if mode == "forbidden" {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, d.Name, fmt.Errorf("denied"))
				}
				return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "deployments"}, d.Name, fmt.Errorf("changed"))
			})
			body := `{"podUID":"old-pod-uid","workloadUID":"cyan-new-api-uid","mode":"rolling"}`
			scopeCall(t, s.Router(), token, "POST", podRestartPath, body, status)
			if mode != "forbidden" && mode != "conflict" && calls != 0 {
				t.Fatal("invalid rollout was mutated")
			}
			for _, a := range client.Actions() {
				if a.GetVerb() == "delete" || a.GetSubresource() == "eviction" {
					t.Fatal("restart fell back to disruption")
				}
			}
		})
	}
}
