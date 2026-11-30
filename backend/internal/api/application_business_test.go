package api

import (
	"context"
	"encoding/json"
	"testing"

	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func businessState(t *testing.T, s *Server, token, path string) applicationBusiness {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	var result struct{ Data applicationBusiness }
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}
func TestBusinessGroupingPreservesResourcesAndAssociations(t *testing.T) {
	s, limited, c := managementFixture(t)
	admin, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	entry := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	entry.JenkinsJob = "COURSEAPP/task"
	entry.ImageRepository = "registry/cyan/api"
	entry.DisplayName = "机构接口"
	if err = s.cat.Upsert(entry); err != nil {
		t.Fatal(err)
	}
	path := managementPath + "/business-group"
	before := businessState(t, s, admin, path)
	scopeCall(t, s.Router(), limited, "GET", path, "", 403)
	scopeCall(t, s.Router(), limited, "PUT", path, managementJSON(map[string]string{"business": "gold", "revision": before.Revision}), 403)
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "common", "revision": before.Revision}), 200)
	want := entry
	want.BusinessGroup = "common"
	if got := s.cat.Lookup(entry.Namespace, entry.Kind, entry.Name); got != want {
		t.Fatal("group edit overwrote unrelated fields", got)
	}
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "gold", "revision": before.Revision}), 409)
	current := businessState(t, s, admin, path)
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "made-up-group", "revision": current.Revision}), 400)
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "", "revision": current.Revision}), 200)
	if s.business(entry.Namespace, entry.Kind, entry.Name) != "cyan" {
		t.Fatal("automatic classification not restored")
	}
	for _, a := range c.Actions() {
		if a.GetVerb() != "get" {
			t.Fatal("classification mutated Kubernetes", a.GetVerb())
		}
	}
}
func TestBusinessGroupingSupportsUnregisteredDefaultAndBlocksActiveChanges(t *testing.T) {
	s, _, c := managementFixture(t)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	_, err := c.AppsV1().Deployments("default").Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "unowned-api", Namespace: "default", UID: "default-app-uid"}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	path := "/namespaces/default/applications/deployment/unowned-api/business-group"
	state := businessState(t, s, admin, path)
	if state.Business != "unassigned" {
		t.Fatal(state)
	}
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "cyan", "revision": state.Revision}), 200)
	if s.cat.Lookup("default", "deployment", "unowned-api").BusinessGroup != "cyan" {
		t.Fatal("uncatalogued application not registered")
	}
	current := businessState(t, s, admin, path)
	s.jobs.Create(&jobstore.Job{ID: "busy-grouping", Namespace: "default", Target: "deployment/unowned-api", Type: "application-config"})
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"business": "gold", "revision": current.Revision}), 409)
	if s.cat.Lookup("default", "deployment", "unowned-api").BusinessGroup != "cyan" {
		t.Fatal("active change was reclassified")
	}
	scopeCall(t, s.Router(), admin, "GET", "/namespaces/default/applications/deployment/missing/business-group", "", 404)
}
