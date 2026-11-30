package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

func TestApplicationRecordsSurviveFailedBuildsAndTaskListLimits(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	token, _, loginErr := s.auth.Login("admin", "Test-password-123")
	if loginErr != nil {
		t.Fatal(loginErr)
	}
	create := func(id, ns, business, target string, state jobstore.State) {
		t.Helper()
		if err := s.jobs.Create(&jobstore.Job{ID: id, Type: "application-create", Namespace: ns, Target: target, Params: map[string]any{"business": business, "publish": true, "image": "registry.test/cyan/api@sha256:" + strings.Repeat("a", 64), "secret": "never-return-this", "env": map[string]string{"PASSWORD": "private-value"}}}); err != nil {
			t.Fatal(err)
		}
		s.jobs.SetState(id, state, "build result")
	}
	create("old-cyan", "test-b", "cyan", "deployment/cyan-new-api", jobstore.StateFailedExecute)
	for i := 0; i < 120; i++ {
		s.jobs.Create(&jobstore.Job{ID: fmt.Sprintf("other-%d", i), Type: "scale", Namespace: "test-b", Target: "deployment/other"})
	}
	create("foreign-business", "test-b", "gold", "deployment/private-gold", jobstore.StateFailedExecute)
	create("foreign-namespace", "test-a", "cyan", "deployment/private-env", jobstore.StateFailedExecute)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "应用只读", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	limited, _, err := s.auth.Login("limited", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	read := func(tok string) []applicationRecord {
		t.Helper()
		body := scopeCall(t, s.Router(), tok, "GET", "/clusters/test/application-deployments", "", 200)
		for _, value := range []string{"private-value", "never-return-this", "PASSWORD"} {
			if strings.Contains(body, value) {
				t.Fatal("configuration data exposed")
			}
		}
		var response struct{ Data []applicationRecord }
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatal(err)
		}
		return response.Data
	}
	rows := read(limited)
	if len(rows) != 1 || rows[0].Image != "registry.test/cyan/api@sha256:"+strings.Repeat("a", 64) {
		t.Fatal("verification image missing")
	}
	if len(rows) != 1 || rows[0].JobID != "old-cyan" || rows[0].State != jobstore.StateFailedExecute || rows[0].Environment != "test" {
		t.Fatalf("missing or leaked records: %+v", rows)
	}
	create("retry-cyan", "test-b", "cyan", "deployment/cyan-new-api", jobstore.StateExecuting)
	rows = read(limited)
	if len(rows) != 1 || rows[0].JobID != "retry-cyan" {
		t.Fatalf("retry duplicated application: %+v", rows)
	}
	if len(read(token)) != 3 {
		t.Fatal("admin did not see all resource targets")
	}
	parent, _ := s.jobs.Get("old-cyan")
	if parent.State != jobstore.StateFailedExecute {
		t.Fatal("historical failure overwritten")
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "其他页面", Permissions: []string{"page.nodes"}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), limited, "GET", "/clusters/test/application-deployments", "", 403)
}

func TestApplicationRecordRecoveryRequiresLaterVerifiedExactTarget(t *testing.T) {
	failedAt := time.Date(2026, 10, 23, 6, 0, 0, 0, time.UTC)
	verifiedAt := failedAt.Add(time.Minute)
	image := "registry.test/gold/goods@sha256:" + strings.Repeat("a", 64)
	for _, scenario := range []string{"valid", "failed-release", "build-only", "old", "no-finish", "not-ready", "other-namespace", "other-name", "other-job", "mutable-image", "still-creating", "configuration-attempt", "no-job"} {
		t.Run(scenario, func(t *testing.T) {
			s := &Server{}
			j := &jobstore.Job{Type: "application-create", Namespace: "dev", Target: "deployment/shopapp-goods-service", State: jobstore.StateFailedExecute, UpdatedAt: failedAt, Params: map[string]any{"jenkinsJob": "SHOPAPP/DEV-GOODS", "image": ""}}
			r := releases.Record{ID: "verified-goods-3", Job: "SHOPAPP/DEV-GOODS", FinishedAt: &verifiedAt, Status: releases.Status{Phase: "success"}, After: []releases.Target{{Namespace: "dev", Name: "shopapp-goods-service", Image: image, Ready: true}}}
			switch scenario {
			case "failed-release":
				r.Status.Phase = "failure"
			case "build-only":
				r.BuildOnly = true
			case "old":
				r.FinishedAt = &failedAt
			case "no-finish":
				r.FinishedAt = nil
			case "not-ready":
				r.After[0].Ready = false
			case "other-namespace":
				r.After[0].Namespace = "test-b"
			case "other-name":
				r.After[0].Name = "other"
			case "other-job":
				r.Job = "OTHER/JOB"
			case "mutable-image":
				r.After[0].Image = "registry.test/gold/goods:latest"
			case "still-creating":
				j.State = jobstore.StateVerifying
			case "configuration-attempt":
				j.Type = "application-config"
			case "no-job":
				delete(j.Params, "jenkinsJob")
			}
			proof := s.verifiedApplicationDeployment(j, []releases.Record{r})
			if (proof != nil) != (scenario == "valid") {
				t.Fatal("unproven recovery", proof)
			}
			if proof != nil && (proof.ReleaseID != r.ID || proof.Image != image || !proof.VerifiedAt.Equal(verifiedAt)) {
				t.Fatal("invalid proof", proof)
			}
			if j.Params["image"] != "" || j.Type != "application-config" && scenario != "still-creating" && j.State != jobstore.StateFailedExecute {
				t.Fatal("history was rewritten")
			}
		})
	}
}
