package api

import (
	"context"
	"encoding/json"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const directoryPath = "/namespaces/test-b/directory/deployment/cyan-new-api"

func directoryRead(t *testing.T, s *Server, token, path string) directoryInformation {
	t.Helper()
	var response struct{ Data directoryInformation }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", path, "", 200)), &response)
	return response.Data
}
func directoryBody(info directoryInformation) directoryInput {
	return directoryInput{DisplayName: "机构业务平台", Code: "courseapp-org", Category: "frontend", Purpose: "机构端业务入口", Business: "cyan", Revision: info.Revision}
}
func TestDirectoryEditPersistsSharedApplicationMetadataWithoutRuntimeWrites(t *testing.T) {
	s, _, client := managementFixture(t)
	token, _, _ := s.auth.Login("admin", "Test-password-123")
	before := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	before.JenkinsJob = "COURSEAPP/task"
	before.Owner = "same-owner"
	before.MinReplicas = 2
	before.MaxReplicas = 9
	s.cat.Upsert(before)
	info := directoryRead(t, s, token, directoryPath)
	input := directoryBody(info)
	scopeCall(t, s.Router(), token, "PUT", directoryPath, managementJSON(input), 200)
	after := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	if after.DisplayName != input.DisplayName || after.DirectoryCode != input.Code || after.DirectoryCategory != input.Category || after.DirectoryPurpose != input.Purpose || after.BusinessGroup != input.Business {
		t.Fatal(after)
	}
	if after.JenkinsJob != before.JenkinsJob || after.Owner != before.Owner || after.MinReplicas != before.MinReplicas || after.MaxReplicas != before.MaxReplicas {
		t.Fatal("metadata editing overwrote publish or runtime limits", after)
	}
	identity := scopeCall(t, s.Router(), token, "GET", managementPath+"/identity", "", 200)
	var app struct{ Data applicationIdentity }
	json.Unmarshal([]byte(identity), &app)
	if app.Data.DisplayName != input.DisplayName {
		t.Fatal("application name not synchronized")
	}
	// Existing rename remains compatible and preserves new directory fields.
	scopeCall(t, s.Router(), token, "PUT", managementPath+"/identity", managementJSON(map[string]string{"displayName": "新展示名", "revision": app.Data.Revision}), 200)
	if got := s.cat.Lookup("test-b", "deployment", "cyan-new-api"); got.DirectoryCode != input.Code || got.DirectoryPurpose != input.Purpose {
		t.Fatal("application rename removed directory metadata")
	}
	scopeCall(t, s.Router(), token, "PUT", directoryPath, managementJSON(input), 409)
	for _, action := range client.Actions() {
		if action.GetVerb() != "get" {
			t.Fatal("directory metadata changed Kubernetes", action.GetVerb(), action.GetResource())
		}
	}
}
func TestDirectoryEditChecksPermissionNamespaceBusinessAndInput(t *testing.T) {
	s, limited, _ := managementFixture(t)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "目录只读", Permissions: []string{"page.entries"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), limited, "GET", directoryPath, "", 403)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程目录维护", Permissions: []string{"page.entries", "entries.write"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	info := directoryRead(t, s, limited, directoryPath)
	input := directoryBody(info)
	scopeCall(t, s.Router(), limited, "PUT", directoryPath, managementJSON(input), 200)
	scopeCall(t, s.Router(), limited, "GET", "/namespaces/test-b/directory/deployment/gold-api", "", 403)
	scopeCall(t, s.Router(), limited, "GET", "/namespaces/test-a/directory/deployment/cyan-api", "", 403)
	info = directoryRead(t, s, limited, directoryPath)
	input.Revision = info.Revision
	input.Business = "gold"
	scopeCall(t, s.Router(), limited, "PUT", directoryPath, managementJSON(input), 403)
	for _, invalid := range []struct{ code, category, purpose string }{{"bad identifier", "frontend", ""}, {"ok", "not-a-type", ""}, {"ok", "frontend", "contains\ncontrol"}} {
		input := directoryBody(directoryRead(t, s, admin, directoryPath))
		input.Code, input.Category, input.Purpose = invalid.code, invalid.category, invalid.purpose
		scopeCall(t, s.Router(), admin, "PUT", directoryPath, managementJSON(input), 400)
	}
}
func TestDirectoryEditSupportsServicesStatefulAndDetectsReplacedResources(t *testing.T) {
	s, _, client := managementFixture(t)
	token, _, _ := s.auth.Login("admin", "Test-password-123")
	ctx := context.Background()
	client.AppsV1().StatefulSets("test-b").Create(ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "test-b", UID: "db-uid"}}, metav1.CreateOptions{})
	for _, path := range []string{"/namespaces/test-b/directory/service/shared", "/namespaces/test-b/directory/statefulset/db"} {
		info := directoryRead(t, s, token, path)
		input := directoryBody(info)
		scopeCall(t, s.Router(), token, "PUT", path, managementJSON(input), 200)
	}
	if s.cat.Lookup("test-b", "deployment", "cyan-new-api").DisplayName != "" {
		t.Fatal("shared Service edit renamed a backing application")
	}
	info := directoryRead(t, s, token, directoryPath)
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.UID = "replaced-resource"
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "PUT", directoryPath, managementJSON(directoryBody(info)), 409)
}
func TestCatalogDirectoryFieldsRemainValidatedForOtherWriters(t *testing.T) {
	s, _, _ := managementFixture(t)
	entry := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	entry.DirectoryCategory = "unsafe"
	if err := s.cat.Upsert(entry); err == nil {
		t.Fatal("generic catalog write bypassed directory validation")
	}
	entry.DirectoryCategory = "backend"
	entry.DirectoryCode = "courseapp-org"
	if err := catalog.ValidateDirectory(entry); err != nil {
		t.Fatal(err)
	}
}
