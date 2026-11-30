package auth

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func roleFor(t *testing.T, s *Store, id Role, ns, business string, permissions ...string) {
	t.Helper()
	if err := s.PutRole(RoleDefinition{ID: id, Name: string(id), Permissions: permissions, Scope: &DataScope{Namespaces: []string{ns}, Businesses: []string{business}}}, true); err != nil {
		t.Fatal(err)
	}
}
func memberWithRoles(t *testing.T, s *Store, ids ...Role) User {
	t.Helper()
	u := User{Username: "member", Roles: ids}
	if err := s.PutUser("admin", u, "Test-member-password", true); err != nil {
		t.Fatal(err)
	}
	for _, user := range s.Users() {
		if user.Username == u.Username {
			return user
		}
	}
	t.Fatal("missing user")
	return User{}
}

func TestMultipleRolesPersistMergeAndPreserveScopePairs(t *testing.T) {
	s := testAccounts(t)
	roleFor(t, s, "cyan-dev", "dev", "cyan", "page.applications", "logs.read")
	roleFor(t, s, "gold-test", "test-b", "gold", "page.workloads", "page.config", "config.read")
	u := memberWithRoles(t, s, "cyan-dev", "gold-test")
	for _, permission := range []string{"page.applications", "logs.read", "page.workloads", "config.read"} {
		if !s.Can(u.Username, permission) {
			t.Fatal(permission)
		}
	}
	if s.Can(u.Username, "config.write") {
		t.Fatal("unassigned action granted")
	}
	for _, target := range []struct {
		ns, business string
		allowed      bool
	}{{"dev", "cyan", true}, {"test-b", "gold", true}, {"dev", "gold", false}, {"test-b", "cyan", false}, {"default", "gold", false}} {
		if s.Scope(u.Username).Allows(target.ns, target.business) != target.allowed {
			t.Fatalf("scope crossed role boundaries: %#v", target)
		}
	}
	loaded, err := LoadAccounts(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.UserRoles(u.Username), []Role{"cyan-dev", "gold-test"}) || !loaded.Can(u.Username, "config.read") {
		t.Fatal("multiple roles lost after reload")
	}
	if err = s.DeleteRole("gold-test"); err == nil {
		t.Fatal("deleted a secondary role still assigned to a user")
	}
	if err = s.PutUser("admin", User{Username: u.Username, Role: u.Role, DisplayName: "旧页面修改姓名"}, "", false); err != nil {
		t.Fatal(err)
	}
	if len(s.UserRoles(u.Username)) != 2 {
		t.Fatal("legacy editor silently dropped a secondary role")
	}
	if err = s.PutUser("admin", User{Username: u.Username, Role: RoleViewer}, "", false); err == nil {
		t.Fatal("legacy single-role editor replaced a multi-role assignment")
	}
	users := s.Users()
	for i := range users {
		if users[i].Username == u.Username {
			users[i].Roles[0] = RoleAdmin
		}
	}
	if s.Can(u.Username, "access.manage") {
		t.Fatal("returned role slice modified the store")
	}
}

func TestReadOnlyRoleCannotWidenScopedActionAndComplementaryPermissionsIntersect(t *testing.T) {
	s := testAccounts(t)
	roleFor(t, s, "cyan-writer", "dev", "cyan", "page.config", "config.read", "config.write")
	roleFor(t, s, "gold-restart", "test-b", "gold", "page.applications", "pods.restart")
	u := memberWithRoles(t, s, RoleViewer, "cyan-writer", "gold-restart")
	if s.Scope(u.Username).Restricted() {
		t.Fatal("global viewer should still see global read data")
	}
	write := s.ScopeForAccess(u.Username, []string{"config"}, "config.write")
	if !write.Allows("dev", "cyan") || write.Allows("test-b", "gold") || write.Allows("dev", "gold") {
		t.Fatal("a read-only role widened config write scope")
	}
	if s.ScopeFor(u.Username, "config.write", "pods.restart").Allows("dev", "cyan") {
		t.Fatal("disjoint capability scopes were combined")
	}
	roleFor(t, s, "cyan-restart", "dev", "cyan", "page.applications", "pods.restart")
	u.Roles = append(u.Roles, "cyan-restart")
	if err := s.PutUser("admin", u, "", false); err != nil {
		t.Fatal(err)
	}
	if !s.ScopeFor(u.Username, "config.write", "pods.restart").Allows("dev", "cyan") {
		t.Fatal("complementary roles on the same target should combine")
	}
}

func TestMixedWildcardScopesDoNotBecomeGlobalOrBypassUnownedResources(t *testing.T) {
	s := testAccounts(t)
	if err := s.PutRole(RoleDefinition{ID: "dev-all", Name: "dev all", Permissions: []string{"page.applications", "page.nodes", "node.write"}, Scope: &DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.PutRole(RoleDefinition{ID: "cyan-all", Name: "cyan all", Permissions: []string{"page.applications"}, Scope: &DataScope{AllNamespaces: true, Businesses: []string{"cyan"}}}, true); err != nil {
		t.Fatal(err)
	}
	u := memberWithRoles(t, s, "dev-all", "cyan-all")
	scope := s.Scope(u.Username)
	if !scope.Restricted() || s.Can(u.Username, "page.nodes") || s.Can(u.Username, "node.write") {
		t.Fatal("partial wildcard roles became global")
	}
	if !scope.AllowsAllBusinesses("dev") || scope.AllowsAllBusinesses("test-b") || scope.Allows("test-b", "gold") {
		t.Fatal("unowned-resource fast path widened another namespace")
	}
	if !scope.Allows("test-b", "cyan") || !scope.Allows("dev", "gold") {
		t.Fatal("lost valid wildcard grants")
	}
	if !scope.Covers(&DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}) || scope.Covers(&DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}) {
		t.Fatal("invalid wildcard ceiling accepted")
	}
}

