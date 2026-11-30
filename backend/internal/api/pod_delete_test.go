package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"k3s-ops/backend/internal/auth"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	appslisters "k8s.io/client-go/listers/apps/v1"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

const failedPodPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/pods/cyan-new-api-old/deletions"
const failedPodRequest = `{"podUID":"old-pod-uid","workloadUID":"cyan-new-api-uid","reason":"清理发布失败实例"}`

func failedPodFixture(t *testing.T) (*Server, string, *fake.Clientset) {
	t.Helper()
	s, token, client := managementFixture(t)
	ctx := context.Background()
	yes := true
	one := int32(1)
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "cyan-new-api"}}
	d.Spec.Replicas = &one
	d.Status.ReadyReplicas = 1
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	previous, _ := s.cache.Deployments.List(labels.Everything())
	for _, v := range previous {
		index.Add(v.DeepCopy())
	}
	index.Add(d.DeepCopy())
	s.cache.Deployments = appslisters.NewDeploymentLister(index)
	client.AppsV1().ReplicaSets("test-b").Create(ctx, &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "cyan-new-api-rs", Namespace: "test-b", UID: "rs-uid", Labels: d.Spec.Template.Labels, OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: d.Name, UID: d.UID, Controller: &yes}}}}, metav1.CreateOptions{})
	client.CoreV1().Pods("test-b").Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cyan-new-api-old", Namespace: "test-b", UID: "old-pod-uid", ResourceVersion: "17", Labels: d.Spec.Template.Labels, OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "cyan-new-api-rs", UID: "rs-uid", Controller: &yes}}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "registry.test/cyan/api:bad"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}}}, metav1.CreateOptions{})
	return s, token, client
}

func TestDeleteFailedPodReturnsFreshCountsAndPreservesApplicationData(t *testing.T) {
	s, token, client := failedPodFixture(t)
	deleted := 0
	client.PrependReactor("delete", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
		opts := a.(ktesting.DeleteAction).GetDeleteOptions()
		if opts.Preconditions == nil || opts.Preconditions.UID == nil || *opts.Preconditions.UID != "old-pod-uid" || opts.Preconditions.ResourceVersion == nil || *opts.Preconditions.ResourceVersion != "17" || opts.GracePeriodSeconds != nil {
			t.Fatal("unsafe or forced deletion", opts)
		}
		deleted++
		return false, nil, nil
	})
	body := scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, 200)
	var response struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(body), &response)
	r := response.Data
	if deleted != 1 || r.State != "deleted" || r.Runtime == nil || len(r.Runtime.Pods) != 0 || r.Runtime.Ready != 0 || r.Runtime.Desired != 1 || r.Runtime.PodFailed != 0 {
		t.Fatalf("stale runtime: %s", body)
	}
	ctx := context.Background()
	if _, err := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{}); err != nil {
		t.Fatal("workload removed", err)
	}
	if _, err := client.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, "keep-data", metav1.GetOptions{}); err != nil {
		t.Fatal("data removed", err)
	}
	if _, err := client.CoreV1().ConfigMaps("test-b").Get(ctx, "keep-config", metav1.GetOptions{}); err != nil {
		t.Fatal("config removed", err)
	}
	// A lost HTTP response can be retried using the old UID without deleting a new Pod.
	scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, 200)
	if deleted != 1 {
		t.Fatal("replayed delete")
	}
	for _, a := range client.Actions() {
		if a.GetVerb() == "delete" && a.GetResource().Resource != "pods" {
			t.Fatal("non-Pod resource was deleted", a.GetResource())
		}
	}
}

func TestStatefulFailedPodCleanupKeepsControllerAndPersistentVolumes(t *testing.T) {
	s, token, client := failedPodFixture(t)
	ctx := context.Background()
	yes := true
	one := int32(1)
	d := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "cyan-api", Namespace: "test-b", UID: "stateful-uid"}, Spec: appsv1.StatefulSetSpec{Replicas: &one, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "cyan-api"}}}}
	client.AppsV1().StatefulSets("test-b").Create(ctx, d, metav1.CreateOptions{})
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cyan-api-0", Namespace: "test-b", UID: "failed-stateful-pod", ResourceVersion: "21", Labels: map[string]string{"app": "cyan-api"}, OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: d.Name, UID: d.UID, Controller: &yes}}}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted"}}
	client.CoreV1().Pods("test-b").Create(ctx, p, metav1.CreateOptions{})
	// Use an unrestricted admin for this fixture's newly inserted controller;
	// scoped access was independently tested against the cached Deployment.
	token, _, _ = s.auth.Login("admin", "Test-password-123")
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/workloads/statefulset/cyan-api/pods/cyan-api-0/deletions", `{"podUID":"failed-stateful-pod","workloadUID":"stateful-uid"}`, 200)
	if _, e := client.AppsV1().StatefulSets("test-b").Get(ctx, d.Name, metav1.GetOptions{}); e != nil {
		t.Fatal("StatefulSet was deleted")
	}
	if _, e := client.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, "keep-data", metav1.GetOptions{}); e != nil {
		t.Fatal("PVC was deleted")
	}
}

