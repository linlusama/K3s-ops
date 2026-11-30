package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func verifyingEnvironmentJob(t *testing.T, s *Server, id string) *jobstore.Job {
	t.Helper()
	j := &jobstore.Job{ID: id, Type: "application-environment", Actor: "admin", Namespace: "test-b", Target: "deployment/cyan-new-api",
		Reason: "private-reason-do-not-expose", Params: map[string]any{"requestHash": "hash-not-public"}, Logs: []jobstore.LogLine{{Text: "private-log-do-not-expose"}},
		Stages: []jobstore.Stage{{Name: "更新并重启", State: jobstore.StateSucceeded}, {Name: "等待实例就绪", State: jobstore.StateExecuting}}}
	if err := s.jobs.Create(j); err != nil {
		t.Fatal(err)
	}
	s.jobs.SetState(id, jobstore.StateVerifying, "正在等待新实例就绪")
	j, _ = s.jobs.Get(id)
	return j
}

func TestEnvironmentStopWaitingAllowsCorrectingSavedConfigurationWithoutRollback(t *testing.T) {
	s, token, client := environmentFixture(t)
	id := "environment-stuck-12345"
	verifyingEnvironmentJob(t, s, id)
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Annotations = map[string]string{"k3s-ops.io/environment-change": id}
	d.Spec.Template.Spec.Containers[0].Env[0].Value = "bad-host"
	d.Status.ReadyReplicas, d.Status.AvailableReplicas = 0, 0
	if _, err := client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	state := readEnvironment(t, s, token)
	if state.ActiveChange == nil || !state.ActiveChange.CanStopWaiting || state.ActiveChange.ID != id || !state.Editable {
		t.Fatal("stuck operation was not discoverable to its application editor", state.ActiveChange)
	}
	path := environmentPath + "-changes/" + id
	public := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	for _, secret := range []string{"private-reason-do-not-expose", "private-log-do-not-expose", "hash-not-public"} {
		if strings.Contains(public, secret) {
			t.Fatal("progress disclosed unrelated job details")
		}
	}
	client.ClearActions()
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 200)
	for _, a := range client.Actions() {
		if a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatal("stopping observation modified Kubernetes", a)
		}
	}
	unchanged, _ := client.AppsV1().Deployments("test-b").Get(ctx, d.Name, metav1.GetOptions{})
	if unchanged.Spec.Template.Spec.Containers[0].Env[0].Value != "bad-host" || unchanged.Spec.Template.Spec.Containers[0].Image != d.Spec.Template.Spec.Containers[0].Image {
		t.Fatal("stop-waiting rolled back configuration or changed code")
	}
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StateCancelled || j.Stages[1].State != jobstore.StateCancelled {
		t.Fatal(j)
	}
	// A stopped observer must return immediately instead of remaining blocked
	// for twelve minutes or later overwriting the next operation's result.
	p := environmentPlan{Namespace: "test-b", Kind: "deployment", Name: d.Name, template: d.Spec.Template}
	if err := s.waitEnvironmentRollout(ctx, p); !errors.Is(err, errEnvironmentWaitStopped) {
		t.Fatal("readiness observer ignored stop request", err)
	}
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 200)
	// Saving a corrected value is now allowed, using the normal preview/CAS flow.
	req := environmentRequest(readEnvironment(t, s, token))
	req.RequestID = "environment-correction-12345"
	req.Changes[0].Value = "192.0.2.15"
	var preview struct{ Data environmentPlan }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), 200)), &preview)
	req.Fingerprint = preview.Data.Fingerprint
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes", environmentJSON(req), 200)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		newJob, _ := s.jobs.Get(req.RequestID)
		if newJob != nil && newJob.State.Terminal() {
			if newJob.State != jobstore.StateSucceeded {
				t.Fatal(newJob)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("corrected environment did not converge")
}

func TestEnvironmentStopWaitingRejectsMutatingStagesAndWrongTasks(t *testing.T) {
	for _, mode := range []string{"executing", "not-applied", "completed", "other-app", "resources"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := environmentFixture(t)
			id := "environment-stage-12345"
			verifyingEnvironmentJob(t, s, id)
			s.jobs.Mutate(id, func(j *jobstore.Job) error {
				switch mode {
				case "executing":
					j.State = jobstore.StateExecuting
				case "not-applied":
					j.Stages[0].State = jobstore.StateExecuting
				case "completed":
					j.State = jobstore.StateSucceeded
				case "other-app":
					j.Target = "deployment/gold-api"
				case "resources":
					j.Type = "application-resources"
				}
				return nil
			})
			code := 409
			if mode == "other-app" || mode == "resources" {
				code = 404
			}
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes/"+id+"/stop-waiting", `{}`, code)
			for _, a := range client.Actions() {
				if a.GetVerb() != "get" && a.GetVerb() != "list" {
					t.Fatal("rejected stop request mutated Kubernetes")
				}
			}
		})
	}
}

func TestEnvironmentProgressUsesApplicationScopeAndRequiresWriteCapabilitiesToStop(t *testing.T) {
	s, _, _ := environmentFixture(t)
	id := "environment-scoped-12345"
	verifyingEnvironmentJob(t, s, id)
	token, _, _ := s.auth.Login("limited", "Test-password-123")
	role := auth.RoleDefinition{ID: "limited", Name: "Application reader", Permissions: []string{"page.applications", "config.read"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	path := environmentPath + "-changes/" + id
	var progress struct{ Data environmentChangeProgress }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", path, "", 200)), &progress)
	if progress.Data.CanStopWaiting {
		t.Fatal("reader may stop another user's task")
	}
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 403)
	role.Permissions = append(role.Permissions, "applications.configure", "jenkins.read", "jenkins.trigger")
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 403)
	role.Permissions = append(role.Permissions, "pods.restart")
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	// This application editor can recover a shared application without needing
	// the global task page or job-control capability.
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 200)
	role.Scope = &auth.DataScope{Namespaces: []string{"test-a"}, Businesses: []string{"cyan"}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "GET", path, "", 403)
	scopeCall(t, s.Router(), token, "POST", path+"/stop-waiting", `{}`, 403)
}
