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

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func manualResourceFixture(t *testing.T) (*Server, string, *fake.Clientset, *configurationFixtureState) {
	t.Helper()
	s, token, client := environmentFixture(t)
	upstream := &configurationFixtureState{raw: `<flow-definition><definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition"><script>pipeline { agent any; stages { stage('publish') { steps { echo 'private-handwritten-script' } } } }</script><sandbox>true</sandbox></definition></flow-definition>`}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.mu.Lock()
		defer upstream.mu.Unlock()
		if r.Method != "GET" {
			upstream.posts++
			t.Error("manual resource change attempted Jenkins mutation", r.Method, r.URL.Path)
			http.Error(w, "unexpected mutation", 500)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/config.xml") {
			fmt.Fprint(w, upstream.raw)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/api/json") {
			fmt.Fprintf(w, `{"inQueue":%t,"lastBuild":null}`, upstream.active)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	s.jenkins = jenkins.New(server.URL, "test", "test")
	if err := s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-new-api", BusinessGroup: "cyan", JenkinsJob: "CYAN/TEST-B-CYAN-NEW-API-BE-K8S"}); err != nil {
		t.Fatal(err)
	}
	return s, token, client, upstream
}
func TestManualPipelineResourcePlanIsEditableAndKeepsAccurateAssociation(t *testing.T) {
	s, token, _, upstream := manualResourceFixture(t)
	text := scopeCall(t, s.Router(), token, "GET", resourcesPath, "", 200)
	var response struct{ Data workloadResources }
	json.Unmarshal([]byte(text), &response)
	state := response.Data
	if !state.Editable || state.Managed || state.Job == "" || state.SyncWarning == "" || strings.Contains(text, "private-handwritten-script") {
		t.Fatal(text)
	}
	req := resourceFixtureInput(t, s, token)
	p, code, err := s.planWorkloadResources(context.Background(), "admin", "test-b", "deployment", "cyan-new-api", req)
	if err != nil || code != 200 || p.Managed || p.next != "" || p.Job != state.Job || !strings.Contains(strings.Join(p.Warnings, " "), state.SyncWarning) {
		t.Fatal(p.Warnings, code, err)
	}
	if p.state.rawPipeline != upstream.raw {
		t.Fatal("manual pipeline snapshot missing")
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.posts != 0 {
		t.Fatal("preview modified Jenkins")
	}
}
func TestManualPipelineResourceSubmitChangesOnlyRuntimeResources(t *testing.T) {
	s, token, client, upstream := manualResourceFixture(t)
	req := resourceFixtureInput(t, s, token)
	var plan struct{ Data environmentPlan }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 200)), &plan)
	req.Fingerprint = plan.Data.Fingerprint
	upstream.mu.Lock()
	original := upstream.raw
	upstream.mu.Unlock()
	path := strings.TrimSuffix(resourcesPath, "resources") + "resource-changes"
	scopeCall(t, s.Router(), token, "POST", path, environmentJSON(req), 200)
	var job *jobstore.Job
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job, _ = s.jobs.Get(req.RequestID)
		if job != nil && job.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job == nil || job.State != jobstore.StateSucceeded {
		t.Fatal(job)
	}
	workload, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	container := workload.Spec.Template.Spec.Containers[0]
	if container.Resources.Limits.Memory().String() != "2Gi" || len(container.EnvFrom) != 2 || container.Env[1].Value != "legacy-plain-secret" || *workload.Spec.Replicas != 1 {
		t.Fatal("runtime edit changed unrelated settings")
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.raw != original || upstream.posts != 0 || upstream.builds != 0 {
		t.Fatal("manual pipeline was modified or triggered")
	}
}
func TestManualPipelineResourceEditingRetainsPermissionAndFrozenGuards(t *testing.T) {
	s, token, _, _ := manualResourceFixture(t)
	req := resourceFixtureInput(t, s, token)
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "resource reader", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false)
	limited, _, _ := s.auth.Login("limited", "Test-password-123")
	var state struct{ Data workloadResources }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), limited, "GET", resourcesPath, "", 200)), &state)
	if state.Data.Editable || state.Data.Reason == "" {
		t.Fatal("manual fallback bypassed permissions")
	}
	scopeCall(t, s.Router(), limited, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 403)
	s.reg.SetState("test", "frozen")
	scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 403)
}
func TestManualPipelineResourcePlansRejectBusyAndStalePipeline(t *testing.T) {
	for _, mode := range []string{"busy", "stale"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client, upstream := manualResourceFixture(t)
			req := resourceFixtureInput(t, s, token)
			upstream.mu.Lock()
			if mode == "busy" {
				upstream.active = true
			} else {
				upstream.raw += "\n<!-- changed -->"
			}
			upstream.mu.Unlock()
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 409)
			for _, action := range client.Actions() {
				if action.GetVerb() != "get" && action.GetVerb() != "list" {
					t.Fatal("stale/busy preview attempted runtime write", action)
				}
			}
		})
	}
}
func TestBrokenManagedPipelineDoesNotUseManualResourceFallback(t *testing.T) {
	s, token, client, _ := manualResourceFixture(t)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	d.Labels["app.kubernetes.io/managed-by"] = "k3s-ops"
	d.Labels["k3s-ops.io/deployment-id"] = "managed-existing"
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	var state struct{ Data workloadResources }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", resourcesPath, "", 200)), &state)
	if state.Data.Editable || state.Data.SyncWarning != "" || !strings.Contains(state.Data.Reason, "平台发布模板") {
		t.Fatal(state.Data)
	}
}
func TestManualPipelineChangeBeforeExecutionDoesNotPatchResources(t *testing.T) {
	s, token, client, upstream := manualResourceFixture(t)
	req := resourceFixtureInput(t, s, token)
	p, code, err := s.planWorkloadResources(context.Background(), "admin", "test-b", "deployment", "cyan-new-api", req)
	if code != 200 || err != nil {
		t.Fatal(code, err)
	}
	upstream.mu.Lock()
	upstream.raw += "\n<!-- concurrent update -->"
	upstream.mu.Unlock()
	client.ClearActions()
	job := &jobstore.Job{ID: req.RequestID, Actor: "admin", Type: "application-resources", Namespace: "test-b", Target: "deployment/cyan-new-api", Stages: []jobstore.Stage{{Name: "检查当前配置"}, {Name: "保存发布配置"}, {Name: "更新并重启"}, {Name: "等待实例就绪"}}}
	if err := s.jobs.Create(job); err != nil {
		t.Fatal(err)
	}
	s.deployment.running[job.ID] = true
	s.runWorkloadEnvironment(job, p)
	actual, _ := s.jobs.Get(job.ID)
	if actual.State != jobstore.StateFailedPreflight {
		t.Fatal(actual)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "patch" || action.GetVerb() == "update" || action.GetVerb() == "create" {
			t.Fatal("pipeline race reached mutation", action)
		}
	}
}
