package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/releases"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

type autoFixture struct {
	s              *Server
	browser, token string
	record         auth.PersonalToken
	calls          atomic.Int32
	params         url.Values
	rawConfig      string
}

func newAutoFixture(t *testing.T, write bool) *autoFixture {
	t.Helper()
	s, browser := scopeFixture(t)
	s.cfg.DataDir = t.TempDir()
	s.cfg.MCPPublicURL = "https://ops.example.test"
	if e := s.auth.EnablePersonalTokens(filepath.Join(s.cfg.DataDir, "personal.json")); e != nil {
		t.Fatal(e)
	}
	if e := s.StartAutomation(); e != nil {
		t.Fatal(e)
	}
	s.releases, _ = releases.Open(filepath.Join(s.cfg.DataDir, "releases.json"))
	s.audit, _ = audit.Open(filepath.Join(s.cfg.DataDir, "audit.jsonl"))
	t.Cleanup(func() { s.audit.Close() })
	actions := []string{"applications.read", "logs.read", "jenkins.read"}
	if write {
		actions = append(actions, "jenkins.trigger")
	}
	row, token, e := s.auth.CreatePersonal("limited", auth.CreatePersonalToken{Name: "test", ExpiresInDays: 1, Actions: actions, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
	if e != nil {
		t.Fatal(e)
	}
	d, _ := s.cache.Deployments.Deployments("test-b").Get("cyan-api")
	d = d.DeepCopy()
	d.UID = types.UID("cyan-uid")
	d.Spec.Template.Spec.Containers[0].Image = "registry.test/cyan/api:v1"
	s.clientset = fake.NewSimpleClientset(d)
	spec := appdeploy.Spec{Name: "cyan-api", Business: "cyan", Environment: "test-b", Namespace: "test-b", Kind: "deployment", Image: "registry.test/cyan/api:v1", Replicas: 1, Port: 8080, CPURequest: "100m", CPULimit: "500m", MemoryRequest: "128Mi", MemoryLimit: "512Mi", Reason: "test app"}
	plan, e := appdeploy.Render(spec, appdeploy.Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "/kube", JenkinsJob: "COURSEAPP/TEST-B-CYAN-API-BE-K8S"})
	if e != nil {
		t.Fatal(e)
	}
	s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-api", BusinessGroup: "cyan", JenkinsJob: plan.Job})
	f := &autoFixture{s: s, browser: browser, token: token, record: row, rawConfig: appdeploy.ConfigXML(plan)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/config.xml"):
			fmt.Fprint(w, f.rawConfig)
		case strings.HasSuffix(r.URL.Path, "/buildWithParameters"):
			r.ParseForm()
			f.params = r.PostForm
			f.calls.Add(1)
			w.Header().Set("Location", "/queue/item/42/")
			w.WriteHeader(201)
		case strings.Contains(r.URL.Path, "crumbIssuer"):
			w.WriteHeader(404)
		default:
			fmt.Fprint(w, `{"inQueue":false,"builds":[],"color":"blue","buildable":true}`)
		}
	}))
	t.Cleanup(upstream.Close)
	s.jenkins = jenkins.New(upstream.URL, "internal-service", "internal-credential")
	return f
}
func autoCall(t *testing.T, s *Server, token, method, path, body string, status int) map[string]any {
	t.Helper()
	r := httptest.NewRequest(method, "https://ops.example.test/api/v1"+path, strings.NewReader(body))
	r.TLS = &tls.ConnectionState{}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: %d want%d %s", method, path, w.Code, status, w.Body.String())
	}
	var out map[string]any
	if json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal(w.Body.String())
	}
	return out
}
func TestAutomationReadAndTokenCeilingsCannotUseLegacyOrOtherResources(t *testing.T) {
	f := newAutoFixture(t, false)
	body := autoCall(t, f.s, f.token, "GET", "/automation/apps", "", 200)
	b, _ := json.Marshal(body)
	if strings.Contains(string(b), "gold-api") || strings.Contains(string(b), "test-a") {
		t.Fatal("scope leaked")
	}
	autoCall(t, f.s, f.token, "GET", "/namespaces/test-b/workloads", "", 401)
	autoCall(t, f.s, f.browser, "GET", "/automation/whoami", "", 401)
	autoCall(t, f.s, f.token, "GET", "/automation/apps/test-a/deployment/cyan-api", "", 403)
	autoCall(t, f.s, f.token, "GET", "/automation/apps/test-b/deployment/gold-api", "", 403)
	autoCall(t, f.s, f.token, "POST", "/automation/release-plans", `{}`, 403)
	autoCall(t, f.s, f.token, "POST", "/me/mcp-tokens", `{}`, 401)
	r := httptest.NewRequest("GET", "http://ops.example.test/api/v1/automation/whoami", nil)
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("X-Forwarded-Proto", "https")
	r.RemoteAddr = "10.91.2.20:1234"
	w := httptest.NewRecorder()
	f.s.Router().ServeHTTP(w, r)
	if w.Code != 426 {
		t.Fatal("forged proxy bypassed TLS")
	}
}
func TestAutomationPlanExecutionIsAttributedIdempotentAndSecretFree(t *testing.T) {
	f := newAutoFixture(t, true)
	input := `{"target":{"clusterId":"test","namespace":"test-b","kind":"deployment","name":"cyan-api"},"image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","reason":"MCP test release"}`
	created := autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input, 200)["data"].(map[string]any)
	id := created["id"].(string)
	req := fmt.Sprintf(`{"planId":%q,"requestId":"mcp-test-request-123456"}`, id)
	for i := 0; i < 2; i++ {
		result := autoCall(t, f.s, f.token, "POST", "/automation/releases", req, 200)["data"].(map[string]any)
		if result["source"] != "mcp" || result["actorUserId"] != f.record.OwnerID || result["tokenId"] != f.record.ID {
			t.Fatal("actor attribution lost")
		}
	}
	if f.calls.Load() != 1 {
		t.Fatal("duplicate Jenkins dispatch")
	}
	if f.params.Get("OPS_MCP_GATE_TOKEN") == "" {
		t.Fatal("no deployment permit")
	}
	for _, values := range f.params {
		for _, value := range values {
			if strings.Contains(value, f.token) {
				t.Fatal("user PAT forwarded to Jenkins")
			}
		}
	}
	b, _ := os.ReadFile(f.s.automation.path)
	if strings.Contains(string(b), f.params.Get("OPS_MCP_GATE_TOKEN")) {
		t.Fatal("raw deployment permit persisted")
	}
	autoCall(t, f.s, f.token, "GET", "/automation/tasks/mcp-test-request-123456", "", 200)
	gate := fmt.Sprintf(`{"planId":%q,"permit":%q,"buildNumber":1,"commit":"","image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, id, f.params.Get("OPS_MCP_GATE_TOKEN"))
	autoCall(t, f.s, "", "POST", "/automation/deployment-gate", gate, 200)
	if e := f.s.auth.RevokePersonal(f.record.ID, f.record.OwnerID); e != nil {
		t.Fatal(e)
	}
	autoCall(t, f.s, "", "POST", "/automation/deployment-gate", gate, 403)
	autoCall(t, f.s, f.token, "GET", "/automation/tasks/mcp-test-request-123456", "", 401)
}
func TestAutomationRejectsForgedPlanInputAndStaleDeployment(t *testing.T) {
	f := newAutoFixture(t, true)
	autoCall(t, f.s, f.token, "POST", "/automation/release-plans", `{"role":"admin"}`, 400)
	input := `{"target":{"clusterId":"test","namespace":"test-b","kind":"deployment","name":"cyan-api"},"image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","reason":"test publish"}`
	created := autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input, 200)["data"].(map[string]any)
	d, _ := f.s.clientset.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers[0].Image = "registry.test/cyan/api:v3"
	f.s.clientset.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	req := fmt.Sprintf(`{"planId":%q,"requestId":"mcp-stale-request-123456"}`, created["id"])
	autoCall(t, f.s, f.token, "POST", "/automation/releases", req, 409)
	if f.calls.Load() != 0 {
		t.Fatal("stale plan dispatched")
	}
	f.s.audit.Close()
	autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input, 503)
}

const redactionFixturePhone = "199" + "0000" + "0123"

func TestAutomationLogRedactionDoesNotTreatLogsAsCommands(t *testing.T) {
	msg := `password="hidden" Authorization: Bearer private-token phone=` + redactionFixturePhone + ` ops_pat_` + strings.Repeat("a", 24) + "_" + strings.Repeat("b", 64)
	got := redactAutomationString(msg)
	for _, secret := range []string{"hidden", "private-token", redactionFixturePhone, strings.Repeat("b", 64)} {
		if strings.Contains(got, secret) {
			t.Fatal("secret leaked")
		}
	}
	if !strings.Contains(got, "199****0123") {
		t.Fatal("phone not masked")
	}
}
func TestAutomationPlanExpiryCannotTriggerBuild(t *testing.T) {
	f := newAutoFixture(t, true)
	input := `{"target":{"clusterId":"test","namespace":"test-b","kind":"deployment","name":"cyan-api"},"image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","reason":"test publish"}`
	id := autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input, 200)["data"].(map[string]any)["id"].(string)
	f.s.automation.mu.Lock()
	p := f.s.automation.plans[id]
	p.ExpiresAt = time.Now().Add(-time.Minute)
	f.s.automation.plans[id] = p
	f.s.automation.mu.Unlock()
	autoCall(t, f.s, f.token, "POST", "/automation/releases", fmt.Sprintf(`{"planId":%q,"requestId":"mcp-expired-request-123456"}`, id), 409)
	if f.calls.Load() != 0 {
		t.Fatal("expired plan dispatched")
	}
}

func TestAutomationPersonalManagementAndSelfRevocation(t *testing.T) {
	f := newAutoFixture(t, false)
	// Even a valid personal token cannot mint credentials or mutate legacy APIs.
	autoCall(t, f.s, f.token, "POST", "/me/mcp-tokens", `{}`, 401)
	body := `{"name":"second computer","purpose":"read only","expiresInDays":1,"actions":["applications.read"],"limits":{"clusters":["test"],"scope":{"allBusinesses":false,"businesses":["cyan"],"allNamespaces":false,"namespaces":["test-b"]}}}`
	data := autoCall(t, f.s, f.browser, "POST", "/me/mcp-tokens", body, 200)["data"].(map[string]any)
	raw := data["token"].(string)
	autoCall(t, f.s, raw, "GET", "/automation/apps/test-b/deployment/cyan-api?clusterId=other-cluster", "", 400)
	autoCall(t, f.s, raw, "GET", "/automation/apps/test-b/deployment/cyan-api?clusterId=test", "", 200)
	autoCall(t, f.s, raw, "DELETE", "/automation/token", "", 200)
	autoCall(t, f.s, raw, "GET", "/automation/whoami", "", 401)
	// Revoking one device does not revoke another device's token.
	autoCall(t, f.s, f.token, "GET", "/automation/whoami", "", 200)
}

func TestAutomationAdminLogQueryWithoutRoleScope(t *testing.T) {
	f := newAutoFixture(t, false)
	_, raw, e := f.s.auth.CreatePersonal("admin", auth.CreatePersonalToken{Name: "admin read only", ExpiresInDays: 1, Actions: []string{"applications.read", "logs.read"}, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
	if e != nil {
		t.Fatal(e)
	}
	autoCall(t, f.s, raw, "GET", "/automation/apps/test-b/deployment/cyan-api/logs?clusterId=test&fields=invalid", "", 400)
	autoCall(t, f.s, raw, "GET", "/automation/apps/test-b/deployment/cyan-api/logs?clusterId=test&pod=not-owned-by-cyan-api", "", 404)
}

func TestAutomationLogAdapterUsesBoundSourceAndRedactsActualEntries(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run(fmt.Sprint("admin=", admin), func(t *testing.T) {
			f := newAutoFixture(t, false)
			if admin {
				_, raw, e := f.s.auth.CreatePersonal("admin", auth.CreatePersonalToken{Name: "admin log read", ExpiresInDays: 1, Actions: []string{"applications.read", "logs.read"}, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
				if e != nil {
					t.Fatal(e)
				}
				f.token = raw
			}
			var reads atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if !strings.Contains(r.URL.Path, "/namespaces/test-b/pods/cyan-api-pod/log") {
					t.Error("wrong pod", r.URL.Path)
				}
				ts := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
				fmt.Fprintf(w, "%s INFO userId=1 okay\n%s ERROR userId=2 password=private-value phone=%s failed\n", ts, ts, redactionFixturePhone)
			}))
			defer upstream.Close()
			f.s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
			path := "/automation/apps/test-b/deployment/cyan-api/logs?clusterId=test&range=5m&keyword=failed&fields=" + url.QueryEscape(`[{"key":"userId","operator":"equals","value":"2"}]`)
			result := autoCall(t, f.s, f.token, "GET", path, "", 200)["data"].(map[string]any)
			b, _ := json.Marshal(result)
			if reads.Load() != 1 || len(result["entries"].([]any)) != 1 || strings.Contains(string(b), "private-value") || strings.Contains(string(b), redactionFixturePhone) {
				t.Fatalf("unexpected/redaction failure: %s", b)
			}
			autoCall(t, f.s, f.token, "GET", path+"&pod=gold-api-pod", "", 404)
			autoCall(t, f.s, f.token, "GET", path+"&source=test-b/deployment/gold-api", "", 400)
			if reads.Load() != 1 {
				t.Fatal("unauthorized source read")
			}
		})
	}
}

func TestAutomationStructuredLogFieldSecretsAreRedacted(t *testing.T) {
	value := map[string]any{"fields": map[string]any{"pwd": "hidden-pwd", "api-key": "hidden-key", "redisPassword": "hidden-password", "access_token": "hidden-token", "orderId": "order-123"}}
	result := redactAutomationValue(value)
	b, _ := json.Marshal(result)
	if strings.Contains(string(b), "hidden-") || !strings.Contains(string(b), "order-123") {
		t.Fatal("structured log redaction failed", string(b))
	}
}

func TestAutomationAuditSourceOnlyTrustsExplicitLoopbackProxy(t *testing.T) {
	f := newAutoFixture(t, false)
	f.s.cfg.MCPTrustedLoopbackProxy = true
	r := httptest.NewRequest("GET", "http://ops.example.test", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Real-IP", "10.91.2.50")
	r.RemoteAddr = "127.0.0.1:18080"
	if got := f.s.automationSourceIP(r); got != "10.91.2.50" {
		t.Fatal(got)
	}
	r.RemoteAddr = "10.91.2.20:1234"
	if got := f.s.automationSourceIP(r); got != "10.91.2.20" {
		t.Fatal("forged audit source", got)
	}
	f.s.cfg.MCPTrustedLoopbackProxy = false
	r.RemoteAddr = "127.0.0.1:18080"
	if got := f.s.automationSourceIP(r); got != "127.0.0.1" {
		t.Fatal(got)
	}
}

func TestAutomationHTTPTransportKeepsTokenAndOriginAuthorization(t *testing.T) {
	f := newAutoFixture(t, true)
	f.s.cfg.MCPPublicURL = "http://ops.example.test"
	request := func(token, method, path, body, origin string, want int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "http://ops.example.test/api/v1"+path, strings.NewReader(body))
		r.RemoteAddr = "10.91.2.50:12345"
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		f.s.Router().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("HTTP %s %s: %d want%d %s", method, path, w.Code, want, w.Body.String())
		}
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	request(f.token, "GET", "/automation/whoami", "", "", 426)
	f.s.cfg.MCPAllowHTTP = true
	request(f.token, "GET", "/automation/whoami", "", "", 200)
	request(f.token, "GET", "/namespaces/test-b/workloads", "", "", 401)
	request(f.browser, "GET", "/automation/whoami", "", "", 401)
	body := `{"name":"HTTP computer","expiresInDays":1,"actions":["applications.read"],"limits":{"clusters":["test"],"scope":{"businesses":["cyan"],"namespaces":["test-b"]}}}`
	for _, origin := range []string{"http://evil.example", "https://ops.example.test", "null"} {
		request(f.browser, "POST", "/me/mcp-tokens", body, origin, 403)
	}
	data := request(f.browser, "POST", "/me/mcp-tokens", body, "http://ops.example.test", 200)["data"].(map[string]any)
	token := data["token"].(string)
	id := data["record"].(map[string]any)["id"].(string)
	request(token, "GET", "/automation/whoami", "", "", 200)
	request(f.browser, "DELETE", "/me/mcp-tokens/"+id, "", "http://ops.example.test", 200)
	request(token, "GET", "/automation/whoami", "", "", 401)
	input := `{"target":{"clusterId":"test","namespace":"test-b","kind":"deployment","name":"cyan-api"},"image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","reason":"HTTP test publish"}`
	plan := request(f.token, "POST", "/automation/release-plans", input, "", 200)["data"].(map[string]any)
	request(f.token, "POST", "/automation/releases", fmt.Sprintf(`{"planId":%q,"requestId":"http-test-request-123456"}`, plan["id"]), "", 200)
	if f.params.Get("OPS_MCP_GATE_URL") != "http://ops.example.test/api/v1/automation/deployment-gate" {
		t.Fatal("gate did not use configured HTTP endpoint")
	}
	gate := fmt.Sprintf(`{"planId":%q,"permit":%q,"buildNumber":1,"commit":"","image":"registry.test/cyan/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, plan["id"], f.params.Get("OPS_MCP_GATE_TOKEN"))
	request("", "POST", "/automation/deployment-gate", gate, "", 200)
	f.s.auth.RevokePersonal(f.record.ID, f.record.OwnerID)
	request("", "POST", "/automation/deployment-gate", gate, "", 403)
}
