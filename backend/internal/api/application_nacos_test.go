package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/nacos"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type nacosFixtureState struct {
	mu             sync.Mutex
	content        string
	hosts          []nacos.NamingInstance
	permissions    []nacos.Permission
	denyProbe      bool
	denyGrants     bool
	loginDenied    bool
	metadataSpaces []map[string]string
	namingQueries  []map[string]string
}

func deploymentNacosFixture(t *testing.T) (*Server, string, *nacosFixtureState) {
	s, token, _ := deploymentFixture(t)
	state := &nacosFixtureState{content: "private-config-password-do-not-return"}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		switch r.URL.Path {
		case "/v1/auth/login":
			r.ParseForm()
			if state.loginDenied && r.Form.Get("username") != "nacos-admin" {
				w.WriteHeader(403)
				return
			}
			if r.Form.Get("password") != "private-app-password" && r.Form.Get("password") != "private-admin-password" {
				t.Error("Application credentials not used")
			}
			fmt.Fprint(w, `{"accessToken":"private-token"}`)
		case "/v1/console/namespaces":
			if r.Method == "POST" {
				r.ParseForm()
				state.metadataSpaces = append(state.metadataSpaces, map[string]string{"namespace": r.Form.Get("customNamespaceId"), "namespaceShowName": r.Form.Get("namespaceName"), "namespaceDesc": r.Form.Get("namespaceDesc")})
				fmt.Fprint(w, "true")
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": append([]map[string]string{{"namespace": "test-b", "namespaceShowName": "test-b"}}, state.metadataSpaces...)})
		case "/v1/auth/roles":
			json.NewEncoder(w).Encode(map[string]any{"pageItems": []map[string]string{
				{"username": "k3sops_test_b_cyan", "role": "K3SOPS_TEST_B_CYAN"},
				{"username": "k3sops_dev_cyan", "role": "K3SOPS_DEV_CYAN"},
			}})
		case "/v1/auth/permissions":
			if r.Method == "POST" {
				r.ParseForm()
				if state.denyGrants {
					w.WriteHeader(403)
					return
				}
				state.permissions = append(state.permissions, nacos.Permission{Role: r.Form.Get("role"), Resource: r.Form.Get("resource"), Action: r.Form.Get("action")})
				fmt.Fprint(w, `{"code":200}`)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"pageItems": state.permissions, "totalCount": len(state.permissions)})
		case "/v1/cs/configs":
			if r.URL.Query().Get("group") == "Dubbo-Nacos-Test" && state.denyProbe {
				w.WriteHeader(403)
				return
			}
			if r.URL.Query().Get("dataId") != "app.yaml" {
				w.WriteHeader(404)
				return
			}
			fmt.Fprint(w, state.content)
		case "/v1/ns/instance/list":
			state.namingQueries = append(state.namingQueries, map[string]string{"tenant": r.URL.Query().Get("namespaceId"), "group": r.URL.Query().Get("groupName"), "service": r.URL.Query().Get("serviceName")})
			json.NewEncoder(w).Encode(map[string]any{"hosts": state.hosts})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s.nacos = &nacos.Registry{Instances: []*nacos.Instance{nacos.NewInstance("test-nacos", "2.5.3", upstream.URL, "nacos-admin", "private-admin-password")}}
	p := applicationNacosProfile{Business: "cyan", Namespace: "test-b", Instance: "test-nacos", ServerAddr: "nacos.test-b.svc.cluster.local:8848", Tenant: "test-b", Group: "SAMPLE_COURSE_GROUP", ConfigGroups: []string{"SAMPLE_COURSE_GROUP", "COMMON_GROUP"}, Secret: "nacos-cyan", UsernameKey: "username", PasswordKey: "password"}
	other := p
	other.Business = "gold"
	other.Secret = "private-other-secret"
	raw, _ := json.Marshal(map[string]applicationNacosProfile{"test-b-cyan": p, "test-b-gold": other})
	t.Setenv("K3SOPS_APPNACOS_PROFILES", string(raw))
	_, err := s.clientset.CoreV1().Secrets("test-b").Create(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: p.Secret, Namespace: p.Namespace, Labels: map[string]string{"k3s-ops.io/purpose": "nacos-application", "k3s-ops.io/business": "cyan"}, Annotations: map[string]string{"k3s-ops.io/nacos-instance": p.Instance, "k3s-ops.io/nacos-tenant": p.Tenant, "k3s-ops.io/nacos-group": p.Group}}, Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"username": []byte("k3sops_test_b_cyan"), "password": []byte("private-app-password")}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s, token, state
}
func boundNacosSpec() appdeploy.Spec {
	s := newApplicationSpec()
	s.Nacos = &appdeploy.NacosBinding{Profile: "test-b-cyan", Mode: "spring-import", Config: true, Discovery: true, ServiceName: "cyan-new-api", Configs: []appdeploy.NacosConfigRef{{DataID: "app.yaml", Group: "SAMPLE_COURSE_GROUP"}}}
	return s
}
func TestNacosPreflightScopesConnectionAndProtectsConfiguration(t *testing.T) {
	s, token, state := deploymentNacosFixture(t)
	options := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments/options", "", 200)
	for _, secret := range []string{"private-app-password", "private-other-secret", "test-b-gold", "private-token"} {
		if strings.Contains(options, secret) {
			t.Fatal("Options leaked foreign connection or credential")
		}
	}
	spec := boundNacosSpec()
	plan := applicationPlan(t, s, token, spec)
	encoded, _ := json.Marshal(plan)
	for _, secret := range []string{state.content, "private-app-password", "private-token"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("Preview leaked secret or configuration content")
		}
	}
	if plan.Nacos == nil || len(plan.Nacos.Target.ConfigHashes) != 1 {
		t.Fatal("Preflight did not record configuration hash")
	}
	state.mu.Lock()
	state.content = "changed-private-configuration"
	state.mu.Unlock()
	next := applicationPlan(t, s, token, spec)
	if plan.Fingerprint == next.Fingerprint {
		t.Fatal("Configuration update did not invalidate approval")
	}
	for _, mutate := range []func(*appdeploy.Spec){func(s *appdeploy.Spec) { s.Nacos.Profile = "test-b-gold" }, func(s *appdeploy.Spec) { s.Nacos.Configs[0].Group = "SAMPLE_SHOP_GROUP" }} {
		input := boundNacosSpec()
		mutate(&input)
		raw, _ := json.Marshal(input)
		scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(raw), 403)
	}
}

