package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const autoEnvPath = "/automation/apps/test-b/deployment/cyan-new-api/environment?clusterId=test"

func autoEnvironmentFixture(t *testing.T, actions []string) (*Server, string, auth.PersonalToken, *fake.Clientset) {
	t.Helper()
	s, _, client := environmentFixture(t)
	if err := s.auth.EnablePersonalTokens(filepath.Join(s.cfg.DataDir, "personal.json")); err != nil {
		t.Fatal(err)
	}
	if err := s.StartAutomation(); err != nil {
		t.Fatal(err)
	}
	row, token, err := s.auth.CreatePersonal("admin", auth.CreatePersonalToken{Name: "environment-test", ExpiresInDays: 1, Actions: actions, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, token, row, client
}

func autoEnvActions() []string {
	return []string{"applications.read", "config.read", "applications.configure", "pods.restart"}
}
func autoEnvInput(t *testing.T, s *Server, token string) automationEnvironmentInput {
	t.Helper()
	data := autoCall(t, s, token, "GET", autoEnvPath, "", 200)["data"].(map[string]any)
	state := data["environment"].(map[string]any)
	return automationEnvironmentInput{Target: automationTarget{"test", "test-b", "deployment", "cyan-new-api"}, Revision: state["revision"].(string), Reason: "MCP env test", Changes: []automationEnvironmentChange{{Container: "app", Name: "HOST", Source: "value", Value: "updated-host"}, {Container: "app", Name: "NEW_VARIABLE", Source: "value", Value: "new-value"}}}
}
func waitAutoEnvironment(t *testing.T, s *Server, id string) *jobstore.Job {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := s.jobs.Get(id)
		if ok && j.State.Terminal() {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("environment worker did not finish")
	return nil
}

func TestAutomationEnvironmentReadOnlyAndSecretMasking(t *testing.T) {
	s, token, _, client := autoEnvironmentFixture(t, []string{"applications.read", "config.read"})
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers[0].Env = append(d.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: "API_KEY", Value: "never-show-api-key"})
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	result := autoCall(t, s, token, "GET", autoEnvPath, "", 200)
	raw := environmentJSON(result)
	for _, secret := range []string{"legacy-plain-secret", "json-secret", "shared-private-value", "config-secret", "never-show-api-key"} {
		if strings.Contains(raw, secret) {
			t.Fatal("environment leaked secret")
		}
	}
	if result["data"].(map[string]any)["environment"].(map[string]any)["editable"] != false {
		t.Fatal("readonly token advertised edits")
	}
	autoCall(t, s, token, "POST", "/automation/environment-plans", "{}", 403)
	autoCall(t, s, token, "GET", strings.Replace(autoEnvPath, "test-b", "test-a", 1), "", 403)
	_, old, err := s.auth.CreatePersonal("admin", auth.CreatePersonalToken{Name: "old-token", ExpiresInDays: 1, Actions: []string{"applications.read"}, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
	if err != nil {
		t.Fatal(err)
	}
	autoCall(t, s, old, "GET", autoEnvPath, "", 403)
}

func TestAutomationEnvironmentAddUpdatePersistsAndRetryDoesNotRestartAgain(t *testing.T) {
	s, token, owner, client := autoEnvironmentFixture(t, autoEnvActions())
	input := autoEnvInput(t, s, token)
	client.ClearActions()
	preview := autoCall(t, s, token, "POST", "/automation/environment-plans", environmentJSON(input), 200)["data"].(map[string]any)
	for _, a := range client.Actions() {
		if a.GetVerb() == "create" || a.GetVerb() == "update" || a.GetVerb() == "delete" {
			t.Fatal("plan mutated cluster")
		}
	}
	id := preview["id"].(string)
	body := environmentJSON(map[string]any{"planId": id, "requestId": "mcp-env-request-12345"})
	autoCall(t, s, token, "POST", "/automation/environment-changes", body, 200)
	j := waitAutoEnvironment(t, s, id)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j.State, j.Result)
	}
	if j.Params["source"] != "mcp" || j.Params["actorUserId"] != owner.OwnerID || j.Params["tokenId"] != owner.ID {
		t.Fatal("lost identity", j.Params)
	}
	before := len(client.Actions())
	autoCall(t, s, token, "POST", "/automation/environment-changes", body, 200)
	if len(client.Actions()) != before {
		t.Fatal("idempotent retry touched Kubernetes")
	}
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	values := map[string]string{}
	for _, v := range d.Spec.Template.Spec.Containers[0].Env {
		values[v.Name] = v.Value
	}
	if values["HOST"] != "updated-host" || values["NEW_VARIABLE"] != "new-value" || values["PASSWORD"] != "legacy-plain-secret" || d.Spec.Template.Spec.Containers[0].Image != "registry.test/cyan/api:unchanged" || *d.Spec.Replicas != 1 {
		t.Fatal("unrelated configuration changed", values)
	}
	progress := autoCall(t, s, token, "GET", "/automation/tasks/"+id, "", 200)
	if strings.Contains(environmentJSON(progress), "new-value") || strings.Contains(environmentJSON(progress), "requestHash") {
		t.Fatal("task exposed environment payload")
	}
	autoCall(t, s, token, "POST", "/automation/environment-changes", environmentJSON(map[string]any{"planId": id, "requestId": "mcp-env-another-12345"}), 409)
}

func TestAutomationEnvironmentRejectsUnsafeStaleExpiredAndCrossTypePlans(t *testing.T) {
	for _, mode := range []string{"stale", "expired", "inline-secret", "api-key", "sensitive-source", "unknown-delete", "other-resource", "revoked", "release-route", "audit-failed"} {
		t.Run(mode, func(t *testing.T) {
			s, token, owner, client := autoEnvironmentFixture(t, autoEnvActions())
			input := autoEnvInput(t, s, token)
			switch mode {
			case "inline-secret":
				input.Changes[0].Name = "DB_PASSWORD"
			case "api-key":
				input.Changes[0].Name = "API_KEY"
			case "sensitive-source":
				input.Changes[0].Source = "sensitive"
			case "other-resource":
				input.Changes[0].Source = "secret"
				input.Changes[0].Value = ""
				input.Changes[0].Resource = "other-business-secret"
				input.Changes[0].Key = "key"
			case "audit-failed":
				s.audit.Close()
			}
			status := 200
			switch mode {
			case "inline-secret", "api-key", "sensitive-source":
				status = 400
			case "other-resource":
				status = 403
			case "audit-failed":
				status = 503
			}
			if mode == "unknown-delete" {
				body := strings.Replace(environmentJSON(input), `"source":"value"`, `"source":"value","delete":true`, 1)
				autoCall(t, s, token, "POST", "/automation/environment-plans", body, 400)
				return
			}
			preview := autoCall(t, s, token, "POST", "/automation/environment-plans", environmentJSON(input), status)
			if status != 200 {
				return
			}
			id := preview["data"].(map[string]any)["id"].(string)
			body := environmentJSON(map[string]any{"planId": id, "requestId": "mcp-reject-request-12345"})
			if mode == "release-route" {
				autoCall(t, s, token, "POST", "/automation/releases", body, 403)
				return
			}
			if mode == "expired" {
				s.automation.mu.Lock()
				plan := s.automation.plans[id]
				plan.ExpiresAt = time.Now().Add(-time.Second)
				s.automation.plans[id] = plan
				s.automation.mu.Unlock()
			}
			if mode == "stale" {
				cm, _ := client.CoreV1().ConfigMaps("test-b").Get(context.Background(), "shared-endpoints", metav1.GetOptions{})
				cm.ResourceVersion = "changed"
				client.CoreV1().ConfigMaps("test-b").Update(context.Background(), cm, metav1.UpdateOptions{})
			}
			if mode == "revoked" {
				s.auth.RevokePersonal(owner.ID, owner.OwnerID)
				autoCall(t, s, token, "POST", "/automation/environment-changes", body, 401)
				return
			}
			autoCall(t, s, token, "POST", "/automation/environment-changes", body, 409)
			if _, ok := s.jobs.Get(id); ok {
				t.Fatal("rejected plan created a job")
			}
		})
	}
}

func TestAutomationEnvironmentUsesSecretReferenceWithoutPersistingSecret(t *testing.T) {
	s, token, _, client := autoEnvironmentFixture(t, autoEnvActions())
	input := autoEnvInput(t, s, token)
	input.Changes = []automationEnvironmentChange{{Container: "app", Name: "DB_PASSWORD", Source: "secret", Resource: "shared-secret", Key: "KEY"}}
	id := autoCall(t, s, token, "POST", "/automation/environment-plans", environmentJSON(input), 200)["data"].(map[string]any)["id"].(string)
	raw, _ := os.ReadFile(s.automation.path)
	if strings.Contains(string(raw), "shared-private-value") {
		t.Fatal("secret stored in MCP plan")
	}
	autoCall(t, s, token, "POST", "/automation/environment-changes", environmentJSON(map[string]any{"planId": id, "requestId": "mcp-secretref-request-12345"}), 200)
	if j := waitAutoEnvironment(t, s, id); j.State != jobstore.StateSucceeded {
		t.Fatal(j.Result)
	}
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	for _, v := range d.Spec.Template.Spec.Containers[0].Env {
		if v.Name == "DB_PASSWORD" {
			if v.Value != "" || v.ValueFrom.SecretKeyRef.Name != "shared-secret" {
				t.Fatal(v)
			}
			return
		}
	}
	t.Fatal("missing secret reference")
}

func TestAutomationEnvironmentBackgroundWorkerRevalidatesTokenAndStopOnlyObservation(t *testing.T) {
	s, token, owner, client := autoEnvironmentFixture(t, autoEnvActions())
	input := autoEnvInput(t, s, token)
	ctx := context.Background()
	req := environmentInput{Revision: input.Revision, Action: "save-restart", Reason: input.Reason, RequestID: "env_" + strings.Repeat("a", 32), Changes: []environmentChange{{Container: "app", Name: "HOST", Source: "value", Value: "new"}}}
	plan, _, err := s.planWorkloadEnvironment(ctx, "admin", "test-b", "deployment", "cyan-new-api", req)
	if err != nil {
		t.Fatal(err)
	}
	j := verifyingEnvironmentJob(t, s, req.RequestID)
	s.jobs.Mutate(j.ID, func(job *jobstore.Job) error {
		job.Params["source"] = "mcp"
		job.Params["tokenId"] = owner.ID
		job.Params["actorUserId"] = owner.OwnerID
		return nil
	})
	j, _ = s.jobs.Get(j.ID)
	client.ClearActions()
	autoCall(t, s, token, "POST", "/automation/tasks/"+j.ID+"/stop-waiting", "{}", 200)
	for _, a := range client.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatal("stop-waiting mutated Kubernetes")
		}
	}
	s.auth.RevokePersonal(owner.ID, owner.OwnerID)
	if s.automationEnvironmentJobAllowed(j, plan) {
		t.Fatal("revoked token allowed background mutation")
	}
}
