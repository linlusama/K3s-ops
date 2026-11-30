package api

import (
	"context"
	"encoding/json"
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
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestExistingUnlabelledRoutesCanBeEditedWithoutTakingForeignBusiness(t *testing.T) {
	s, token, admin := gatewayFixture(t)
	r := gatewayNewRequest()
	p := gatewayPreview(t, s, token, r)
	gatewaySubmit(t, s, token, r, p, "existing-create-fixture-1", 200)
	ctx := context.Background()
	client := s.clientset.NetworkingV1().Ingresses("test-b")
	old, _ := client.Get(ctx, r.Spec.Name, metav1.GetOptions{})
	old.Labels = nil
	old.Annotations = map[string]string{"kubernetes.io/ingress.class": "traefik", "example.org/keep": "unchanged"}
	old, _ = client.Update(ctx, old, metav1.UpdateOptions{})
	r.Action = "update"
	r.Spec.UID = string(old.UID)
	r.Spec.Version = old.ResourceVersion
	r.Spec.Host = "existing.dev.example.com"
	r.Spec.Paths[0].Port = "http"
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	var result struct{ Data gatewayOptions }
	_ = json.Unmarshal([]byte(body), &result)
	if len(result.Data.Routes) != 1 || !result.Data.Routes[0].Editable || result.Data.Routes[0].Deletable {
		t.Fatal("existing route still read-only or deletion broadened", body)
	}
	if !strings.Contains(body, `"http"`) {
		t.Fatal("named Service port missing")
	}
	p = gatewayPreview(t, s, token, r)
	gatewaySubmit(t, s, token, r, p, "existing-edit-route-1", 200)
	updated, _ := client.Get(ctx, r.Spec.Name, metav1.GetOptions{})
	if updated.Spec.Rules[0].Host != r.Spec.Host || updated.Annotations["example.org/keep"] != "unchanged" || updated.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Port.Name != "http" {
		t.Fatal("existing configuration not preserved")
	}
	// Even an administrator cannot change the declared business of an existing
	// unlabelled Gold route by replacing its backend with a Cyan Service.
	foreign := updated.DeepCopy()
	foreign.Name = "gold-legacy"
	foreign.UID = ""
	foreign.ResourceVersion = ""
	foreign.Labels = nil
	foreign.Spec.Rules[0].Host = "gold.dev.example.com"
	foreign.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name = "gold-api"
	foreign, _ = client.Create(ctx, foreign, metav1.CreateOptions{})
	r.Spec.Name = foreign.Name
	r.Spec.UID = string(foreign.UID)
	r.Spec.Version = foreign.ResourceVersion
	b, _ := json.Marshal(r)
	for _, identity := range []string{token, admin} {
		scopeCall(t, s.Router(), identity, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	}
}

type gatewayPipelineFixture struct {
	mu            sync.Mutex
	config        string
	posts, builds int
	busy, reject  bool
}

func managedGatewayFixture(t *testing.T) (*Server, string, gatewayRequest, appdeploy.Spec, *gatewayPipelineFixture) {
	s, token, _ := gatewayFixture(t)
	s.cfg.DataDir = t.TempDir()
	spec := newApplicationSpec()
	spec.Name = "cyan-api"
	spec.Exposure = "ingress"
	spec.IngressClass = "traefik"
	spec.IngressHost = "cyan.dev.example.com"
	p, err := appdeploy.Render(spec, appdeploy.Target{Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	raw := appdeploy.ConfigXML(p)
	state := &gatewayPipelineFixture{config: raw}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		switch {
		case r.URL.Path == "/pipeline-model-converter/validate":
			fmt.Fprint(w, "Jenkinsfile successfully validated.")
		case strings.HasSuffix(r.URL.Path, "/config.xml"):
			if r.Method == "POST" {
				state.posts++
				if state.reject {
					w.WriteHeader(403)
					return
				}
				body, _ := io.ReadAll(r.Body)
				state.config = string(body)
			}
			fmt.Fprint(w, state.config)
		case strings.HasSuffix(r.URL.Path, "/api/json"):
			fmt.Fprintf(w, `{"inQueue":%t,"lastBuild":null}`, state.busy)
		default:
			state.builds++
			t.Error("route edit must not trigger a build", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s.jenkins = jenkins.New(upstream.URL, "user", "token")
	if err := s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: spec.Name, BusinessGroup: "cyan", JenkinsJob: p.Job}); err != nil {
		t.Fatal(err)
	}
	manifest, err := appdeploy.ReadManagedIngress(raw, spec)
	if err != nil {
		t.Fatal(err)
	}
	var ingress netv1.Ingress
	_ = json.Unmarshal(manifest, &ingress)
	ingress.Annotations = map[string]string{"example.org/keep": "preserve", "kubectl.kubernetes.io/last-applied-configuration": "old snapshot"}
	old, err := s.clientset.NetworkingV1().Ingresses("test-b").Create(context.Background(), &ingress, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := gatewayNewRequest()
	r.Action = "update"
	r.Spec.Name = old.Name
	r.Spec.Host = "edited.dev.example.com"
	r.Spec.UID = string(old.UID)
	r.Spec.Version = old.ResourceVersion
	return s, token, r, spec, state
}

func TestManagedGatewayEditSyncsOnlyIngressAndDoesNotRestartApplication(t *testing.T) {
	s, token, r, spec, state := managedGatewayFixture(t)
	before, _ := s.clientset.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-api", metav1.GetOptions{})
	state.mu.Lock()
	original := state.config
	state.mu.Unlock()
	p := gatewayPreview(t, s, token, r)
	if p.JenkinsJob == "" {
		t.Fatal("pipeline sync not shown in preview")
	}
	gatewaySubmit(t, s, token, r, p, "managed-gateway-update-1", 200)
	gatewaySubmit(t, s, token, r, p, "managed-gateway-update-1", 200)
	state.mu.Lock()
	current, posts, builds := state.config, state.posts, state.builds
	state.mu.Unlock()
	if posts != 1 || builds != 0 {
		t.Fatal("duplicate sync or unexpected build", posts, builds)
	}
	manifest, err := appdeploy.ReadManagedIngress(current, spec)
	if err != nil {
		t.Fatal(err)
	}
	var ingress netv1.Ingress
	_ = json.Unmarshal(manifest, &ingress)
	if ingress.Spec.Rules[0].Host != r.Spec.Host || ingress.Annotations["example.org/keep"] != "preserve" || ingress.Annotations["kubectl.kubernetes.io/last-applied-configuration"] != "" {
		t.Fatal("wrong pipeline ingress template")
	}
	oldWorkload, _ := appdeploy.ReadManagedManifest(original, spec)
	newWorkload, _ := appdeploy.ReadManagedManifest(current, spec)
	if string(oldWorkload) != string(newWorkload) {
		t.Fatal("workload/Nacos configuration altered")
	}
	after, _ := s.clientset.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-api", metav1.GetOptions{})
	if gatewayHash(before) != gatewayHash(after) {
		t.Fatal("route edit restarted application")
	}
	job, _ := s.jobs.Get("ingress-managed-gateway-update-1")
	if job.State != jobstore.StateSucceeded || len(job.Stages) != 3 {
		t.Fatal(job.State, job.Result)
	}
	backup := filepath.Join(s.cfg.DataDir, "gateway-route-backups", job.ID+".xml")
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private backup missing", err)
	}
	if b, _ := json.Marshal(job); strings.Contains(string(b), "workload.b64") || strings.Contains(string(b), "<flow-definition") {
		t.Fatal("task exposed pipeline content")
	}
}

func TestManagedGatewayDetectsPipelineDriftAndBusyJobs(t *testing.T) {
	s, token, r, _, state := managedGatewayFixture(t)
	p := gatewayPreview(t, s, token, r)
	state.mu.Lock()
	state.config += "<!--concurrent-edit-->"
	state.mu.Unlock()
	gatewaySubmit(t, s, token, r, p, "managed-stale-pipeline-1", 409)
	if len(s.jobs.List(100)) != 0 {
		t.Fatal("stale pipeline created task")
	}
	state.mu.Lock()
	state.busy = true
	state.mu.Unlock()
	b, _ := json.Marshal(r)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 409)
}

func TestManagedGatewayRequiresPipelinePermissionAndDoesNotWriteOnSyncRejection(t *testing.T) {
	s, token, r, _, state := managedGatewayFixture(t)
	p := gatewayPreview(t, s, token, r)
	state.mu.Lock()
	original := state.config
	state.reject = true
	state.mu.Unlock()
	gatewaySubmit(t, s, token, r, p, "managed-rejected-sync-1", 200)
	job, _ := s.jobs.Get("ingress-managed-rejected-sync-1")
	if job.State != jobstore.StatePartial {
		t.Fatal("uncertain sync falsely succeeded", job.State)
	}
	state.mu.Lock()
	if state.config != original || state.builds != 0 {
		t.Fatal("unexpected pipeline mutation or build")
	}
	state.mu.Unlock()
	live, _ := s.clientset.NetworkingV1().Ingresses("test-b").Get(context.Background(), r.Spec.Name, metav1.GetOptions{})
	if live.Spec.Rules[0].Host == r.Spec.Host {
		t.Fatal("route changed after rejected pipeline sync")
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "仅路由编辑", Permissions: []string{"page.ingresses", "ingress.write"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	scopeCall(t, s.Router(), token, "POST", "/namespaces/test-b/gateway-route-plans", string(b), 403)
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/gateway-routes", "", 200)
	var response struct{ Data gatewayOptions }
	_ = json.Unmarshal([]byte(body), &response)
	if len(response.Data.Routes) != 1 || response.Data.Routes[0].Editable {
		t.Fatal("missing pipeline permission did not disable editing")
	}
}

func TestManagedGatewayRejectedWriteRestoresPipelineWithoutOverwritingConcurrentChanges(t *testing.T) {
	for _, concurrent := range []bool{false, true} {
		t.Run(fmt.Sprint(concurrent), func(t *testing.T) {
			s, token, r, _, state := managedGatewayFixture(t)
			state.mu.Lock()
			original := state.config
			state.mu.Unlock()
			p := gatewayPreview(t, s, token, r)
			s.clientset.(*fake.Clientset).PrependReactor("update", "ingresses", func(action ktesting.Action) (bool, runtime.Object, error) {
				call := action.(ktesting.UpdateActionImpl)
				if len(call.GetUpdateOptions().DryRun) > 0 {
					return false, nil, nil
				}
				if concurrent {
					state.mu.Lock()
					state.config += "<!--someone-else-edited-->"
					state.mu.Unlock()
				}
				return true, nil, apierrors.NewConflict(schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, r.Spec.Name, nil)
			})
			gatewaySubmit(t, s, token, r, p, "managed-rejected-write-1", 200)
			job, _ := s.jobs.Get("ingress-managed-rejected-write-1")
			state.mu.Lock()
			current := state.config
			state.mu.Unlock()
			if !concurrent {
				if job.State != jobstore.StateFailedExecute || !strings.Contains(job.Result, "已回退") || current != original {
					t.Fatal("failed to restore", job.State, job.Result)
				}
			} else {
				if job.State != jobstore.StatePartial || !strings.Contains(current, "someone-else-edited") {
					t.Fatal("overwrote concurrent pipeline change")
				}
			}
			live, _ := s.clientset.NetworkingV1().Ingresses("test-b").Get(context.Background(), r.Spec.Name, metav1.GetOptions{})
			if live.Spec.Rules[0].Host == r.Spec.Host {
				t.Fatal("rejected route changed")
			}
		})
	}
}
