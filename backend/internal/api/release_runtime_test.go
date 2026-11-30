package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func initializedReleaseFixture(t *testing.T) *rollbackFixture {
	t.Helper()
	f := fixture(t)
	d, _ := f.kube.AppsV1().Deployments("test-b").Get(context.Background(), "app", metav1.GetOptions{})
	d.Labels = map[string]string{"app.kubernetes.io/managed-by": "k3s-ops"}
	d.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "skywalking-agent", Image: "registry/agent:fixed"}}
	if _, err := f.kube.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pod1", "pod2"} {
		p, _ := f.kube.CoreV1().Pods("test-b").Get(context.Background(), name, metav1.GetOptions{})
		p.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "skywalking-agent", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}}
		if _, err := f.kube.CoreV1().Pods("test-b").UpdateStatus(context.Background(), p, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestRuntimeSnapshotSupportsInitializationWithoutOpeningRollback(t *testing.T) {
	f := initializedReleaseFixture(t)
	if _, err := f.s.snapshot(context.Background(), "test-b", "app"); err == nil {
		t.Fatal("rollback restriction was removed")
	}
	current, err := f.s.runtimeSnapshot(context.Background(), "test-b", "app")
	if err != nil || !current.Ready || current.Digest != oldDigest {
		t.Fatal(current, err)
	}
	for _, state := range []corev1.ContainerState{{}, {Running: &corev1.ContainerStateRunning{}}, {Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}} {
		p, _ := f.kube.CoreV1().Pods("test-b").Get(context.Background(), "pod1", metav1.GetOptions{})
		p.Status.InitContainerStatuses[0].State = state
		f.kube.CoreV1().Pods("test-b").UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
		current, err = f.s.runtimeSnapshot(context.Background(), "test-b", "app")
		if err != nil || current.Ready {
			t.Fatal("uninitialized owned Pod counted as ready", current, err)
		}
	}
}

func TestLegacyInitVerificationRequiresExactBuildArtifact(t *testing.T) {
	for _, scenario := range []string{"valid", "valid-no-init", "first-deploy-no-init", "no-init-missing-artifact", "wrong-image", "wrong-repository", "wrong-build", "wrong-environment", "wrong-request", "missing-artifact", "build-only", "other-terminal"} {
		t.Run(scenario, func(t *testing.T) {
			f := initializedReleaseFixture(t)
			d, _ := f.kube.AppsV1().Deployments("test-b").Get(context.Background(), "app", metav1.GetOptions{})
			d.Spec.Template.Spec.Containers[0].Image = f.repo + "@" + newDigest
			if strings.Contains(scenario, "no-init") {
				d.Spec.Template.Spec.InitContainers = nil
			}
			f.kube.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
			for _, name := range []string{"pod1", "pod2"} {
				p, _ := f.kube.CoreV1().Pods("test-b").Get(context.Background(), name, metav1.GetOptions{})
				p.Status.ContainerStatuses[0].ImageID = f.repo + "@" + newDigest
				f.kube.CoreV1().Pods("test-b").UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
			}
			artifact := jenkins.ApplicationArtifact{Image: f.repo + "@" + newDigest, Repository: f.repo, Commit: strings.Repeat("c", 40), Branch: "main", ReleaseID: "jenkins-7-1793064193538", Tag: f.repo + ":b7-test-b-1793064193538-" + strings.Repeat("c", 12)}
			switch scenario {
			case "wrong-image":
				artifact.Image = f.repo + "@" + oldDigest
			case "wrong-repository":
				artifact.Repository = "other/app"
			case "wrong-build":
				artifact.Tag = strings.Replace(artifact.Tag, ":b7-", ":b8-", 1)
			case "wrong-environment":
				artifact.Tag = strings.Replace(artifact.Tag, "-test-b-", "-dev-", 1)
			case "wrong-request":
				artifact.ReleaseID = "unrelated-request"
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" {
					t.Error("verification attempted a Jenkins write")
					http.Error(w, "no writes", 500)
					return
				}
				if strings.Contains(req.URL.Path, "/artifact/") {
					if strings.Contains(scenario, "missing-artifact") {
						http.NotFound(w, req)
						return
					}
					json.NewEncoder(w).Encode(artifact)
					return
				}
				if strings.Contains(req.URL.Path, "/7/") {
					fmt.Fprint(w, `{"number":7,"building":false,"result":"SUCCESS"}`)
					return
				}
				fmt.Fprint(w, `{"inQueue":false,"lastBuild":{"number":7,"building":false,"result":"SUCCESS"}}`)
			}))
			defer upstream.Close()
			f.s.jenkins = jenkins.New(upstream.URL, "user", "token")
			past := time.Now().UTC().Add(-time.Hour)
			r := releases.Record{ID: "legacy-init-release", Mode: "deploy", Job: "TEAM/app", ExecutionJob: "TEAM/app", Number: 7, CreatedAt: past, FinishedAt: &past, VerifySince: &past, Before: []releases.Target{{Namespace: "test-b", Name: "app"}}, Status: releases.Status{Phase: "built", Detail: legacyUnsupportedVerification}}
			if scenario == "first-deploy-no-init" {
				r.Status.Phase, r.Status.Detail = "building", "Jenkins 正在执行"
				r.FinishedAt, r.VerifySince = nil, nil
			}
			if scenario == "build-only" {
				r.BuildOnly = true
			}
			if scenario == "other-terminal" {
				r.Status.Detail = "构建成功，但当前镜像无法归属本次发布"
			}
			if _, _, err := f.s.releases.Begin(r); err != nil {
				t.Fatal(err)
			}
			f.s.syncReleases(context.Background())
			after, _ := f.s.releases.Get(r.ID)
			if scenario != "valid" && scenario != "valid-no-init" && scenario != "first-deploy-no-init" {
				if after.Status.Phase == "success" {
					t.Fatal("unproven recovery accepted", after)
				}
				return
			}
			if after.Status.Phase != "success" || len(after.After) != 1 || after.After[0].Image != artifact.Image || !after.After[0].Ready || after.Before[0].UID != "" || after.FinishedAt == nil || !after.FinishedAt.After(past) {
				t.Fatal("missing runtime evidence or rewritten before snapshot", after)
			}
			failed := &jobstore.Job{ID: "original-failed-create", Type: "application-create", State: jobstore.StateFailedExecute, Namespace: "test-b", Target: "deployment/app", UpdatedAt: past, Params: map[string]any{"jenkinsJob": "TEAM/app"}}
			proof := f.s.verifiedApplicationDeployment(failed, []releases.Record{after})
			if proof == nil || proof.Image != artifact.Image || failed.State != jobstore.StateFailedExecute {
				t.Fatal("current runtime not recovered independently of failed history")
			}
		})
	}
}
