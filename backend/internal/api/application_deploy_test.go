package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func newApplicationSpec() appdeploy.Spec {
	return appdeploy.Spec{Name: "cyan-new-api", Business: "cyan", Environment: "test", Namespace: "test-b", Kind: "deployment", Image: "registry.test/cyan/api:v1-test-b", Replicas: 1, Port: 8080, Service: true, CPURequest: "100m", CPULimit: "500m", MemoryRequest: "64Mi", MemoryLimit: "128Mi", Reason: "新增业务接口", Env: []appdeploy.Env{{Name: "APP_ENV", Source: "value", Value: "test-b"}}}
}
func deploymentFixture(t *testing.T) (*Server, string, *int) {
	t.Helper()
	t.Setenv("K3SOPS_APPDEPLOY_PROFILES", `{"test-b":"/kube/config"}`)
	s, token := scopeFixture(t)
	root := t.TempDir()
	s.jobs, _ = jobstore.Open(filepath.Join(root, "jobs.jsonl"))
	s.audit, _ = audit.Open(filepath.Join(root, "audit.jsonl"))
	t.Cleanup(func() { s.jobs.Close(); s.audit.Close() })
	s.deployment = &deploymentRuntime{ctx: context.Background(), running: map[string]bool{}}
	s.clientset = fake.NewSimpleClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kube-root-ca.crt", Namespace: "test-b", UID: "namespace-ca-uid"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test-b", UID: "namespace-uid"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test-a", UID: "namespace-a-uid"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: "cluster-uid"}})
	var mu sync.Mutex
	configs := map[string]string{}
	created := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/pipeline-model-converter/validate":
			fmt.Fprint(w, "Jenkinsfile successfully validated.")
		case r.URL.Path == "/job/COURSEAPP/config.xml":
			fmt.Fprint(w, "<com.cloudbees.hudson.plugins.folder.Folder/>")
		case strings.HasSuffix(r.URL.Path, "/createView"):
			b, _ := io.ReadAll(r.Body)
			configs["view:"+r.URL.Query().Get("name")] = string(b)
		case strings.Contains(r.URL.Path, "/view/") && strings.HasSuffix(r.URL.Path, "/config.xml"):
			name := strings.Split(strings.TrimSuffix(r.URL.Path, "/config.xml"), "/view/")[1]
			if v, ok := configs["view:"+name]; ok {
				fmt.Fprint(w, v)
			} else {
				http.NotFound(w, r)
			}
		case strings.Contains(r.URL.Path, "/view/") && strings.HasSuffix(r.URL.Path, "/api/json"):
			names := []map[string]string{}
			for name := range configs {
				if !strings.HasPrefix(name, "view:") {
					names = append(names, map[string]string{"name": name})
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"jobs": names})
		case strings.HasSuffix(r.URL.Path, "config.xml"):
			name := strings.Split(r.URL.Path, "/job/")[2]
			name = strings.TrimSuffix(name, "/config.xml")
			if v, ok := configs[name]; ok {
				fmt.Fprint(w, v)
			} else {
				http.NotFound(w, r)
			}
		case r.URL.Path == "/job/COURSEAPP/createItem":
			b, _ := io.ReadAll(r.Body)
			configs[r.URL.Query().Get("name")] = string(b)
			created++
			w.WriteHeader(200)
		case strings.HasSuffix(r.URL.Path, "/buildWithParameters"):
			w.Header().Set("Location", "/queue/item/11/")
			w.WriteHeader(201)
		case r.URL.Path == "/queue/item/11/api/json":
			fmt.Fprint(w, `{"executable":{"number":1}}`)
		case strings.HasSuffix(r.URL.Path, "/1/api/json"):
			fmt.Fprint(w, `{"number":1,"building":false,"result":"SUCCESS"}`)
		case strings.HasSuffix(r.URL.Path, "/api/json") && r.URL.Query().Get("tree") == "inQueue,lastBuild[number,building,result]":
			fmt.Fprint(w, `{"inQueue":false,"lastBuild":{"number":1,"building":false,"result":"FAILURE"}}`)
		default:
			t.Errorf("unexpected Jenkins call %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s.jenkins = jenkins.New(upstream.URL, "user", "token")
	return s, token, &created
}
func applicationPlan(t *testing.T, s *Server, token string, spec appdeploy.Spec) appdeploy.Plan {
	t.Helper()
	b, _ := json.Marshal(spec)
	body := scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(b), 200)
	var result struct{ Data appdeploy.Plan }
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Data.Allowed {
		t.Fatal(body)
	}
	return result.Data
}
func waitApplicationWorker(t *testing.T, s *Server, id string) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		s.deployment.mu.Lock()
		busy := s.deployment.running[id]
		s.deployment.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("worker did not finish")
}
func TestApplicationDraftCreatesPipelineOnlyAndIsIdempotent(t *testing.T) {
	s, token, created := deploymentFixture(t)
	spec := newApplicationSpec()
	p := applicationPlan(t, s, token, spec)
	r := s.Router()
	q := deploymentSubmit{Spec: spec, Fingerprint: p.Fingerprint, RequestID: "app-create-unique-123", Publish: false}
	b, _ := json.Marshal(q)
	scopeCall(t, r, token, "POST", "/clusters/test/application-deployments", string(b), 200)
	waitApplicationWorker(t, s, q.RequestID)
	j, _ := s.jobs.Get(q.RequestID)
	if j.State != jobstore.StateSucceeded || *created != 1 {
		t.Fatalf("%+v, posts %d", j, *created)
	}
	if len(j.Params) > 20 || j.Params["env"] != nil || j.Params["manifest"] != nil {
		t.Fatal("configuration contents persisted in public job metadata")
	}
	if e := s.cat.Lookup(spec.Namespace, spec.Kind, spec.Name); e.BusinessGroup != "cyan" || e.JenkinsJob != p.Job {
		t.Fatal(e)
	}
	scopeCall(t, r, token, "POST", "/clusters/test/application-deployments", string(b), 200)
	if *created != 1 {
		t.Fatal("retry created another Jenkins job")
	}
	if ds, _ := s.clientset.AppsV1().Deployments("test-b").List(context.Background(), metav1.ListOptions{}); len(ds.Items) != 0 {
		t.Fatal("draft created cluster resources")
	}
	scopeCall(t, r, token, "GET", "/jobs/"+q.RequestID, "", 200)
	role := auth.RoleDefinition{ID: "limited", Name: "只创建应用", Permissions: []string{"page.applications", "applications.create", "jenkins.read", "jenkins.trigger"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, token, "GET", "/jobs/"+q.RequestID, "", 200)
	if err := s.auth.PutUser("admin", auth.User{Username: "other-creator", Role: "limited"}, "Other-creator-password", true); err != nil {
		t.Fatal(err)
	}
	other, _, err := s.auth.Login("other-creator", "Other-creator-password")
	if err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, other, "GET", "/jobs/"+q.RequestID, "", 403)

}
func TestApplicationCreationChecksScopeAndStalePreviewBeforeAnyWrite(t *testing.T) {
	s, token, created := deploymentFixture(t)
	spec := newApplicationSpec()
	p := applicationPlan(t, s, token, spec)
	r := s.Router()
	for _, alter := range []func(*appdeploy.Spec){func(v *appdeploy.Spec) { v.Business = "gold" }, func(v *appdeploy.Spec) { v.Namespace = "test-a" }} {
		q := spec
		alter(&q)
		b, _ := json.Marshal(q)
		scopeCall(t, r, token, "POST", "/clusters/test/application-deployments/plans", string(b), 403)
	}
	changed := spec
	changed.Replicas = 2
	b, _ := json.Marshal(deploymentSubmit{Spec: changed, Fingerprint: p.Fingerprint, RequestID: "app-stale-preview-123", Publish: true})
	scopeCall(t, r, token, "POST", "/clusters/test/application-deployments", string(b), 409)
	if *created != 0 {
		t.Fatal("invalid request mutated Jenkins")
	}
	// Existing names are never replaced, including resources outside the caller's business.
	s.clientset.AppsV1().Deployments("test-b").Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: "test-b"}}, metav1.CreateOptions{})
	raw, _ := json.Marshal(spec)
	scopeCall(t, r, token, "POST", "/clusters/test/application-deployments/plans", string(raw), 409)
	role := auth.RoleDefinition{ID: "limited", Name: "只读", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/application-deployments/options", "", 403)
}
func TestJenkinsSuccessStillRequiresObservedWorkload(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	spec := newApplicationSpec()
	p := applicationPlan(t, s, token, spec)
	q := deploymentSubmit{Spec: spec, Fingerprint: p.Fingerprint, RequestID: "app-live-verification-123", Publish: true}
	b, _ := json.Marshal(q)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments", string(b), 200)
	waitApplicationWorker(t, s, q.RequestID)
	j, _ := s.jobs.Get(q.RequestID)
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(q.RequestID)
	if j.State != jobstore.StateVerifying {
		t.Fatalf("Jenkins SUCCESS wrongly counted as ready: %+v", j)
	}
	one := int32(1)
	s.clientset.AppsV1().Deployments(spec.Namespace).Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: spec.Namespace, Generation: 1, Labels: map[string]string{"app.kubernetes.io/managed-by": "k3s-ops", "k3s-ops.io/business": "cyan"}}, Spec: appsv1.DeploymentSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: spec.Name, Image: spec.Image}}}}}, Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}}, metav1.CreateOptions{})
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(q.RequestID)
	if j.State != jobstore.StateVerifying {
		t.Fatal("ready workload without Service counted as success")
	}
	for _, r := range appdeploy.NetworkResources(spec) {
		var v corev1.Service
		json.Unmarshal(r.JSON, &v)
		s.clientset.CoreV1().Services(spec.Namespace).Create(context.Background(), &v, metav1.CreateOptions{})
	}
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(q.RequestID)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j)
	}
}
