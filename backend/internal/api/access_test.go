package api

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/k8s"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func accessFixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h, _ := bcrypt.GenerateFromPassword([]byte("Test-password-123"), bcrypt.MinCost)
	b, _ := yaml.Marshal(map[string]any{"users": []auth.User{{Username: "admin", Role: auth.RoleAdmin, PasswordHash: string(h)}, {Username: "limited", Role: "limited", PasswordHash: string(h)}}, "roles": []auth.RoleDefinition{{ID: "limited", Name: "节点只读", Permissions: []string{"page.nodes"}}}})
	p := filepath.Join(t.TempDir(), "accounts.yaml")
	os.WriteFile(p, b, 0600)
	store, e := auth.LoadAccounts(p)
	if e != nil {
		t.Fatal(e)
	}
	admin, _, _ := store.Login("admin", "Test-password-123")
	limited, _, _ := store.Login("limited", "Test-password-123")
	return &Server{auth: store, cfg: &config.AppConfig{ClusterID: "test"}, state: &k8s.ClusterState{}}, admin, limited
}
func TestEveryRegisteredEndpointHasPolicy(t *testing.T) {
	s, _, _ := accessFixture(t)
	for _, r := range s.Router().Routes() {
		if !strings.HasPrefix(r.Path, "/api/v1/") || r.Path == "/api/v1/auth/login" {
			continue
		}
		key := r.Method + " " + strings.TrimPrefix(r.Path, "/api/v1")
		if _, ok := accessPolicies[key]; !ok {
			t.Errorf("unmapped endpoint %s", key)
		}
	}
}
func TestAPIRejectsForgedRequests(t *testing.T) {
	s, admin, limited := accessFixture(t)
	r := s.Router()
	for _, tc := range []struct {
		method, path, token string
		status              int
	}{
		{"GET", "/api/v1/access", limited, 403}, {"POST", "/api/v1/access/users", limited, 403}, {"PUT", "/api/v1/access/roles/admin", limited, 403},
		{"GET", "/api/v1/namespaces/test-b/configmaps/a", limited, 403}, {"GET", "/api/v1/namespaces/test-b/pods/a/logs", limited, 403},
		{"POST", "/api/v1/clusters/test/nodes/a/cordon", limited, 403}, {"POST", "/api/v1/clusters/test/jenkins/trigger", limited, 403},
		{"POST", "/api/v1/clusters/test/jenkins/rollback", limited, 403}, {"POST", "/api/v1/jobs/a/retry", limited, 403},
		{"GET", "/api/v1/audit", limited, 403}, {"GET", "/api/v1/auth/me", limited, 200}, {"GET", "/api/v1/access", "", 401}, {"GET", "/api/v1/access", admin, 200},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Errorf("%s %s: %d want %d, %s", tc.method, tc.path, w.Code, tc.status, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "passwordHash") {
			t.Fatal("hash exposed")
		}
	}
}
func TestPageAndOperationAreBothRequired(t *testing.T) {
	s, _, token := accessFixture(t)
	r := gin.New()
	hit := false
	r.POST("/api/v1/clusters/:cid/nodes/:name/cordon", s.authMiddleware(), s.pageAuthorization(), s.requirePerm(auth.PermNodeWrite), func(c *gin.Context) { hit = true; c.Status(204) })
	for _, tc := range []struct {
		perms  []string
		status int
	}{{[]string{"page.nodes"}, 403}, {[]string{"page.nodes", "node.write"}, 204}, {[]string{"page.applications"}, 403}} {
		if e := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "limited", Permissions: tc.perms}, false); e != nil {
			t.Fatal(e)
		}
		hit = false
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/clusters/test/nodes/node/cordon", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		r.ServeHTTP(w, req)
		if w.Code != tc.status || hit != (tc.status == 204) {
			t.Fatalf("wrong authorization %d %v", w.Code, hit)
		}
	}
}
func TestAccountManagementCRUD(t *testing.T) {
	s, admin, _ := accessFixture(t)
	r := s.Router()
	call := func(method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/access"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s -> %d %s", method, path, w.Code, w.Body.String())
		}
		var decoded any
		if e := json.Unmarshal(w.Body.Bytes(), &decoded); e != nil {
			t.Fatal(e)
		}
	}
	call("POST", "/roles", `{"id":"auditors","name":"审计","permissions":["page.operations","audit.read"]}`, 200)
	call("POST", "/users", `{"username":"auditor","displayName":"审计员","password":"Test-auditor-password","role":"auditors"}`, 200)
	call("DELETE", "/roles/auditors", "", 400)
	call("PUT", "/users/auditor", `{"role":"auditors","disabled":true}`, 200)
	call("DELETE", "/users/auditor", "", 200)
	call("DELETE", "/roles/auditors", "", 200)
	call("DELETE", "/users/admin", "", 400)
	call("PUT", "/roles/admin", `{"name":"oops","permissions":[]}`, 400)
}
