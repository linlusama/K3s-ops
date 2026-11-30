package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k8s.io/apimachinery/pkg/labels"
	appslisters "k8s.io/client-go/listers/apps/v1"
	"k8s.io/client-go/tools/cache"
)

func apiRole(t *testing.T, s *Server, id, ns, business string, permissions ...string) {
	t.Helper()
	role := auth.RoleDefinition{ID: auth.Role(id), Name: id, Permissions: permissions}
	if ns != "" {
		role.Scope = &auth.DataScope{Namespaces: []string{ns}, Businesses: []string{business}}
	}
	if err := s.auth.PutRole(role, true); err != nil {
		t.Fatal(err)
	}
}
func assignAPIRoles(t *testing.T, s *Server, ids ...auth.Role) string {
	t.Helper()
	if err := s.auth.PutUser("admin", auth.User{Username: "limited", Roles: ids}, "", false); err != nil {
		t.Fatal(err)
	}
	token, _, err := s.auth.Login("limited", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	return token
}
func TestMultipleRoleAPIListsAndSearchDoNotCrossBusinessNamespacePairs(t *testing.T) {
	s, _ := scopeFixture(t)
	permissions := []string{"page.applications", "page.workloads", "page.search", "page.network"}
	apiRole(t, s, "cyan-test", "test-b", "cyan", permissions...)
	apiRole(t, s, "gold-dev", "test-a", "gold", permissions...)
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	items, _ := s.cache.Deployments.List(labels.Everything())
	for _, item := range items {
		index.Add(item)
	}
	gold, _ := s.cache.Deployments.Deployments("test-b").Get("gold-api")
	extra := gold.DeepCopy()
	extra.Namespace = "test-a"
	index.Add(extra)
	s.cache.Deployments = appslisters.NewDeploymentLister(index)
	if err := s.cat.Upsert(catalog.Entry{Namespace: "test-a", Kind: "deployment", Name: "gold-api", BusinessGroup: "gold"}); err != nil {
		t.Fatal(err)
	}
	token := assignAPIRoles(t, s, "cyan-test", "gold-dev")
	router := s.Router()
	for _, tc := range []struct{ ns, want, deny string }{{"test-b", "cyan-api", "gold-api"}, {"test-a", "gold-api", "cyan-api"}} {
		body := scopeCall(t, router, token, "GET", "/namespaces/"+tc.ns+"/workloads", "", 200)
		var out struct{ Data []workloadRow }
		json.Unmarshal([]byte(body), &out)
		if len(out.Data) != 1 || out.Data[0].Name != tc.want {
			t.Fatalf("role scopes crossed in %s: %s", tc.ns, body)
		}
		scopeCall(t, router, token, "GET", "/namespaces/"+tc.ns+"/workloads/deployment/"+tc.deny, "", 403)
	}
	body := scopeCall(t, router, token, "GET", "/search?q=api", "", 200)
	var result struct {
		Data struct {
			Results []struct{ Kind, Namespace, Name string }
		}
	}
	json.Unmarshal([]byte(body), &result)
	found := map[string]bool{}
	for _, hit := range result.Data.Results {
		if hit.Kind == "deployment" {
			found[hit.Namespace+"/"+hit.Name] = true
		}
		if hit.Namespace == "test-a" && strings.HasPrefix(hit.Name, "cyan-api") || hit.Namespace == "test-b" && strings.HasPrefix(hit.Name, "gold-api") {
			t.Fatalf("search leaked crossed roles: %s", body)
		}
	}
	if !found["test-b/cyan-api"] || !found["test-a/gold-api"] {
		t.Fatal("search lost an assigned role", body)
	}
}

func TestReadOnlyRoleCannotWidenWriteRouteScope(t *testing.T) {
	s, _ := scopeFixture(t)
	apiRole(t, s, "read-everywhere", "", "", "page.workloads", "page.applications")
	apiRole(t, s, "cyan-scale", "test-b", "cyan", "page.workloads", "scale.plan", "scale.execute")
	token := assignAPIRoles(t, s, "read-everywhere", "cyan-scale")
	for _, ns := range []string{"test-a", "test-b"} {
		scopeCall(t, s.Router(), token, "GET", "/namespaces/"+ns+"/workloads", "", 200)
	}
	r := gin.New()
	executed := 0
	r.POST("/api/v1/namespaces/:ns/workloads/:kind/:name/scale", s.authMiddleware(), s.pageAuthorization(), s.dataAuthorization(), func(c *gin.Context) { executed++; c.Status(http.StatusNoContent) })
	scopeCall(t, r, token, "POST", "/namespaces/test-b/workloads/deployment/cyan-api/scale", `{}`, 204)
	for _, target := range []string{"test-b/gold-api", "test-a/cyan-api"} {
		parts := strings.SplitN(target, "/", 2)
		scopeCall(t, r, token, "POST", "/namespaces/"+parts[0]+"/workloads/deployment/"+parts[1]+"/scale", `{}`, 403)
	}
	if executed != 1 {
		t.Fatal("forbidden write reached the handler", executed)
	}
}

func TestUserRoleAssignmentsRoundTripAndRejectEmptyOrUnknownRoles(t *testing.T) {
	s, admin, _ := accessFixture(t)
	r := s.Router()
	scopeCall(t, r, admin, "PUT", "/access/users/limited", `{"displayName":"多角色成员","roles":["viewer","operator"]}`, 200)
	token, user, err := s.auth.Login("limited", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if len(user.RoleIDs()) != 2 || !s.auth.Can("limited", "scale.execute") {
		t.Fatal("secondary role did not grant capabilities")
	}
	body := scopeCall(t, r, token, "GET", "/auth/me", "", 200)
	var me struct {
		Data struct {
			Roles       []string
			RoleName    string
			Permissions []string
		}
	}
	json.Unmarshal([]byte(body), &me)
	if len(me.Data.Roles) != 2 || !strings.Contains(me.Data.RoleName, "·") {
		t.Fatal("identity only returned the primary role", body)
	}
	for _, payload := range []string{`{"roles":[]}`, `{"roles":["missing"]}`, `{"roles":["viewer","viewer"]}`, `{"displayName":"missing roles"}`} {
		scopeCall(t, r, admin, "PUT", "/access/users/limited", payload, 400)
	}
	scopeCall(t, r, admin, "PUT", "/access/users/limited", `{"roles":["viewer"]}`, 200)
	scopeCall(t, r, token, "GET", "/auth/me", "", 401)
	if s.auth.Can("limited", "scale.execute") {
		t.Fatal("removed secondary role still grants writes")
	}
	scopeCall(t, r, admin, "GET", "/auth/me", "", 200)
}
