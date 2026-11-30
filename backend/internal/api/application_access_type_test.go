package api

import (
	"context"
	"encoding/json"
	"fmt"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	appslisters "k8s.io/client-go/listers/apps/v1"
	"k8s.io/client-go/tools/cache"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAuthorizationApplicationTypesDoNotTrustDisplayNames(t *testing.T) {
	for _, tc := range []struct {
		name, job, label, image, command string
		env                              []corev1.EnvVar
		want                             string
	}{
		{"declared frontend", "job-BE-K8S", "frontend", "registry/app", "java -jar app.jar", nil, "frontend"},
		{"shop-app-web", "job-FE-K8S", "", "registry/app", "java -jar app.jar", nil, "backend"},
		{"plain-web", "", "", "registry/app", "", nil, "unknown"},
		{"frontend job", "TEAM/TEST-B-APP-FE-K8S", "", "registry/pc-web", "", nil, "frontend"},
		{"backend job", "TEAM/TEST-B-APP-BE-K8S", "", "nginx:alpine", "", nil, "backend"},
		{"declared backend", "job-FE-K8S", "backend", "nginx", "", nil, "backend"},
		{"spring web", "job-FE-K8S", "", "registry/custom", "", []corev1.EnvVar{{Name: "SPRING_PROFILES_ACTIVE", Value: "test"}}, "backend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: tc.image, Command: []string{tc.command}, Env: tc.env}}}}
			if tc.label != "" {
				template.Labels["k3s-ops.io/application-type"] = tc.label
			}
			if got := classifyApplication(&template, nil, catalog.Entry{JenkinsJob: tc.job}); got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
}

func frontendPermissionFixture(t *testing.T) (*Server, string, *fake.Clientset, *atomic.Int32) {
	t.Helper()
	s, _ := scopeFixture(t)
	var auditError error
	s.audit, auditError = audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	if auditError != nil {
		t.Fatal(auditError)
	}
	t.Cleanup(func() { s.audit.Close() })
	roles := []auth.RoleDefinition{
		{ID: "backend-dev", Name: "Backend DEV", Permissions: []string{"page.applications", "page.operations", "jenkins.read", "jenkins.trigger", "jenkins.rollback", "job.control"}, Scope: &auth.DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}},
		{ID: "test-view", Name: "Test view", Permissions: []string{"page.applications", "page.operations", "jenkins.read", "config.read", "logs.read"}, Scope: &auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}},
		{ID: "frontend-publisher", Name: "Frontend", Permissions: []string{"page.applications", "page.operations", "jenkins.read", "jenkins.trigger", "jenkins.rollback", "job.control"}, Scope: &auth.DataScope{AllBusinesses: true, Namespaces: []string{"dev", "test-b"}, ApplicationTypes: []string{"frontend"}}},
	}
	for _, role := range roles {
		if err := s.auth.PutRole(role, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.auth.PutUser("admin", auth.User{Username: "frontend-member", Roles: []auth.Role{"backend-dev", "test-view", "frontend-publisher"}}, "Test-password-123", true); err != nil {
		t.Fatal(err)
	}
	token, _, err := s.auth.Login("frontend-member", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	objects := []runtime.Object{}
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, ns := range []string{"dev", "test-b", "production"} {
		for _, kind := range []string{"frontend", "backend"} {
			name := "cyan-" + kind
			job := "COURSEAPP/" + strings.ToUpper(ns) + "-CYAN-" + strings.ToUpper(kind) + "-K8S"
			labels := map[string]string{"app": name, "k3s-ops.io/application-type": kind}
			d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID(ns + "-" + name), Labels: labels}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "registry/" + kind}}}}}}
			objects = append(objects, d)
			index.Add(d.DeepCopy())
			s.cat.Upsert(catalog.Entry{Namespace: ns, Kind: "deployment", Name: name, BusinessGroup: "cyan", JenkinsJob: job})
		}
	}
	s.cache.Deployments = appslisters.NewDeploymentLister(index)
	client := fake.NewSimpleClientset(objects...)
	s.clientset = client
	s.releases = nil
	posts := &atomic.Int32{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			w.Header().Set("Location", "/queue/item/42/")
			w.WriteHeader(201)
			return
		}
		if strings.Contains(r.URL.Path, "crumbIssuer") {
			http.NotFound(w, r)
			return
		}
		ns := "test-b"
		if strings.Contains(r.URL.Path, "DEV-") {
			ns = "dev"
		}
		name := "cyan-frontend"
		if strings.Contains(r.URL.Path, "-BACKEND-") {
			name = "cyan-backend"
		}
		fmt.Fprintf(w, `{"property":[{"parameterDefinitions":[{"name":"NAMESPACE","type":"StringParameterDefinition","defaultParameterValue":{"value":%q}},{"name":"DEPLOYMENT_NAME","type":"StringParameterDefinition","defaultParameterValue":{"value":%q}}]}]}`, ns, name)
	}))
	t.Cleanup(upstream.Close)
	s.jenkins = jenkins.New(upstream.URL, "test", "test")
	return s, token, client, posts
}

func TestFrontendPublisherKeepsBackendPermissionsAndValidatesLiveType(t *testing.T) {
	s, token, client, posts := frontendPermissionFixture(t)
	router := s.Router()
	for _, tc := range []struct {
		ns, kind string
		status   int
	}{{"test-b", "frontend", 200}, {"test-b", "backend", 403}, {"dev", "backend", 200}, {"production", "frontend", 403}} {
		job := "COURSEAPP/" + strings.ToUpper(tc.ns) + "-CYAN-" + strings.ToUpper(tc.kind) + "-K8S"
		body, _ := json.Marshal(map[string]any{"job": job, "params": map[string]string{}})
		scopeCall(t, router, token, "POST", "/clusters/test/jenkins/trigger", string(body), tc.status)
	}
	if posts.Load() != 2 {
		t.Fatal("denied request reached Jenkins", posts.Load())
	}
	job := "COURSEAPP/TEST-B-CYAN-FRONTEND-K8S"
	body, _ := json.Marshal(map[string]any{"job": job, "params": map[string]string{"DEPLOYMENT_NAME": "cyan-backend"}})
	scopeCall(t, router, token, "POST", "/clusters/test/jenkins/trigger", string(body), 403)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-frontend", metav1.GetOptions{})
	d.Labels = map[string]string{"k3s-ops.io/application-type": "backend"}
	d.Spec.Template.Labels = d.Labels
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	body, _ = json.Marshal(map[string]any{"job": job, "params": map[string]string{}})
	scopeCall(t, router, token, "POST", "/clusters/test/jenkins/trigger", string(body), 403)
	if posts.Load() != 2 {
		t.Fatal("stale frontend cache authorized backend publication")
	}
}
