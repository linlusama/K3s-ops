package auth

import (
	"encoding/json"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testAccounts(t *testing.T) *Store {
	t.Helper()
	h, e := bcrypt.GenerateFromPassword([]byte("Test-admin-password"), bcrypt.MinCost)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := yaml.Marshal(accountsFile{Users: []User{{Username: "admin", Role: RoleAdmin, PasswordHash: string(h)}}})
	path := filepath.Join(t.TempDir(), "accounts.yaml")
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	s, e := LoadAccounts(path)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestAccessPersistenceAndRevocation(t *testing.T) {
	s := testAccounts(t)
	r := RoleDefinition{ID: "ops-read", Name: "节点观察", Permissions: []string{"page.nodes"}}
	if e := s.PutRole(r, true); e != nil {
		t.Fatal(e)
	}
	u := User{Username: "member", DisplayName: "成员", Role: r.ID}
	if e := s.PutUser("admin", u, "Test-member-password", true); e != nil {
		t.Fatal(e)
	}
	token, _, e := s.Login(u.Username, "Test-member-password")
	if e != nil {
		t.Fatal(e)
	}
	if !s.Can(u.Username, "page.nodes") || s.Can(u.Username, "node.write") {
		t.Fatal("permissions")
	}
	r.Permissions = []string{"page.applications"}
	if e = s.PutRole(r, false); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.Validate(token); !ok {
		t.Fatal("role change should retain identity")
	}
	if s.Can(u.Username, "page.nodes") || !s.Can(u.Username, "page.applications") {
		t.Fatal("stale permissions")
	}
	reloaded, e := LoadAccounts(s.path)
	if e != nil {
		t.Fatal(e)
	}
	if !reloaded.Can(u.Username, "page.applications") {
		t.Fatal("lost persistence")
	}
	b, _ := json.Marshal(s.Users())
	if strings.Contains(string(b), "passwordHash") || strings.Contains(string(b), "$2") {
		t.Fatal("hash exposed")
	}
	mode, _ := os.Stat(s.path)
	if mode.Mode().Perm() != 0600 {
		t.Fatal("permissions on file")
	}
	if e = s.DeleteRole(r.ID); e == nil {
		t.Fatal("deleted assigned role")
	}
	if e = s.PutUser("admin", u, "Test-replaced-password", false); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.Validate(token); ok {
		t.Fatal("password reset did not revoke")
	}
	if _, _, e = s.Login(u.Username, "Test-member-password"); e == nil {
		t.Fatal("old password accepted")
	}
	token, _, e = s.Login(u.Username, "Test-replaced-password")
	if e != nil {
		t.Fatal(e)
	}
	u.Disabled = true
	if e = s.PutUser("admin", u, "", false); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.Validate(token); ok {
		t.Fatal("disabled session valid")
	}
	if _, _, e = s.Login(u.Username, "Test-replaced-password"); e == nil {
		t.Fatal("disabled account login")
	}
	if e = s.DeleteUser("admin", u.Username); e != nil {
		t.Fatal(e)
	}
	if e = s.DeleteRole(r.ID); e != nil {
		t.Fatal(e)
	}
}
func TestAccessGuardrails(t *testing.T) {
	s := testAccounts(t)
	for _, perms := range [][]string{{"access.manage"}, {"page.access"}, {"fake"}, {"page.nodes", "page.nodes"}, {"node.write"}, {"page.applications", "jenkins.trigger"}} {
		if e := s.PutRole(RoleDefinition{ID: "custom", Name: "test", Permissions: perms}, true); e == nil {
			t.Fatalf("accepted invalid permissions %v", perms)
		}
	}
	if e := s.PutRole(RoleDefinition{ID: RoleAdmin, Name: "hijacked"}, false); e == nil {
		t.Fatal("builtin changed")
	}
	if e := s.DeleteRole(RoleAdmin); e == nil {
		t.Fatal("builtin deleted")
	}
	if e := s.DeleteUser("admin", "admin"); e == nil {
		t.Fatal("self deleted")
	}
	if e := s.DeleteUser("other", "admin"); e == nil {
		t.Fatal("last admin deleted")
	}
	if e := s.PutUser("other", User{Username: "admin", Role: RoleViewer}, "", false); e == nil {
		t.Fatal("last admin demoted")
	}
	if e := s.PutUser("admin", User{Username: "bad", Role: "missing"}, "Test-member-password", true); e == nil {
		t.Fatal("unknown role")
	}
	if e := s.PutUser("admin", User{Username: "bad", Role: RoleViewer}, "short", true); e == nil {
		t.Fatal("weak password")
	}
	// A persistence failure cannot partially change effective permissions.
	r := RoleDefinition{ID: "custom", Name: "test", Permissions: []string{"page.nodes"}}
	s.path = filepath.Join(t.TempDir(), "missing", "accounts.yaml")
	if e := s.PutRole(r, true); e == nil {
		t.Fatal("expected persistence failure")
	}
	if _, ok := s.roles[r.ID]; ok {
		t.Fatal("published failed transaction")
	}
}
func TestBuiltinsHaveUniquePermissions(t *testing.T) {
	for _, r := range builtinRoles() {
		seen := map[string]bool{}
		for _, p := range r.Permissions {
			if seen[p] {
				t.Fatalf("duplicate %s", p)
			}
			seen[p] = true
		}
		if r.ID == RoleViewer && seen["jenkins.trigger"] {
			t.Fatal("viewer can write")
		}
	}
}

func TestScopePersistenceAndDefensiveCopies(t *testing.T) {
	s := testAccounts(t)
	scope := &DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}
	role := RoleDefinition{ID: "cyan-test", Name: "课程测试", Permissions: []string{"page.applications", "page.nodes"}, Scope: scope}
	if e := s.PutRole(role, true); e != nil {
		t.Fatal(e)
	}
	if e := s.PutUser("admin", User{Username: "cyan-user", Role: role.ID}, "Test-member-password", true); e != nil {
		t.Fatal(e)
	}
	scope.Businesses[0] = "gold"
	actual := s.Scope("cyan-user")
	if !actual.AllowsBusiness("cyan") || actual.AllowsBusiness("gold") || actual.AllowsNamespace("test-a") {
		t.Fatal(actual)
	}
	actual.Namespaces[0] = "test-a"
	if !s.Scope("cyan-user").AllowsNamespace("test-b") {
		t.Fatal("mutable scope escaped")
	}
	reloaded, e := LoadAccounts(s.path)
	if e != nil {
		t.Fatal(e)
	}
	if !reloaded.Scope("cyan-user").AllowsBusiness("cyan") || reloaded.Can("cyan-user", "page.nodes") || !reloaded.Can("cyan-user", "page.applications") {
		t.Fatal("scope/effective permissions lost on reload")
	}
	if s.Scope("admin").Restricted() {
		t.Fatal("legacy administrator changed")
	}
	empty := &DataScope{}
	if empty.AllowsBusiness("cyan") || empty.AllowsNamespace("test-b") {
		t.Fatal("empty selection allows all")
	}
	for _, bad := range []*DataScope{{Namespaces: []string{"test-b", "test-b"}}, {Namespaces: []string{"../test-b"}}, {Businesses: []string{"*"}}} {
		role.Scope = bad
		if s.PutRole(role, false) == nil {
			t.Fatal("invalid scope accepted")
		}
	}
}
