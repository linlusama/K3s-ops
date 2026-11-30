package auth

import "testing"

func TestEnvironmentTokenActionsRequireReadAndRestartWithoutExpandingExistingTokens(t *testing.T) {
	s, _, req := personalFixture(t)
	before, raw, err := s.CreatePersonal("admin", req)
	if err != nil {
		t.Fatal(err)
	}
	for _, actions := range [][]string{{"applications.read", "applications.configure"}, {"applications.read", "config.read", "applications.configure"}, {"applications.read", "applications.configure", "pods.restart"}} {
		req.Actions = actions
		if _, _, err := s.CreatePersonal("admin", req); err == nil {
			t.Fatal("accepted incomplete environment permissions")
		}
	}
	req.Actions = []string{"applications.read", "config.read", "applications.configure", "pods.restart"}
	if _, _, err := s.CreatePersonal("admin", req); err != nil {
		t.Fatal(err)
	}
	p, err := s.ValidatePersonal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if p.Token.ID != before.ID || p.Can("applications.configure") || p.Can("config.read") || p.Can("pods.restart") {
		t.Fatal("existing token expanded")
	}
	if _, _, err := s.CreatePersonal("developer", req); err == nil {
		t.Fatal("token creation expanded developer role")
	}
}