func TestRoleAssignmentValidationAndAdministratorGuardrails(t *testing.T) {
	s := testAccounts(t)
	for _, roles := range [][]Role{{}, {"missing"}, {RoleViewer, RoleViewer}} {
		if err := s.PutUser("admin", User{Username: "member", Roles: roles}, "Test-member-password", true); err == nil {
			t.Fatalf("invalid roles accepted: %v", roles)
		}
	}
	if err := s.PutUser("admin", User{Username: "admin", Role: RoleAdmin, Roles: []Role{RoleViewer}}, "", false); err == nil {
		t.Fatal("legacy admin field bypassed self protection")
	}
	if err := s.PutUser("other", User{Username: "admin", Roles: []Role{RoleViewer}}, "", false); err == nil {
		t.Fatal("last admin demoted")
	}
	u := memberWithRoles(t, s, RoleViewer, RoleAdmin)
	if err := s.PutUser("other", User{Username: "admin", Roles: []Role{RoleViewer}}, "", false); err != nil {
		t.Fatal("secondary administrator was not counted", err)
	}
	if err := s.DeleteUser("other", u.Username); err == nil {
		t.Fatal("last enabled multi-role admin deleted")
	}
}

func TestRoleOrderDoesNotRevokeSessionsButRemovingSecondaryRoleDoes(t *testing.T) {
	s := testAccounts(t)
	u := memberWithRoles(t, s, RoleViewer, RoleOperator)
	sessionPath := filepath.Join(filepath.Dir(s.path), "sessions.json")
	if err := s.EnableSessionPersistence(sessionPath); err != nil {
		t.Fatal(err)
	}
	token, returned, err := s.Login(u.Username, "Test-member-password")
	if err != nil {
		t.Fatal(err)
	}
	returned.Roles[0] = RoleAdmin
	if s.Can(u.Username, "access.manage") {
		t.Fatal("login response exposed a mutable role slice")
	}
	u.Roles = []Role{RoleViewer, RoleOperator}
	if err = s.PutUser("admin", u, "", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Validate(token); !ok {
		t.Fatal("role ordering revoked an unchanged assignment")
	}
	reloaded, err := LoadAccounts(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if err = reloaded.EnableSessionPersistence(sessionPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Validate(token); !ok {
		t.Fatal("multi-role session did not survive restart")
	}
	u.Roles = []Role{RoleViewer}
	if err = s.PutUser("admin", u, "", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Validate(token); ok || s.Can(u.Username, "scale.execute") {
		t.Fatal("secondary role removal retained access")
	}
}

func TestLegacySessionVersionAndCompositeScopeInput(t *testing.T) {
	u := User{Username: "old", PasswordHash: "hash", Role: RoleViewer}
	if accountVersion(u) != tokenDigest("old\x00hash\x00viewer") {
		t.Fatal("legacy login sessions would be revoked on upgrade")
	}
	u.Roles = []Role{RoleViewer}
	if accountVersion(u) != tokenDigest("old\x00hash\x00viewer") {
		t.Fatal("normalization changed old session identity")
	}
	s := testAccounts(t)
	err := s.PutRole(RoleDefinition{ID: "injected", Name: "injected", Permissions: []string{"page.applications"}, Scope: &DataScope{AnyOf: []*DataScope{nil}}}, true)
	if err == nil || !strings.Contains(err.Error(), "组合范围") {
		t.Fatal("client-authored combined scopes were accepted", err)
	}
}

func TestPersonalTokensKeepActionScopesAndRejectCrossProductCeilings(t *testing.T) {
	s, _, req := personalFixture(t)
	roleFor(t, s, "cyan-only", "dev", "cyan", "page.applications", "mcp.access", "jenkins.read", "jenkins.trigger")
	roleFor(t, s, "gold-only", "test-b", "gold", "page.applications", "mcp.access", "jenkins.read", "jenkins.trigger")
	if err := s.PutUser("admin", User{Username: "developer", Roles: []Role{"cyan-only", "gold-only"}}, "", false); err != nil {
		t.Fatal(err)
	}
	req.Actions = []string{"applications.read", "jenkins.read", "jenkins.trigger"}
	req.Limits.Scope = &DataScope{Namespaces: []string{"dev", "test-b"}, Businesses: []string{"cyan", "gold"}}
	if _, _, err := s.CreatePersonal("developer", req); err == nil {
		t.Fatal("token ceiling crossed role boundaries")
	}
	if err := s.PutRole(RoleDefinition{ID: "wide-reader", Name: "read all", Permissions: []string{"page.applications", "mcp.access", "jenkins.read"}}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.PutUser("admin", User{Username: "developer", Roles: []Role{"wide-reader", "cyan-only"}}, "", false); err != nil {
		t.Fatal(err)
	}
	req.Limits.Scope = &DataScope{AllBusinesses: true, AllNamespaces: true}
	_, raw, err := s.CreatePersonal("developer", req)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.ValidatePersonal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !p.AllowsAction("jenkins.read", "k3s-main", "test-b", "gold", "deployment", "gold") || p.AllowsAction("jenkins.trigger", "k3s-main", "test-b", "gold", "deployment", "gold") || !p.AllowsAction("jenkins.trigger", "k3s-main", "dev", "cyan", "deployment", "cyan") {
		t.Fatal("personal token widened an action through read-only roles")
	}
}
