package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type removalPipelineFixtureState struct {
	mu                sync.Mutex
	raw               string
	exists, denied    bool
	deletes, disables int
}

func pipelineRemovalFixture(t *testing.T) (*Server, string, *fake.Clientset, *removalPipelineFixtureState, string) {
	t.Helper()
	s, token, client := managementFixture(t)
	spec := newApplicationSpec()
	p, err := appdeploy.Render(spec, appdeploy.Target{Kubeconfig: "/private/credential", NamespaceCAUID: "namespace-ca-uid"})
	if err != nil {
		t.Fatal(err)
	}
	up := &removalPipelineFixtureState{raw: appdeploy.ConfigXML(p), exists: true}
	job := appdeploy.JobPath(spec)
	entry := s.cat.Lookup(spec.Namespace, spec.Kind, spec.Name)
	entry.JenkinsJob = job
	if err := s.cat.Upsert(entry); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.mu.Lock()
		defer up.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/config.xml"):
			if !up.exists {
				http.NotFound(w, r)
				return
			}
			if r.Method == "POST" {
				data, _ := io.ReadAll(r.Body)
				up.raw = string(data)
				up.disables++
			}
			fmt.Fprint(w, up.raw)
		case strings.HasSuffix(r.URL.Path, "/api/json"):
			fmt.Fprint(w, `{"inQueue":false,"lastBuild":null}`)
		case strings.HasSuffix(r.URL.Path, "/doDelete") && r.Method == "POST":
			up.deletes++
			if disabled, _ := appdeploy.PipelineDisabled(up.raw); !disabled {
				t.Error("pipeline was not disabled before deletion")
			}
			if up.denied {
				w.WriteHeader(403)
				return
			}
			up.exists = false
			w.WriteHeader(302)
		default:
			t.Errorf("unexpected Jenkins mutation or endpoint: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	s.jenkins = jenkins.New(server.URL, "user", "token")
	return s, token, client, up, job
}

func TestApplicationDeletionCleansOwnedPipelineAndHidesDeletedApplication(t *testing.T) {
	s, token, client, up, job := pipelineRemovalFixture(t)
	old := &jobstore.Job{ID: "owned-application-create-123", Type: "application-create", Actor: "limited", Namespace: "test-b", Target: "deployment/cyan-new-api", Params: map[string]any{"business": "cyan", "jenkinsJob": job}}
	s.jobs.Create(old)
	s.jobs.SetState(old.ID, jobstore.StateSucceeded, "")
	p := managementPlan(t, s, token)
	if p.Pipeline == nil || p.Pipeline.Action != "delete" || p.Pipeline.Job != job {
		t.Fatal("missing owned pipeline cleanup", p.Pipeline)
	}
	if strings.Contains(managementJSON(p), "private/credential") || strings.Contains(managementJSON(p), "workload.b64") {
		t.Fatal("private pipeline leaked into review")
	}
	up.mu.Lock()
	writes := up.disables + up.deletes
	up.mu.Unlock()
	if writes != 0 {
		t.Fatal("review modified Jenkins")
	}
	id := "owned-application-delete-123"
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
	waitApplicationWorker(t, s, id)
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j.State, j.Result)
	}
	up.mu.Lock()
	exists, disables, deletes := up.exists, up.disables, up.deletes
	up.mu.Unlock()
	if exists || disables != 1 || deletes != 1 {
		t.Fatal("pipeline lifecycle incorrect", exists, disables, deletes)
	}
	if s.cat.Lookup("test-b", "deployment", "cyan-new-api").JenkinsJob != "" {
		t.Fatal("catalog association remains")
	}
	if data, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "application-deletions", id, "jenkins-config.xml")); err != nil || !strings.Contains(string(data), "workload.b64") {
		t.Fatal("pipeline not backed up privately", err)
	}
	if info, err := os.Stat(filepath.Join(s.cfg.DataDir, "application-deletions", id, "jenkins-config.xml")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("backup permissions")
	}
	if strings.Contains(managementJSON(j), "workload.b64") {
		t.Fatal("script leaked into history")
	}
	if _, err := client.CoreV1().ConfigMaps("test-b").Get(context.Background(), "keep-config", metav1.GetOptions{}); err != nil {
		t.Fatal("existing config removed")
	}
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments", "", 200)
	if strings.Contains(body, "cyan-new-api") {
		t.Fatal("deleted creation record resurfaced")
	}
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
	up.mu.Lock()
	defer up.mu.Unlock()
	if up.deletes != 1 {
		t.Fatal("duplicate deletion")
	}
}

func TestApplicationDeletionRetainsSharedAndUnmanagedPipelines(t *testing.T) {
	for _, mode := range []string{"catalog-shared", "draft-shared", "external", "missing"} {
		t.Run(mode, func(t *testing.T) {
			s, token, _, up, job := pipelineRemovalFixture(t)
			switch mode {
			case "catalog-shared":
				s.cat.Upsert(catalog.Entry{Namespace: "test-a", Kind: "deployment", Name: "cyan-other", BusinessGroup: "cyan", JenkinsJob: job})
			case "draft-shared":
				s.jobs.Create(&jobstore.Job{ID: "other-application-draft-123", Type: "application-create", Namespace: "test-b", Target: "deployment/cyan-other", Params: map[string]any{"jenkinsJob": job}})
				s.jobs.SetState("other-application-draft-123", jobstore.StateFailedExecute, "")
			case "external":
				up.mu.Lock()
				up.raw = strings.Replace(up.raw, "由 K3s Ops 部署向导生成", "external job", 1)
				up.mu.Unlock()
			case "missing":
				up.mu.Lock()
				up.exists = false
				up.mu.Unlock()
			}
			p := managementPlan(t, s, token)
			want := "retain"
			if mode == "missing" {
				want = "absent"
			}
			if p.Pipeline == nil || p.Pipeline.Action != want {
				t.Fatal(p.Pipeline)
			}
			id := "retained-application-delete-" + mode
			scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
			waitApplicationWorker(t, s, id)
			j, _ := s.jobs.Get(id)
			if j.State != jobstore.StateSucceeded {
				t.Fatal(j.Result)
			}
			up.mu.Lock()
			defer up.mu.Unlock()
			if up.deletes != 0 || up.disables != 0 {
				t.Fatal("touched retained job")
			}
		})
	}
}

func TestApplicationDeletionRejectsChangedPipelineAndRetriesPermissionFailure(t *testing.T) {
	s, token, client, up, _ := pipelineRemovalFixture(t)
	p := managementPlan(t, s, token)
	up.mu.Lock()
	up.raw += "\n"
	up.mu.Unlock()
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, "stale-pipeline-deletion-123"), 409)
	assertNoRemoval(t, client)
	p = managementPlan(t, s, token)
	up.mu.Lock()
	up.denied = true
	up.mu.Unlock()
	id := "permission-pipeline-deletion-123"
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
	waitApplicationWorker(t, s, id)
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StatePartial || !strings.Contains(j.Result, "Item/Delete") {
		t.Fatal(j.State, j.Result)
	}
	if s.cat.Lookup("test-b", "deployment", "cyan-new-api").JenkinsJob == "" {
		t.Fatal("lost retryable application association")
	}
	if _, err := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatal("resource not removed", err)
	}
	up.mu.Lock()
	up.denied = false
	up.mu.Unlock()
	p = managementPlan(t, s, token)
	id = "permission-pipeline-deletion-retry-123"
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
	waitApplicationWorker(t, s, id)
	j, _ = s.jobs.Get(id)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j.State, j.Result)
	}
}
