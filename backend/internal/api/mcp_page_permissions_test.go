package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestMCPPagePermissionTokenTracksCurrentPageAndWriteScopes(t *testing.T) {
	s, browser := scopeFixture(t)
	dir := t.TempDir()
	if err := s.auth.EnablePersonalTokens(filepath.Join(dir, "personal.json")); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "audit.jsonl")
	var err error
	s.audit, err = audit.Open(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.audit.Close() })
	s.jobs, err = jobstore.Open(filepath.Join(dir, "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.jobs.Close() })
	limited := auth.RoleDefinition{
		ID: "limited", Name: "课程只读", Permissions: []string{"page.search"},
		Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}},
	}
	saveRole := func() {
		t.Helper()
		if err := s.auth.PutRole(limited, false); err != nil {
			t.Fatal(err)
		}
	}
	saveRole()
	router := s.Router()
	issue := `{"name":"权限跟随测试","expiresInDays":1,"inheritWebPermissions":true,"limits":{"clusters":["test"]}}`
	created := autoCall(t, s, browser, "POST", "/me/mcp-tokens", issue, 200)["data"].(map[string]any)
	token := created["token"].(string)
	check := func(method, path, payload string, status int) map[string]any {
		t.Helper()
		return autoCall(t, s, token, method, path, payload, status)
	}
	catalog := check("GET", "/automation/page-actions", "", 200)["data"].(map[string]any)
	names := map[string]bool{}
	for _, action := range catalog["actions"].([]any) {
		names[action.(map[string]any)["id"].(string)] = true
	}
	if !names["GET /search"] || names["GET /namespaces/:ns/workloads"] || names["POST /me/mcp-tokens"] {
		t.Fatalf("incorrect discovered actions: %v", names)
	}
	check("GET", "/search?q=cyan-api", "", 200)
	check("GET", "/namespaces/test-b/workloads", "", 403)
	check("GET", "/automation/apps", "", 403)
	check("GET", "/auth/me", "", 401)
	check("POST", "/me/mcp-tokens", issue, 401)
	scopeCall(t, router, token, http.MethodGet, "/search?q=cyan", "", http.StatusUpgradeRequired)

	// The same token can use new page permissions and remains subject to
	// capability-specific scope even when a second role has global read.
	limited.Permissions = []string{"page.search", "page.applications", "config.read"}
	saveRole()
	identityPath := "/namespaces/test-b/applications/deployment/cyan-api/identity"
	d, err := s.cache.Deployments.Deployments("test-b").Get("cyan-api")
	if err != nil {
		t.Fatal(err)
	}
	s.clientset = fake.NewSimpleClientset(d.DeepCopy())
	identity := check("GET", identityPath, "", 200)["data"].(map[string]any)
	body, _ := json.Marshal(map[string]string{"displayName": "新的课程 API", "revision": identity["revision"].(string)})
	check("PUT", identityPath, string(body), 403)
	limited.Permissions = append(limited.Permissions, "applications.rename")
	saveRole()
	reader := auth.RoleDefinition{ID: "global-app-reader", Name: "全部业务只读", Permissions: []string{"page.applications"}}
	if err := s.auth.PutRole(reader, true); err != nil {
		t.Fatal(err)
	}
	user, _ := s.auth.UserByName("limited")
	user.Roles = []auth.Role{"limited", reader.ID}
	if err := s.auth.PutUser("admin", user, "", false); err != nil {
		t.Fatal(err)
	}
	check("GET", "/namespaces/test-a/workloads", "", 200)
	check("PUT", "/namespaces/test-b/applications/deployment/gold-api/identity", string(body), 403)
	check("PUT", "/namespaces/test-a/applications/deployment/cyan-api/identity", string(body), 403)
	equal := check("PUT", identityPath, string(body), 200)["data"].(map[string]any)
	if equal["displayName"] != "新的课程 API" {
		t.Fatalf("web mutation not applied: %v", equal)
	}
	limited.Permissions = []string{"page.search"}
	saveRole()
	check("GET", identityPath, "", 200)
	check("PUT", identityPath, string(body), 403)
	verifyMCPRenameAudit(t, auditPath, created["record"].(map[string]any)["id"].(string))
	record := created["record"].(map[string]any)
	browser, _, err = s.auth.Login("limited", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	autoCall(t, s, browser, "DELETE", "/me/mcp-tokens/"+record["id"].(string), "", 200)
	check("GET", "/search?q=cyan-api", "", 401)
}

