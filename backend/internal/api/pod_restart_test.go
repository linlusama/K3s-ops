package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const instanceRestartRequest = `{"podUID":"old-pod-uid","workloadUID":"cyan-new-api-uid","reason":"显式重建单个实例","mode":"instance"}`

const podRestartPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/pods/cyan-new-api-old/restarts"

func makePodHealthy(t *testing.T, c *fake.Clientset) {
	t.Helper()
	ctx := context.Background()
	p, err := c.CoreV1().Pods("test-b").Get(ctx, "cyan-new-api-old", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p.Status.Phase = corev1.PodRunning
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", Image: p.Spec.Containers[0].Image, Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	if _, err = c.CoreV1().Pods("test-b").Update(ctx, p, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestPodRestartUsesUIDBoundEvictionAndPreservesApplication(t *testing.T) {
	s, token, client := failedPodFixture(t)
	makePodHealthy(t, client)
	ctx := context.Background()
	calls := 0
	before, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	client.PrependReactor("create", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "eviction" {
			t.Fatal("restart must use eviction", a)
		}
		e := a.(ktesting.CreateAction).GetObject().(*policyv1.Eviction)
		if e.Name != "cyan-new-api-old" || e.Namespace != "test-b" || e.DeleteOptions == nil || e.DeleteOptions.Preconditions == nil || e.DeleteOptions.Preconditions.UID == nil || *e.DeleteOptions.Preconditions.UID != "old-pod-uid" || e.DeleteOptions.Preconditions.ResourceVersion == nil || *e.DeleteOptions.Preconditions.ResourceVersion != "17" || e.DeleteOptions.GracePeriodSeconds != nil {
			t.Fatalf("unsafe restart: %+v", e)
		}
		calls++
		client.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), "test-b", e.Name)
		return true, nil, nil
	})
	var result struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", podRestartPath, instanceRestartRequest, 200)), &result)
	if calls != 1 || result.Data.Action != "restart" || result.Data.Runtime == nil || result.Data.Runtime.Ready != 0 || result.Data.Runtime.Desired != 1 {
		t.Fatal(result.Data, calls)
	}
	after, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	if managementJSON(before.Spec) != managementJSON(after.Spec) || before.UID != after.UID {
		t.Fatal("restart changed controller specification")
	}
	if _, err := client.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, "keep-data", metav1.GetOptions{}); err != nil {
		t.Fatal("persistent volume removed")
	}
	scopeCall(t, s.Router(), token, "POST", podRestartPath, instanceRestartRequest, 200)
	if calls != 1 {
		t.Fatal("duplicate restart was replayed")
	}
	for _, a := range client.Actions() {
		if a.GetVerb() == "delete" {
			t.Fatal("restart bypassed eviction", a.GetResource())
		}
	}
}

func TestPodRestartRespectsBudgetsAndRejectsChangedOrUnavailableTargets(t *testing.T) {
	for _, mode := range []string{"pdb", "conflict", "new-uid", "foreign-owner", "scale-zero", "completed", "frozen", "other-replica-not-ready", "other-pod-terminating"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := failedPodFixture(t)
			makePodHealthy(t, client)
			ctx := context.Background()
			evictions := 0
			client.PrependReactor("create", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
				if a.GetSubresource() != "eviction" {
					return false, nil, nil
				}
				evictions++
				if mode == "pdb" {
					return true, nil, apierrors.NewTooManyRequests("disruption budget", 1)
				}
				return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, "cyan-new-api-old", fmt.Errorf("instance changed"))
			})
			p, _ := client.CoreV1().Pods("test-b").Get(ctx, "cyan-new-api-old", metav1.GetOptions{})
			switch mode {
			case "new-uid":
				p.UID = "replacement-uid"
			case "foreign-owner":
				p.OwnerReferences[0].UID = "foreign-rs-uid"
			case "completed":
				p.Status.Phase = corev1.PodSucceeded
			case "scale-zero", "other-replica-not-ready":
				d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
				count := int32(0)
				if mode == "other-replica-not-ready" {
					count = 2
				}
				d.Spec.Replicas = &count
				client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
			case "frozen":
				s.reg.SetState("test", "frozen")
			case "other-pod-terminating":
				other := p.DeepCopy()
				other.Name = "cyan-new-api-other"
				other.UID = "other-uid"
				now := metav1.Now()
				other.DeletionTimestamp = &now
				client.CoreV1().Pods("test-b").Create(ctx, other, metav1.CreateOptions{})
			}
			client.CoreV1().Pods("test-b").Update(ctx, p, metav1.UpdateOptions{})
			status := 409
			if mode == "pdb" {
				status = 429
			}
			if mode == "frozen" {
				status = 403
			}
			scopeCall(t, s.Router(), token, "POST", podRestartPath, instanceRestartRequest, status)
			if mode != "pdb" && mode != "conflict" && evictions != 0 {
				t.Fatal("evicted a rejected target")
			}
			if current, e := client.CoreV1().Pods("test-b").Get(ctx, p.Name, metav1.GetOptions{}); e != nil || current.UID != p.UID {
				t.Fatal("rejected restart removed an instance")
			}
		})
	}
}

func TestRestartAndFailureCleanupHaveSeparateScopedPermissions(t *testing.T) {
	s, token, client := failedPodFixture(t)
	makePodHealthy(t, client)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/workloads/deployment/gold-api/pods/cyan-new-api-old/restarts", instanceRestartRequest, 403)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-a/workloads/deployment/cyan-new-api/pods/cyan-new-api-old/restarts", instanceRestartRequest, 403)
	role := auth.RoleDefinition{ID: "limited", Name: "仅清理失败 Pod", Permissions: []string{"page.applications", "pods.delete"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", podRestartPath, instanceRestartRequest, 403)
	// A forged action in the cleanup endpoint cannot expand its authority.
	scopeCall(t, s.Router(), token, "POST", failedPodPath, `{"action":"restart","podUID":"old-pod-uid","workloadUID":"cyan-new-api-uid"}`, 409)
	role.Permissions = []string{"page.applications", "pods.restart"}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", failedPodPath, instanceRestartRequest, 403)
}
