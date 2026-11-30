package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ktesting "k8s.io/client-go/testing"
)

const recoveryRequest = "{\"podUID\":\"old-pod-uid\",\"workloadUID\":\"cyan-new-api-uid\",\"mode\":\"recover\",\"reason\":\"节点恢复后重建未就绪实例\"}"

func TestPodRecoveryRestartsUnreadyInstanceWithoutRequiringCompletedRollout(t *testing.T) {
	s, token, client := failedPodFixture(t)
	ctx := context.Background()
	before, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	before.Generation = 12
	before.Status = appsv1.DeploymentStatus{ObservedGeneration: 12, Replicas: 1, UpdatedReplicas: 1, UnavailableReplicas: 1}
	client.AppsV1().Deployments("test-b").Update(ctx, before, metav1.UpdateOptions{})
	evictions := 0
	client.PrependReactor("create", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		eviction := a.(ktesting.CreateAction).GetObject().(*policyv1.Eviction)
		if eviction.DeleteOptions == nil || eviction.DeleteOptions.Preconditions == nil ||
			eviction.DeleteOptions.Preconditions.UID == nil || *eviction.DeleteOptions.Preconditions.UID != "old-pod-uid" ||
			eviction.DeleteOptions.Preconditions.ResourceVersion == nil || *eviction.DeleteOptions.Preconditions.ResourceVersion != "17" ||
			eviction.DeleteOptions.GracePeriodSeconds != nil {
			t.Fatal("recovery lost instance guards or forced termination")
		}
		evictions++
		client.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), "test-b", eviction.Name)
		return true, nil, nil
	})
	var result struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", podRestartPath, recoveryRequest, 200)), &result)
	if evictions != 1 || result.Data.RestartMode != "recover" || result.Data.Runtime == nil || result.Data.Runtime.Ready != 0 {
		t.Fatal("recovery did not expose actual unavailable state", result.Data, evictions)
	}
	after, _ := client.AppsV1().Deployments("test-b").Get(ctx, before.Name, metav1.GetOptions{})
	if managementJSON(before.Spec) != managementJSON(after.Spec) {
		t.Fatal("recovery changed image, configuration or replicas")
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "delete" || action.GetVerb() == "patch" || action.GetVerb() == "update" && action.GetResource().Resource != "deployments" {
			t.Fatal("recovery performed an unexpected mutation", action)
		}
	}
	scopeCall(t, s.Router(), token, "POST", podRestartPath, recoveryRequest, 200)
	if evictions != 1 {
		t.Fatal("retry repeated eviction")
	}
}

func TestPodRecoveryRejectsRecoveredOrChangedInstancesAndRespectsBudgetsAndRealJobs(t *testing.T) {
	for _, mode := range []string{"ready", "new-uid", "pdb", "concurrent-change", "active-job", "terminal-job"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := failedPodFixture(t)
			ctx := context.Background()
			if mode == "ready" {
				makePodHealthy(t, client)
			}
			if mode == "new-uid" {
				p, _ := client.CoreV1().Pods("test-b").Get(ctx, "cyan-new-api-old", metav1.GetOptions{})
				p.UID = "replacement-uid"
				client.CoreV1().Pods("test-b").Update(ctx, p, metav1.UpdateOptions{})
			}
			if mode == "active-job" || mode == "terminal-job" {
				state := jobstore.StateExecuting
				if mode == "terminal-job" {
					state = jobstore.StateFailedVerify
				}
				s.jobs.Create(&jobstore.Job{ID: "recovery-busy-job", Type: "application-environment", Namespace: "test-b", Target: "deployment/cyan-new-api", State: state})
				s.jobs.SetState("recovery-busy-job", state, "test state")
			}
			evictions := 0
			client.PrependReactor("create", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() != "eviction" {
					return false, nil, nil
				}
				evictions++
				if mode == "pdb" {
					return true, nil, apierrors.NewTooManyRequests("disruption budget", 1)
				}
				if mode == "concurrent-change" {
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, "cyan-new-api-old", fmt.Errorf("became ready"))
				}
				return true, nil, nil
			})
			status := 409
			if mode == "pdb" {
				status = 429
			}
			if mode == "terminal-job" {
				status = 200
			}
			scopeCall(t, s.Router(), token, "POST", podRestartPath, recoveryRequest, status)
			if mode != "pdb" && mode != "concurrent-change" && mode != "terminal-job" && evictions != 0 {
				t.Fatal("unsafe recovery attempted eviction")
			}
			if mode == "terminal-job" && evictions != 1 {
				t.Fatal("terminal history incorrectly blocked recovery")
			}
		})
	}
}
