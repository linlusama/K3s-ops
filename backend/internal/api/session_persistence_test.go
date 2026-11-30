package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/k8s"
)

func TestBearerAndCookieSessionSurviveNewServerAndLogoutRemainsRevoked(t *testing.T) {
	root := t.TempDir()
	accounts := filepath.Join(root, "accounts.yaml")
	sessions := filepath.Join(root, "auth", "sessions.json")
	hash, _ := bcrypt.GenerateFromPassword([]byte("Test-persistent-password"), bcrypt.MinCost)
	raw, _ := yaml.Marshal(map[string]any{"users": []auth.User{{Username: "admin", Role: auth.RoleAdmin, PasswordHash: string(hash)}}})
	if err := os.WriteFile(accounts, raw, 0600); err != nil {
		t.Fatal(err)
	}
	start := func() *Server {
		store, err := auth.LoadAccounts(accounts)
		if err != nil {
			t.Fatal(err)
		}
		store.SetTTL(90 * time.Second)
		if err = store.EnableSessionPersistence(sessions); err != nil {
			t.Fatal(err)
		}
		return &Server{auth: store, cfg: &config.AppConfig{ClusterID: "test"}, state: &k8s.ClusterState{}}
	}
	server := start()
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "https://ops.test/api/v1/auth/login", strings.NewReader(`{"username":"admin","password":"Test-persistent-password"}`))
	req.Header.Set("Content-Type", "application/json")
	server.Router().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("login status=%d", w.Code)
	}
	var response struct{ Data struct{ Token string } }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.Data.Token == "" {
		t.Fatal("missing login token")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].MaxAge != 90 {
		t.Fatal("session cookie attributes or configured lifetime not respected")
	}
	for i := 0; i < 2; i++ {
		server = start()
		for _, cookieOnly := range []bool{false, true} {
			r := httptest.NewRequest("GET", "http://ops.test/api/v1/auth/me", nil)
			if cookieOnly {
				r.AddCookie(cookies[0])
			} else {
				r.Header.Set("Authorization", "Bearer "+response.Data.Token)
			}
			out := httptest.NewRecorder()
			server.Router().ServeHTTP(out, r)
			if out.Code != 200 {
				t.Fatalf("restart lost session, cookieOnly=%t status=%d", cookieOnly, out.Code)
			}
			renewed := out.Result().Cookies()
			if len(renewed) != 1 || renewed[0].MaxAge != 90 || !renewed[0].HttpOnly {
				t.Fatal("cookie channel did not renew with the server session")
			}
		}
	}
	logout := httptest.NewRequest("DELETE", "http://ops.test/api/v1/auth/logout", nil)
	logout.AddCookie(cookies[0])
	out := httptest.NewRecorder()
	server.Router().ServeHTTP(out, logout)
	if out.Code != 200 {
		t.Fatal("logout failed")
	}
	server = start()
	for _, cookieOnly := range []bool{false, true} {
		r := httptest.NewRequest("GET", "http://ops.test/api/v1/auth/me", nil)
		if cookieOnly {
			r.AddCookie(cookies[0])
		} else {
			r.Header.Set("Authorization", "Bearer "+response.Data.Token)
		}
		out = httptest.NewRecorder()
		server.Router().ServeHTTP(out, r)
		if out.Code != 401 {
			t.Fatal("revoked session restored after restart")
		}
	}
}