func verifyMCPRenameAudit(t *testing.T, path, tokenID string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		var entry audit.Entry
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Event == "operation" &&
			entry.Action == "application.rename" && entry.Result == "ok" &&
			entry.Source == "mcp" && entry.TokenID == tokenID && entry.Actor == "limited" {
			return
		}
	}
	t.Fatal("successful MCP operation is missing an audit record with its actor and credential")
}

func TestApplicationKubernetesAccessReturnsReferencesWithWebAndMCPScope(t *testing.T) {
	s, browser := scopeFixture(t)
	dir := t.TempDir()
	if err := s.auth.EnablePersonalTokens(filepath.Join(dir, "personal.json")); err != nil {
		t.Fatal(err)
	}
	_, token, err := s.auth.CreatePersonal("limited", auth.CreatePersonalToken{
		Name: "test", ExpiresInDays: 1, InheritWebPermissions: true, Limits: auth.PersonalLimits{Clusters: []string{"test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := s.cache.Deployments.Deployments("test-b").Get("cyan-api")
	if err != nil {
		t.Fatal(err)
	}
	deployment = deployment.DeepCopy()
	pod := &deployment.Spec.Template.Spec
	pod.ServiceAccountName = "cyan-reader"
	disabled := false
	pod.AutomountServiceAccountToken = &disabled
	pod.Containers[0].Env = []corev1.EnvVar{{Name: "KUBECONFIG", Value: "/etc/kube/access.yaml"}}
	pod.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "access", MountPath: "/etc/kube"}}
	pod.Volumes = []corev1.Volume{{Name: "access", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "mounted-config"}}}}
	s.clientset = fake.NewSimpleClientset(deployment, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "test-b", Name: "mounted-config"}, Data: map[string][]byte{"access.yaml": []byte("never-export-this")}})
	path := "/namespaces/test-b/workloads/deployment/cyan-api/kubernetes-access"
	for _, credential := range []string{browser, token} {
		raw, _ := json.Marshal(autoCall(t, s, credential, "GET", path, "", 200)["data"])
		var out applicationKubernetesAccess
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out.ServiceAccount != "cyan-reader" || out.Automount == nil || *out.Automount || out.AutomountSource != "workload" ||
			len(out.Kubeconfig) != 2 || out.Kubeconfig[0].Paths[0] != "/etc/kube/access.yaml" ||
			out.Kubeconfig[1].Resource != "mounted-config" || strings.Contains(string(raw), "never-export-this") {
			t.Fatalf("incorrect application metadata: %s", string(raw))
		}
		autoCall(t, s, credential, "GET", "/namespaces/test-b/workloads/deployment/gold-api/kubernetes-access", "", 403)
	}
	for _, action := range s.clientset.(*fake.Clientset).Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatal("metadata read accessed Secret data")
		}
	}
	// When the workload inherits the policy, use the named ServiceAccount.
	deployment.Spec.Template.Spec.AutomountServiceAccountToken = nil
	if _, err := s.clientset.AppsV1().Deployments("test-b").Update(context.Background(), deployment, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.clientset.CoreV1().ServiceAccounts("test-b").Create(context.Background(), &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-b", Name: "cyan-reader"}, AutomountServiceAccountToken: &disabled,
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if meta := autoCall(t, s, token, "GET", path, "", 200)["data"].(map[string]any); meta["automount"] != false || meta["automountSource"] != "serviceAccount" {
		t.Fatalf("ServiceAccount policy not reflected: %v", meta)
	}
}

func TestKubeconfigFilePreviewContainsOnlyPublicConfigurationMetadata(t *testing.T) {
	raw := `apiVersion: v1
kind: Config
current-context: test-b
clusters:
- name: local
  cluster:
    server: https://user:connection-exemplar@cluster.example.test:6443/?key=one-example
    certificate-authority-data: Y2E=
contexts:
- name: test-b
  context:
    cluster: local
    namespace: test-b
    user: build-agent
users:
- name: build-agent
  user:
    token: fixture-token
    client-key-data: a2V5
    client-certificate-data: Y2VydA==
    exec:
      command: credential-provider
      args: [fixture-arg]
`
	safe, redacted := applicationFileText("kubeconfig", raw)
	if !redacted || !strings.Contains(safe, "namespace: test-b") || !strings.Contains(safe, "https://cluster.example.test:6443") {
		t.Fatalf("metadata unavailable: %s", safe)
	}
	for _, private := range []string{"fixture-token", "fixture-arg", "build-agent", "a2V5", "Y2E=", "Y2VydA==", "connection-exemplar", "one-example", "credential-provider"} {
		if strings.Contains(safe, private) {
			t.Fatalf("private kubeconfig content escaped: %s", private)
		}
	}
}
