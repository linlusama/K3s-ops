package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFrontendInterfacesUseOwnedRuntimeAndRespectTargetScopes(t *testing.T) {
	s, token, client := failedPodFixture(t)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app", Image: "nginx:alpine"}}
	d.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "VITE_API_URL", Value: "https://user:password@example.com/api?token=secret"}, {Name: "API_SECRET_URL", Value: "https://must-never-be-returned.invalid"}, {Name: "API_BASE_URL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "private-secret"}, Key: "url"}}}}
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	s.frontends = newFrontendInspector()
	reads := 0
	s.frontends.readNginx = func(_ context.Context, ns, pod, container string) (string, error) {
		reads++
		if ns != "test-b" || pod != "cyan-new-api-old" || container != "app" {
			t.Fatal("inspected another workload", ns, pod, container)
		}
		return `server {location /api/ {set $backend "http://cyan-api.test-b.svc.cluster.local:8080";proxy_pass $backend;} location /foreign/ {proxy_pass http://gold-api.test-b.svc.cluster.local:8080;} location /unknown/ {proxy_pass http://hidden.test-a.svc.cluster.local:80;} }`, nil
	}
	path := "/namespaces/test-b/applications/deployment/cyan-new-api/backend-interfaces?uid=cyan-new-api-uid"
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	if strings.Contains(body, "password") || strings.Contains(body, "token=secret") || strings.Contains(body, "must-never") || strings.Contains(body, "private-secret") || strings.Contains(body, "gold-api") || strings.Contains(body, "hidden.test-a") {
		t.Fatal("interface details leaked secrets or foreign targets", body)
	}
	var envelope struct {
		Data struct {
			Rows       []frontendBackendRow
			Applicable bool
		}
	}
	if e := json.Unmarshal([]byte(body), &envelope); e != nil {
		t.Fatal(e)
	}
	if !envelope.Data.Applicable || len(envelope.Data.Rows) != 4 || reads != 1 {
		t.Fatal(body, reads)
	}
	linked := false
	for _, row := range envelope.Data.Rows {
		if row.Path == "/api/" {
			linked = row.Status == "linked" && row.Target != nil && row.Target.Service == "cyan-api" && len(row.Target.Workloads) == 1 && row.Target.Workloads[0].Name == "cyan-api"
		}
	}
	if !linked {
		t.Fatal("selector-based backend relation missing", body)
	}
	scopeCall(t, s.Router(), token, "GET", path, "", 200)
	if reads != 1 {
		t.Fatal("runtime read was not cached")
	}
	scopeCall(t, s.Router(), token, "GET", path+"&fresh=1", "", 200)
	if reads != 2 {
		t.Fatal("explicit refresh did not inspect runtime")
	}
	scopeCall(t, s.Router(), token, "GET", strings.Replace(path, "cyan-new-api-uid", "old-controller", 1), "", 409)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/applications/deployment/gold-api/backend-interfaces", "", 403)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-a/applications/deployment/cyan-api/backend-interfaces", "", 403)
	if reads != 2 {
		t.Fatal("rejected or stale request read a container")
	}
	// A cached response is filtered for every caller, not cached after redaction.
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "跨业务观测", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan", "gold"}}}, false)
	body = scopeCall(t, s.Router(), token, "GET", path, "", 200)
	if !strings.Contains(body, "gold-api.test-b.svc.cluster.local") || strings.Contains(body, "hidden.test-a") {
		t.Fatal("cached data crossed authorization boundaries", body)
	}
	for _, action := range client.Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatal("frontend inspection read a Secret")
		}
	}
}

func TestFrontendInterfacesFallbackIsExplicitAndNeverReadsSecretReferences(t *testing.T) {
	s, token, client := failedPodFixture(t)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app", Image: "nginx:alpine"}}
	d.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "proxy", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "frontend-proxy"}}}}}
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	client.CoreV1().ConfigMaps("test-b").Create(context.Background(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "frontend-proxy", Namespace: "test-b"}, Data: map[string]string{"default.conf": `server {location /interface/ {proxy_pass http://cyan-api.test-b.svc.cluster.local:8080;}}`}}, metav1.CreateOptions{})
	s.frontends = newFrontendInspector()
	body := scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/applications/deployment/cyan-new-api/backend-interfaces", "", 200)
	if !strings.Contains(body, "ConfigMap frontend-proxy") || !strings.Contains(body, "仅代表部署声明") || !strings.Contains(body, "cyan-api.test-b") {
		t.Fatal("fallback falsely presented as inspected runtime", body)
	}
}
