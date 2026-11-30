package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

func personalFixture(t *testing.T) (*Store, string, CreatePersonalToken) {
	t.Helper()
	dir := t.TempDir()
	hash, _ := bcrypt.GenerateFromPassword([]byte("Developer-password-123"), bcrypt.MinCost)
	role := RoleDefinition{ID: "developer", Name: "开发", Permissions: []string{"page.applications", "mcp.access", "logs.read", "jenkins.read", "jenkins.trigger"}, Scope: &DataScope{Namespaces: []string{"dev", "test-b"}, Businesses: []string{"gold"}}}
	b, _ := yaml.Marshal(accountsFile{Users: []User{{Username: "admin", PasswordHash: string(hash), Role: RoleAdmin}, {Username: "developer", PasswordHash: string(hash), Role: role.ID}}, Roles: []RoleDefinition{role}})
	path := filepath.Join(dir, "accounts.yaml")
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	s, e := LoadAccounts(path)
	if e != nil {
		t.Fatal(e)
	}
	pat := filepath.Join(dir, "auth", "personal.json")
	if e = s.EnablePersonalTokens(pat); e != nil {
		t.Fatal(e)
	}
	req := CreatePersonalToken{Name: "工作电脑", ExpiresInDays: 30, Actions: []string{"applications.read", "logs.read", "jenkins.read", "jenkins.trigger"}, Limits: PersonalLimits{Clusters: []string{"k3s-main"}, Scope: &DataScope{Namespaces: []string{"dev"}, Businesses: []string{"gold"}}}}
	return s, pat, req
}
func TestPersonalTokenHashesAndScopeSurviveRestartWithoutSessionBypass(t *testing.T) {
	s, path, req := personalFixture(t)
	record, raw, e := s.CreatePersonal("developer", req)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := s.Validate(raw); ok {
		t.Fatal("personal token accepted as browser session")
	}
	if _, e = s.ValidatePersonal(raw + "x"); e == nil {
		t.Fatal("malformed secret accepted")
	}
	p, e := s.ValidatePersonal(raw)
	if e != nil || !p.Can("jenkins.trigger") {
		t.Fatal(e, p.Actions)
	}
	if !p.Allows("k3s-main", "dev", "gold", "deployment", "goods") || p.Allows("k3s-main", "test-b", "gold", "deployment", "goods") || p.Allows("k3s-main", "dev", "cyan", "deployment", "cyan") || p.Allows("another", "dev", "gold", "deployment", "goods") {
		t.Fatal("token resource ceiling bypassed")
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), raw) || strings.Contains(string(b), strings.Split(raw, "_")[3]) {
		t.Fatal("raw credential persisted")
	}
	list, _ := json.Marshal(s.ListPersonal(record.OwnerID))
	if strings.Contains(string(list), "secretHash") || strings.Contains(string(list), "credentialVersion") {
		t.Fatal("verifier fields leaked")
	}
	restarted, e := LoadAccounts(s.path)
	if e != nil {
		t.Fatal(e)
	}
	if e = restarted.EnablePersonalTokens(path); e != nil {
		t.Fatal(e)
	}
	next, e := restarted.ValidatePersonal(raw)
	if e != nil || next.User.ID != record.OwnerID {
		t.Fatal("stable identity lost", e)
	}
	if e = restarted.RevokePersonal(record.ID, record.OwnerID); e != nil {
		t.Fatal(e)
	}
	again, _ := LoadAccounts(s.path)
	if e = again.EnablePersonalTokens(path); e != nil {
		t.Fatal(e)
	}
	if _, e = again.ValidatePersonal(raw); e == nil {
		t.Fatal("revocation lost on restart")
	}
}
func TestPersonalRoleChangesIntersectTokenWithoutEnlargingIt(t *testing.T) {
	s, _, req := personalFixture(t)
	_, raw, e := s.CreatePersonal("developer", req)
	if e != nil {
		t.Fatal(e)
	}
	r := s.roles["developer"]
	r.Permissions = []string{"page.applications", "mcp.access", "logs.read", "jenkins.read"}
	r.Scope = &DataScope{Namespaces: []string{"dev"}, Businesses: []string{"gold"}}
	if e = s.PutRole(r, false); e != nil {
		t.Fatal(e)
	}
	p, e := s.ValidatePersonal(raw)
	if e != nil || p.Can("jenkins.trigger") {
		t.Fatal("withdrawn permission remained", e)
	}
	r.Permissions = append(r.Permissions, "jenkins.trigger")
	r.Scope = &DataScope{AllNamespaces: true, AllBusinesses: true}
	if e = s.PutRole(r, false); e != nil {
		t.Fatal(e)
	}
	p, e = s.ValidatePersonal(raw)
	if e != nil || p.Allows("k3s-main", "test-b", "gold", "deployment", "goods") {
		t.Fatal("role expansion exceeded token ceiling")
	}
	r.Scope = &DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"gold"}}
	if e = s.PutRole(r, false); e != nil {
		t.Fatal(e)
	}
	p, e = s.ValidatePersonal(raw)
	if e != nil || p.Allows("k3s-main", "dev", "gold", "deployment", "goods") {
		t.Fatal("old role scope cached")
	}
}
func TestPersonalTokenReadOnlyAndApplicationWhitelistCannotEscalate(t *testing.T) {
	s, _, req := personalFixture(t)
	req.Actions = []string{"applications.read", "logs.read"}
	req.Limits.Applications = []ApplicationGrant{{"k3s-main", "dev", "deployment", "goods"}}
	_, raw, e := s.CreatePersonal("developer", req)
	if e != nil {
		t.Fatal(e)
	}
	p, e := s.ValidatePersonal(raw)
	if e != nil || p.Can("jenkins.trigger") || p.Allows("k3s-main", "dev", "gold", "deployment", "iam") {
		t.Fatal("action or application ceiling bypassed")
	}
	if !p.Allows("k3s-main", "dev", "gold", "deployment", "goods") {
		t.Fatal("selected application denied")
	}
	for _, actions := range [][]string{{"applications.read", "node.join"}, {"applications.read", "jenkins.trigger"}, {"applications.read", "approve"}} {
		req.Actions = actions
		if _, _, e = s.CreatePersonal("developer", req); e == nil {
			t.Fatal("invalid token capability accepted", actions)
		}
	}
}
func TestPersonalDisabledAndRecreatedAccountsNeverRecoverOldCredentials(t *testing.T) {
	for _, mode := range []string{"disable", "password", "recreate"} {
		t.Run(mode, func(t *testing.T) {
			s, path, req := personalFixture(t)
			row, raw, e := s.CreatePersonal("developer", req)
			if e != nil {
				t.Fatal(e)
			}
			u := s.users["developer"]
			switch mode {
			case "disable":
				u.Disabled = true
				if e = s.PutUser("admin", u, "", false); e != nil {
					t.Fatal(e)
				}
				u.Disabled = false
				if e = s.PutUser("admin", u, "", false); e != nil {
					t.Fatal(e)
				}
			case "password":
				if e = s.PutUser("admin", u, "Changed-password-123", false); e != nil {
					t.Fatal(e)
				}
			case "recreate":
				if e = s.DeleteUser("admin", "developer"); e != nil {
					t.Fatal(e)
				}
				if e = s.PutUser("admin", u, "Developer-password-123", true); e != nil {
					t.Fatal(e)
				}
				if s.users["developer"].ID == row.OwnerID {
					t.Fatal("deleted account ID reused")
				}
			}
			reload, e := LoadAccounts(s.path)
			if e != nil {
				t.Fatal(e)
			}
			if e = reload.EnablePersonalTokens(path); e != nil {
				t.Fatal(e)
			}
			if _, e = reload.ValidatePersonal(raw); e == nil {
				t.Fatal("old credential recovered")
			}
		})
	}
}
func TestPersonalExpiryAndPersistenceFailuresDenyAccess(t *testing.T) {
	s, path, req := personalFixture(t)
	row, raw, e := s.CreatePersonal("developer", req)
	if e != nil {
		t.Fatal(e)
	}
	s.now = func() time.Time { return row.ExpiresAt }
	if _, e = s.ValidatePersonal(raw); e == nil {
		t.Fatal("expired token accepted")
	}
	s.now = time.Now
	if e = os.Rename(filepath.Dir(path), filepath.Dir(path)+"-away"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.ValidatePersonal(raw); e != ErrPersonalStore {
		t.Fatal("last use storage failure was not fail-closed", e)
	}
}

func TestPasswordResetDoesNotLeaveInvalidTokensOccupyingQuota(t *testing.T) {
	s, _, req := personalFixture(t)
	for i := 0; i < 20; i++ {
		if _, _, e := s.CreatePersonal("developer", req); e != nil {
			t.Fatal(e)
		}
	}
	if _, _, e := s.CreatePersonal("developer", req); e == nil {
		t.Fatal("active quota bypassed")
	}
	u, _ := s.UserByName("developer")
	if e := s.PutUser("admin", u, "New-developer-password-456", false); e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.CreatePersonal("developer", req); e != nil {
		t.Fatal("invalidated tokens occupied active quota", e)
	}
}