func TestNacosPreflightReportsInvalidYAMLBeforeDispatch(t *testing.T) {
	s, token, state := deploymentNacosFixture(t)
	state.mu.Lock()
	state.content = "spring:\n  datasource: {url: jdbc:mysql://mysql:3306/business,\n    password: example-private-value\n"
	state.mu.Unlock()
	input, _ := json.Marshal(boundNacosSpec())
	response := scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(input), 409)
	if !strings.Contains(response, "SAMPLE_COURSE_GROUP / app.yaml") || !strings.Contains(response, "YAML") || strings.Contains(response, "example-private-value") {
		t.Fatal("preflight did not report a safe configuration diagnostic", response)
	}
}

func TestNacosVerificationRequiresCurrentHealthyPodAddresses(t *testing.T) {
	s, _, state := deploymentNacosFixture(t)
	spec := boundNacosSpec()
	target, _, err := s.deploymentNacosTarget(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	for i, ip := range []string{"10.42.1.10", "10.42.2.11"} {
		_, err := s.clientset.CoreV1().Pods("test-b").Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("new-pod-%d", i), Namespace: "test-b", Labels: map[string]string{"app": "report"}}, Status: corev1.PodStatus{PodIP: ip, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	j := &jobstore.Job{Namespace: "test-b", Params: map[string]any{"business": "cyan", "replicas": 2, "port": 8080, "nacos": appdeploy.NacosMetadata(spec, target)}}
	state.mu.Lock()
	state.hosts = []nacos.NamingInstance{{IP: "10.42.1.10", Port: 8080, Healthy: true, Enabled: true}, {IP: "10.42.8.99", Port: 8080, Healthy: true, Enabled: true}}
	state.mu.Unlock()
	if ok, detail := s.verifyApplicationNacos(context.Background(), j, "app=report"); ok || !strings.Contains(detail, "1 / 2") {
		t.Fatal("Old Pod registration counted as current", ok, detail)
	}
	for _, candidate := range []nacos.NamingInstance{{IP: "10.42.2.11", Port: 8090, Healthy: true, Enabled: true}, {IP: "10.42.2.11", Port: 8080, Healthy: false, Enabled: true}, {IP: "10.42.2.11", Port: 8080, Healthy: true, Enabled: false}} {
		state.mu.Lock()
		state.hosts[1] = candidate
		state.mu.Unlock()
		if ok, _ := s.verifyApplicationNacos(context.Background(), j, "app=report"); ok {
			t.Fatal("Wrong port or unhealthy registration accepted")
		}
	}
	state.mu.Lock()
	state.hosts[1] = nacos.NamingInstance{IP: "10.42.2.11", Port: 8080, Healthy: true, Enabled: true}
	state.mu.Unlock()
	if ok, detail := s.verifyApplicationNacos(context.Background(), j, "app=report"); !ok || !strings.Contains(detail, "2 / 2") {
		t.Fatal(ok, detail)
	}
	j.Params["business"] = "gold"
	if ok, _ := s.verifyApplicationNacos(context.Background(), j, "app=report"); ok {
		t.Fatal("Foreign business verification allowed")
	}
}

func TestNacosAccessProvisioningIsScopedAndIdempotent(t *testing.T) {
	s, _, state := deploymentNacosFixture(t)
	spec := boundNacosSpec()
	for i := 0; i < 2; i++ {
		if _, _, err := s.deploymentNacosTarget(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.permissions) != 9 {
		t.Fatalf("Expected 9 unique, bounded grants, got %d", len(state.permissions))
	}
	for _, p := range state.permissions {
		if p.Role != "K3SOPS_TEST_B_CYAN" || (!strings.HasPrefix(p.Resource, "test-b:") && !strings.HasPrefix(p.Resource, "k3sops-rpc-test-b-cyan:")) || strings.Contains(p.Resource, "SAMPLE_SHOP_GROUP") {
			t.Fatal("Foreign grant", p)
		}
		if strings.HasPrefix(p.Resource, "test-b:") && strings.Contains(p.Resource, ":config/") && !strings.Contains(p.Resource, ":K3SOPS_RPC_CYAN:") && p.Action != "r" {
			t.Fatal("Business account can write configs", p)
		}
		if strings.Contains(p.Resource, "DEFAULT_GROUP") && p.Resource != "test-b:DEFAULT_GROUP:naming/Dubbo-Nacos-Test" {
			t.Fatal("Global naming scope broadened", p)
		}
	}
}
func TestNacosAccessFailsBeforeDeploymentOnInvalidCredentialsOrRole(t *testing.T) {
	for _, scenario := range []string{"password", "role", "secret-owner", "grant-write"} {
		t.Run(scenario, func(t *testing.T) {
			s, _, state := deploymentNacosFixture(t)
			switch scenario {
			case "password":
				state.loginDenied = true
			case "role":
				secret, _ := s.clientset.CoreV1().Secrets("test-b").Get(context.Background(), "nacos-cyan", metav1.GetOptions{})
				secret.Data["username"] = []byte("nacos")
				s.clientset.CoreV1().Secrets("test-b").Update(context.Background(), secret, metav1.UpdateOptions{})
			case "secret-owner":
				secret, _ := s.clientset.CoreV1().Secrets("test-b").Get(context.Background(), "nacos-cyan", metav1.GetOptions{})
				secret.Labels["k3s-ops.io/business"] = "gold"
				s.clientset.CoreV1().Secrets("test-b").Update(context.Background(), secret, metav1.UpdateOptions{})
			case "grant-write":
				state.denyGrants = true
			}
			_, status, err := s.deploymentNacosTarget(context.Background(), boundNacosSpec())
			if err == nil || status != 409 {
				t.Fatal("Invalid access was accepted", status, err)
			}
			for _, secret := range []string{"private-app-password", "private-token"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("Credential leaked")
				}
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if len(state.permissions) != 0 {
				t.Fatal("Access was changed for invalid connection")
			}
		})
	}
}
func TestNacosOptionalProbe404IsNot403(t *testing.T) {
	s, _, state := deploymentNacosFixture(t)
	p := applicationNacosProfiles()["test-b-cyan"]
	client, _ := s.nacosApplicationClient(context.Background(), p)
	if err := client.CheckConfigRead(context.Background(), "test-b", "Dubbo-Nacos-Test", "Dubbo-Nacos-Test"); err != nil {
		t.Fatal("Missing probe key must not require dummy configuration", err)
	}
	state.mu.Lock()
	state.denyProbe = true
	state.mu.Unlock()
	if err := client.CheckConfigRead(context.Background(), "test-b", "Dubbo-Nacos-Test", "Dubbo-Nacos-Test"); err == nil {
		t.Fatal("Authorization failure was treated as missing optional key")
	}
}
