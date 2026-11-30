package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func persistentAccounts(t *testing.T) *Store {
	t.Helper()
	s := testAccounts(t)
	if err := s.EnableSessionPersistence(filepath.Join(filepath.Dir(s.path), "data", "auth", "sessions.json")); err != nil {
		t.Fatal(err)
	}
	return s
}
func reopenAccounts(t *testing.T, s *Store) *Store {
	t.Helper()
	next, err := LoadAccounts(s.path)
	if err != nil {
		t.Fatal(err)
	}
	next.SetTTL(s.SessionTTL())
	next.now = s.now
	if err = next.EnableSessionPersistence(s.sessionPath); err != nil {
		t.Fatal(err)
	}
	return next
}
func TestPersistentSessionSurvivesRestartAndLogoutDoesNot(t *testing.T) {
	s := persistentAccounts(t)
	token, _, err := s.Login("admin", "Test-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(s.sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), "Test-admin-password") || strings.Contains(string(raw), s.users["admin"].PasswordHash) {
		t.Fatal("session file contains authentication secrets")
	}
	info, _ := os.Stat(s.sessionPath)
	dir, _ := os.Stat(filepath.Dir(s.sessionPath))
	if info.Mode().Perm() != 0600 || dir.Mode().Perm() != 0700 {
		t.Fatal("private session permissions")
	}
	next := reopenAccounts(t, s)
	if u, ok := next.Validate(token); !ok || u.Username != "admin" {
		t.Fatal("restart invalidated a live session")
	}
	if err = next.Logout(token); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopenAccounts(t, next).Validate(token); ok {
		t.Fatal("logged out token came back after restart")
	}
}
func TestPersistentSessionsExpireAndRenewAcrossRestart(t *testing.T) {
	s := persistentAccounts(t)
	now := time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.SetTTL(time.Hour)
	token, _, err := s.Login("admin", "Test-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	if _, ok := s.Validate(token); !ok {
		t.Fatal("valid token expired")
	}
	now = now.Add(31 * time.Minute)
	next := reopenAccounts(t, s)
	if _, ok := next.Validate(token); !ok {
		t.Fatal("renewal was not persisted")
	}
	now = now.Add(2 * time.Hour)
	expired := reopenAccounts(t, next)
	if _, ok := expired.Validate(token); ok {
		t.Fatal("expired token restored")
	}
}
func TestAccountChangesRemainAuthoritativeAfterRestart(t *testing.T) {
	for _, change := range []string{"password", "disabled", "role", "deleted", "role-permissions"} {
		t.Run(change, func(t *testing.T) {
			s := persistentAccounts(t)
			u := User{Username: "member", Role: RoleViewer}
			if err := s.PutUser("admin", u, "Test-member-password", true); err != nil {
				t.Fatal(err)
			}
			token, _, err := s.Login("member", "Test-member-password")
			if err != nil {
				t.Fatal(err)
			}
			// Change the account file through another Store to also test externally
			// managed account updates, without relying on an in-memory token deletion.
			accounts, err := LoadAccounts(s.path)
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "password":
				err = accounts.PutUser("admin", u, "Test-replaced-password", false)
			case "disabled":
				u.Disabled = true
				err = accounts.PutUser("admin", u, "", false)
			case "role":
				u.Role = RoleOperator
				err = accounts.PutUser("admin", u, "", false)
			case "deleted":
				err = accounts.DeleteUser("admin", "member")
			case "role-permissions":
				if err = accounts.PutRole(RoleDefinition{ID: "scoped", Name: "Scoped", Permissions: []string{"page.applications"}, Scope: &DataScope{Namespaces: []string{"dev"}, Businesses: []string{"gold"}}}, true); err != nil {
					t.Fatal(err)
				}
				u.Role = "scoped"
				if err = accounts.PutUser("admin", u, "", false); err != nil {
					t.Fatal(err)
				}
				// Issue a fresh token for the new role, then alter only its capabilities.
				s = LoadForPersistentTest(t, s.path, s.sessionPath)
				token, _, err = s.Login("member", "Test-member-password")
				if err != nil {
					t.Fatal(err)
				}
				accounts, err = LoadAccounts(s.path)
				if err != nil {
					t.Fatal(err)
				}
				err = accounts.PutRole(RoleDefinition{ID: "scoped", Name: "Scoped", Permissions: []string{"page.workloads"}, Scope: &DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			next := reopenAccounts(t, s)
			_, valid := next.Validate(token)
			if valid != (change == "role-permissions") {
				t.Fatal("stale identity after account change", change, valid)
			}
			if change == "role-permissions" && (!next.Can("member", "page.workloads") || next.Can("member", "page.applications") || next.Scope("member").AllowsNamespace("dev")) {
				t.Fatal("restored session retained stale permissions")
			}
		})
	}
}
func LoadForPersistentTest(t *testing.T, accounts, path string) *Store {
	t.Helper()
	s, err := LoadAccounts(accounts)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnableSessionPersistence(path); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSessionStorageFailuresDoNotMintTokensOrFakeLogout(t *testing.T) {
	s := persistentAccounts(t)
	token, _, err := s.Login("admin", "Test-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	original := s.sessionPath
	s.sessionPath = filepath.Dir(original) // rename of a file over a directory must fail, even as root.
	count := len(s.sessions)
	other, _, err := s.Login("admin", "Test-admin-password")
	if !errors.Is(err, ErrSessionPersistence) || other != "" || len(s.sessions) != count {
		t.Fatal("login succeeded without persistence", err)
	}
	if err = s.Logout(token); !errors.Is(err, ErrSessionPersistence) {
		t.Fatal("logout was falsely acknowledged", err)
	}
	if _, ok := s.Validate(token); !ok {
		t.Fatal("temporary persistence failure forced logout")
	}
	s.sessionPath = original
	if err = s.Logout(token); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopenAccounts(t, s).Validate(token); ok {
		t.Fatal("logout did not persist after recovery")
	}
}
func TestInvalidSessionFilesFailClosed(t *testing.T) {
	for _, data := range []string{`{`, `{"version":2,"sessions":{}}`, `{"version":1}`} {
		s := testAccounts(t)
		path := filepath.Join(filepath.Dir(s.path), "sessions.json")
		os.WriteFile(path, []byte(data), 0600)
		if err := s.EnableSessionPersistence(path); err == nil {
			t.Fatal("accepted corrupt session store")
		}
	}
}

func TestPersistentSessionsRemainIndependentAcrossAccountsAndDevices(t *testing.T) {
	s := persistentAccounts(t)
	if err := s.PutUser("admin", User{Username: "member", Role: RoleViewer}, "Test-member-password", true); err != nil {
		t.Fatal(err)
	}
	first, _, err := s.Login("admin", "Test-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.Login("admin", "Test-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	member, _, err := s.Login("member", "Test-member-password")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Logout(first); err != nil {
		t.Fatal(err)
	}
	next := reopenAccounts(t, s)
	if _, ok := next.Validate(first); ok {
		t.Fatal("logout did not revoke its own device")
	}
	for _, token := range []string{second, member} {
		if _, ok := next.Validate(token); !ok {
			t.Fatal("logout revoked an unrelated session")
		}
	}
	if err = next.PutUser("admin", User{Username: "member", Role: RoleViewer, Disabled: true}, "", false); err != nil {
		t.Fatal(err)
	}
	next = reopenAccounts(t, next)
	if _, ok := next.Validate(member); ok {
		t.Fatal("disabled account remained active")
	}
	if _, ok := next.Validate(second); !ok {
		t.Fatal("disabling another account revoked administrator")
	}
}
