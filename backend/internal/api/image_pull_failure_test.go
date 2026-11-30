package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/releases"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestEnvironmentRolloutUsesPullFailureFromItsOwnChange(t *testing.T) {
	s, _, client := environmentFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	const changeID = "current-env-change"
	d, err := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d.Spec.Template.Annotations = map[string]string{"k3s-ops.io/environment-change": changeID}
	d.Status.ObservedGeneration = d.Generation
	d.Status.Replicas, d.Status.UpdatedReplicas, d.Status.ReadyReplicas, d.Status.AvailableReplicas = 2, 1, 1, 1
	if _, err := client.AppsV1().Deployments(d.Namespace).Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "new-pod", Labels: d.Spec.Selector.MatchLabels, Annotations: map[string]string{"k3s-ops.io/environment-change": "previous-env-change"}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "no basic auth credentials private-registry-detail"}}}}}}
	pod, err = client.CoreV1().Pods(d.Namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.environmentImagePullFailure(ctx, d.Namespace, d.Spec.Selector, changeID); err != nil {
		t.Fatal("an earlier change interrupted the current one", err)
	}
	pod.Annotations["k3s-ops.io/environment-change"] = changeID
	if _, err := client.CoreV1().Pods(d.Namespace).Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	plan := environmentPlan{Namespace: d.Namespace, Kind: "deployment", Name: d.Name, Replicas: 1, template: d.Spec.Template, state: workloadEnvironment{UID: string(d.UID)}}
	err = s.waitEnvironmentRollout(ctx, plan)
	if err == nil || !strings.Contains(err.Error(), "imagePullSecrets") || !strings.Contains(err.Error(), pod.Name) || strings.Contains(err.Error(), "private-registry-detail") {
		t.Fatal("did not report the current Pod failure without raw registry details", err)
	}
}

func TestReleaseVerificationUnblocksAfterCurrentRevisionPullFailure(t *testing.T) {
	f := fixture(t)
	ctx := context.Background()
	before, err := f.s.runtimeSnapshot(ctx, "test-b", "app")
	if err != nil || !before.Ready {
		t.Fatal(before, err)
	}
	d, _ := f.kube.AppsV1().Deployments("test-b").Get(ctx, "app", metav1.GetOptions{})
	d.Annotations = map[string]string{"deployment.kubernetes.io/revision": "2"}
	d.Status.ReadyReplicas = 1
	if _, err := f.kube.AppsV1().Deployments(d.Namespace).Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	rs, _ := f.kube.AppsV1().ReplicaSets(d.Namespace).Get(ctx, "rs", metav1.GetOptions{})
	rs.Annotations = map[string]string{"deployment.kubernetes.io/revision": "1"}
	if _, err := f.kube.AppsV1().ReplicaSets(d.Namespace).Update(ctx, rs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod, _ := f.kube.CoreV1().Pods(d.Namespace).Get(ctx, "pod1", metav1.GetOptions{})
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "init", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "manifest unknown"}}}}
	if _, err := f.kube.CoreV1().Pods(d.Namespace).UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	base := releases.Record{ID: "release-with-pull-error", App: d.Name, Namespace: d.Namespace, Job: "TEAM/app", ExecutionJob: "TEAM/app", Mode: "deploy", Number: 7, CreatedAt: time.Now().UTC(), Before: []releases.Target{before}, Status: releases.Status{Phase: "building"}}
	if _, _, err := f.s.releases.Begin(base); err != nil {
		t.Fatal(err)
	}
	if next := f.s.resolveRelease(ctx, base); next.Status.Phase != "verifying" {
		t.Fatal("previous revision blocked this release", next.Status)
	}
	rs.Annotations["deployment.kubernetes.io/revision"] = "2"
	if _, err := f.kube.AppsV1().ReplicaSets(d.Namespace).Update(ctx, rs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.s.syncReleases(ctx)
	failed, _ := f.s.releases.Get(base.ID)
	if failed.Status.Phase != "failure" || failed.FinishedAt == nil || !strings.Contains(failed.Status.Detail, "镜像标签或摘要在仓库中不存在") {
		t.Fatal("pull failure did not close release verification", failed.Status)
	}
	base.ID = "retry-after-pull-error"
	if _, created, err := f.s.releases.Begin(base); err != nil || !created {
		t.Fatal("the failed verification prevented another release", err)
	}
}

func TestImagePullNetworkErrorRetainsNormalWait(t *testing.T) {
	pod := &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "failed to resolve reference: i/o timeout"}}}}}}
	if err := podImagePullFailure(pod); err != nil {
		t.Fatal("transient registry error should be retried by kubelet", err)
	}
}
