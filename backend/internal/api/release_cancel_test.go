package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

func TestCancelledReleaseCanRepublishWithoutWaitingForRolloutTimeout(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	s.releases, _ = releases.Open(filepath.Join(t.TempDir(), "releases.json"))
	stopped := false
	stopCalls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			if r.URL.Path != "/job/test-b/job/cyan-api/4/stop" {
				t.Errorf("wrong target %s", r.URL.Path)
			}
			stopCalls++
			stopped = true
			w.WriteHeader(302)
			return
		}
		result := ""
		if stopped {
			result = "ABORTED"
		}
		fmt.Fprintf(w, `{"number":4,"queueId":91,"building":%t,"result":%q}`, !stopped, result)
	}))
	defer up.Close()
	s.jenkins = jenkins.New(up.URL, "u", "t")
	r := releases.Record{ID: "cancel-test-release", Job: "test-b/cyan-api", ExecutionJob: "test-b/cyan-api", Mode: "deploy", Namespace: "test-b", Actor: "scoped", CreatedAt: time.Now(), Number: 4, QueueURL: "/queue/item/91/", Before: []releases.Target{{Namespace: "test-b", Name: "cyan-api"}}, Status: releases.Status{Phase: "building"}}
	s.releases.Begin(r)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/jenkins/releases/"+r.ID+"/cancel", "{}", 200)
	got, _ := s.releases.Get(r.ID)
	if got.Status.Phase != "aborted" || got.CancelRequestedAt == nil || got.FinishedAt == nil || stopCalls != 1 {
		t.Fatalf("not stopped: %+v calls=%d", got, stopCalls)
	}
	// A stale background poll must not resurrect an explicitly cancelled record.
	s.syncReleases(context.Background())
	got, _ = s.releases.Get(r.ID)
	if got.Status.Phase != "aborted" {
		t.Fatal("cancel overwritten")
	}
	r.ID = "new-release-after-cancel"
	if _, created, err := s.releases.Begin(r); err != nil || !created {
		t.Fatal("old 600s lock retained", err)
	}
}

func TestCancellationKeepsLockUntilJenkinsActuallyStopsAndResumesAfterRestart(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	path := filepath.Join(t.TempDir(), "releases.json")
	s.releases, _ = releases.Open(path)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, `{"number":4,"queueId":91,"building":true}`)
	}))
	defer up.Close()
	s.jenkins = jenkins.New(up.URL, "u", "t")
	r := releases.Record{ID: "cancel-still-building", Job: "test-b/cyan-api", ExecutionJob: "test-b/cyan-api", Mode: "deploy", Namespace: "test-b", Number: 4, QueueURL: "/queue/item/91/", Before: []releases.Target{{Namespace: "test-b", Name: "cyan-api"}}, Status: releases.Status{Phase: "building"}}
	s.releases.Begin(r)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/jenkins/releases/"+r.ID+"/cancel", "{}", 200)
	s.releases, _ = releases.Open(path)
	got, _ := s.releases.Get(r.ID)
	if got.Status.Phase != "cancelling" || !releases.Active(got) || !strings.Contains(got.Status.Detail, "403") {
		t.Fatal(got)
	}
	r.ID = "must-not-start-another"
	if _, _, err := s.releases.Begin(r); err == nil {
		t.Fatal("allowed overlap before stop confirmation")
	}
	// A different namespace or business must never be able to cancel by guessing an ID.
	r.ID = "foreign-business-release"
	r.Job = "test-b/gold-api"
	r.ExecutionJob = r.Job
	r.Before = []releases.Target{{Namespace: "test-b", Name: "gold-api"}}
	s.releases.Begin(r)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/jenkins/releases/"+r.ID+"/cancel", "{}", 403)
}

func TestApplicationCreateCancellationStopsJenkinsAndIgnoresLateVerification(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"number":4,"queueId":91,"building":false,"result":"SUCCESS"}`)
	}))
	defer up.Close()
	s.jenkins = jenkins.New(up.URL, "u", "t")
	j := &jobstore.Job{ID: "cancel-first-application", Type: "application-create", Namespace: "test-b", Target: "deployment/cyan-api", Params: map[string]any{"business": "cyan", "phase": "tracking", "jenkinsJob": "test-b/cyan-api", "queueUrl": "/queue/item/91/", "number": 4}, Stages: []jobstore.Stage{{Name: "Jenkins 发布"}, {Name: "运行验证"}}}
	s.jobs.Create(j)
	s.jobs.StartStage(j.ID, "运行验证")
	s.jobs.SetState(j.ID, jobstore.StateVerifying, "等待新副本")
	scopeCall(t, s.Router(), token, "POST", "/jobs/"+j.ID+"/cancel", "{}", 200)
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, "stale verification result")
	s.jobs.StartStage(j.ID, "运行验证")
	s.jobs.EndStage(j.ID, "运行验证", true, "", "late success")
	got, _ := s.jobs.Get(j.ID)
	if got.State != jobstore.StateCancelled || got.Stages[1].State != jobstore.StateCancelled {
		t.Fatalf("late verification overwrote cancellation: %+v", got)
	}
}

func TestReleaseCancellationRequiresWritePermissionEvenWithTaskAndJenkinsReadAccess(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	s.releases, _ = releases.Open(filepath.Join(t.TempDir(), "releases.json"))
	r := releases.Record{ID: "read-only-cancel-guard", Job: "test-b/cyan-api", ExecutionJob: "test-b/cyan-api", Mode: "deploy", Namespace: "test-b", Before: []releases.Target{{Namespace: "test-b", Name: "cyan-api"}}, Status: releases.Status{Phase: "building"}}
	s.releases.Begin(r)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读发布记录", Permissions: []string{"page.operations", "jenkins.read"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/jenkins/releases/"+r.ID+"/cancel", "{}", 403)
	got, _ := s.releases.Get(r.ID)
	if got.CancelRequestedAt != nil {
		t.Fatal("read permission allowed cancellation")
	}
}