func TestAcceptedPodDeletionDoesNotBecomeAnErrorWhenRuntimeReadbackFails(t *testing.T) {
	s, token, client := failedPodFixture(t)
	client.PrependReactor("list", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("temporary apiserver read outage")
	})
	var result struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, 200)), &result)
	if result.Data.State != "deleted" || result.Data.Runtime != nil || result.Data.Warning == "" {
		t.Fatal("delete was misreported", result.Data)
	}
}

func TestFailedPodDeletionRejectsRecoveredReplacedForeignAndConflictingInstances(t *testing.T) {
	for _, mode := range []string{"healthy", "replaced-pod", "replaced-workload", "foreign-owner", "replicaset-replaced", "conflict", "frozen"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := failedPodFixture(t)
			ctx := context.Background()
			p, _ := client.CoreV1().Pods("test-b").Get(ctx, "cyan-new-api-old", metav1.GetOptions{})
			switch mode {
			case "healthy":
				p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				p.Status.ContainerStatuses = nil
			case "replaced-pod":
				p.UID = "new-pod-uid"
			case "foreign-owner":
				p.OwnerReferences[0].UID = "foreign-rs"
			case "replicaset-replaced":
				rs, _ := client.AppsV1().ReplicaSets("test-b").Get(ctx, "cyan-new-api-rs", metav1.GetOptions{})
				rs.UID = "new-rs-uid"
				client.AppsV1().ReplicaSets("test-b").Update(ctx, rs, metav1.UpdateOptions{})
			case "replaced-workload":
				d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
				d.UID = "new-workload-uid"
				client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
			case "conflict":
				client.PrependReactor("delete", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "pods"}, p.Name, fmt.Errorf("became ready"))
				})
			case "frozen":
				s.reg.SetState("test", "frozen")
			}
			client.CoreV1().Pods("test-b").Update(ctx, p, metav1.UpdateOptions{})
			status := 409
			if mode == "frozen" {
				status = 403
			}
			scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, status)
			if current, err := client.CoreV1().Pods("test-b").Get(ctx, p.Name, metav1.GetOptions{}); err != nil || current.UID != p.UID {
				t.Fatal("wrong instance removed")
			}
		})
	}
}

func TestDeletingPodHasPendingStateAndReplacementIsReadLive(t *testing.T) {
	s, token, client := failedPodFixture(t)
	ctx := context.Background()
	client.PrependReactor("delete", "pods", func(a ktesting.Action) (bool, runtime.Object, error) {
		obj, _ := client.Tracker().Get(corev1.SchemeGroupVersion.WithResource("pods"), "test-b", a.(ktesting.DeleteAction).GetName())
		p := obj.(*corev1.Pod).DeepCopy()
		now := metav1.Now()
		p.DeletionTimestamp = &now
		client.Tracker().Update(corev1.SchemeGroupVersion.WithResource("pods"), p, "test-b")
		return true, nil, nil
	})
	var result struct{ Data failedPodDeleteResult }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, 200)), &result)
	if result.Data.State != "deleting" || result.Data.Runtime.PodDeleting != 1 || result.Data.Runtime.PodFailed != 0 || result.Data.Runtime.Pods[0].Deletable {
		t.Fatal(result.Data)
	}
	client.Tracker().Delete(corev1.SchemeGroupVersion.WithResource("pods"), "test-b", "cyan-new-api-old")
	yes := true
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cyan-new-api-new", Namespace: "test-b", UID: "new-pod-uid", Labels: map[string]string{"app": "cyan-new-api"}, OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "cyan-new-api-rs", UID: "rs-uid", Controller: &yes}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
	client.CoreV1().Pods("test-b").Create(ctx, p, metav1.CreateOptions{})
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/workloads/deployment/cyan-new-api?fresh=1", "", 200)
	var runtime struct{ Data workloadDetail }
	json.Unmarshal([]byte(body), &runtime)
	if runtime.Data.Ready != 1 || runtime.Data.PodFailed != 0 || len(runtime.Data.Pods) != 1 || runtime.Data.Pods[0].UID != "new-pod-uid" {
		t.Fatal(body)
	}
}

func TestFailedPodDeletionRequiresCapabilityAndDataScope(t *testing.T) {
	s, token, _ := failedPodFixture(t)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/workloads/deployment/gold-api/pods/cyan-new-api-old/deletions", failedPodRequest, 403)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-a/workloads/deployment/cyan-new-api/pods/cyan-new-api-old/deletions", failedPodRequest, 403)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读应用", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", failedPodPath, failedPodRequest, 403)
}
