package api

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
)

func auditFixture(t *testing.T) (*Server, string, string) {
	s, admin, limited := accessFixture(t)
	log, err := audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s.audit = log
	t.Cleanup(func() { log.Close() })
	return s, admin, limited
}
func TestOperationAuditLoginSuccessFailureAndLogoutNeverContainCredentials(t *testing.T) {
	s, _, _ := auditFixture(t)
	router := s.Router()
	body := scopeCall(t, router, "", "POST", "/auth/login", `{"username":"admin","password":"Test-password-123"}`, 200)
	var login struct{ Data struct{ Token string } }
	json.Unmarshal([]byte(body), &login)
	scopeCall(t, router, "", "POST", "/auth/login", `{"username":"claimed-user","password":"private-password-marker"}`, 401)
	scopeCall(t, router, login.Data.Token, "DELETE", "/auth/logout", "", 200)
	p, err := s.audit.Search(audit.Filter{Event: "operation"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 3 {
		t.Fatalf("missing login/logout %d", p.Total)
	}
	success, failed, logout := p.Entries[2], p.Entries[1], p.Entries[0]
	if success.Actor != "admin" || success.Action != "auth.login" || success.Result != "ok" || success.StatusCode != 200 || success.RequestID == "" || success.At.IsZero() {
		t.Fatal(success)
	}
	if failed.Actor != "未登录" || failed.AttemptedActor != "claimed-user" || failed.Result != "denied" || logout.Actor != "admin" || logout.Action != "auth.logout" {
		t.Fatal(failed, logout)
	}
	encoded, _ := json.Marshal(p)
	for _, secret := range []string{"Test-password-123", "private-password-marker", login.Data.Token} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("credentials in audit")
		}
	}
}
func TestOperationAuditDenialsAreCapturedBeforePageAuthorization(t *testing.T) {
	s, _, limited := auditFixture(t)
	scopeCall(t, s.Router(), limited, "PUT", "/access/users/admin", `{"password":"do-not-log","role":"admin"}`, 403)
	p, _ := s.audit.Search(audit.Filter{Event: "operation"})
	if p.Total != 1 || p.Entries[0].Actor != "limited" || p.Entries[0].Result != "denied" || p.Entries[0].Target != "admin" {
		t.Fatal(p)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "do-not-log") {
		t.Fatal("password leaked")
	}
}
func TestOperationAuditBodyRemainsReadableAndPanicResultIsFailure(t *testing.T) {
	s, _, _ := auditFixture(t)
	r := gin.New()
	r.Use(s.operationAudit(), gin.Recovery())
	r.PUT("/api/v1/namespaces/:ns/workloads/:kind/:name/resource-changes", func(c *gin.Context) {
		var in map[string]any
		if c.ShouldBindJSON(&in) != nil || in["unrelated"] != "preserved" {
			t.Fatal("middleware consumed request body")
		}
		c.Set("user", "admin")
		panic("synthetic failure")
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/v1/namespaces/dev/workloads/deployment/api/resource-changes", strings.NewReader(`{"unrelated":"preserved","password":"private"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	p, _ := s.audit.Search(audit.Filter{Event: "operation"})
	if w.Code != 500 || p.Total != 1 || p.Entries[0].Result != "failed" {
		t.Fatal(w.Code, p)
	}
}
func TestOperationAuditScopeFilteringDoesNotLoseOlderRowsOrExposeGlobalAccounts(t *testing.T) {
	s, limited, _ := managementFixture(t)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程审计", Permissions: []string{"page.operations", "audit.read"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 140; i++ {
		s.audit.Record(audit.Entry{Event: "operation", Actor: "admin", Action: "application.delete", Namespace: "test-b", Business: "cyan", Target: "deployment/deleted-api", Result: "ok"})
	}
	for i := 0; i < 150; i++ {
		s.audit.Record(audit.Entry{Event: "operation", Actor: "admin", Action: "access.user.update", Result: "ok"})
	}
	body := scopeCall(t, s.Router(), limited, "GET", "/audit?page=2&pageSize=20&event=operation", "", 200)
	var out struct{ Data audit.Page }
	json.Unmarshal([]byte(body), &out)
	if out.Data.Total != 140 || len(out.Data.Entries) != 20 || out.Data.Entries[0].Target != "deployment/deleted-api" {
		t.Fatal(body)
	}
	scopeCall(t, s.Router(), limited, "GET", "/audit?page=1&business=gold", "", 403)
	scopeCall(t, s.Router(), limited, "GET", "/audit?page=1&start=invalid", "", 400)
	scopeCall(t, s.Router(), limited, "GET", "/audit?page=1&pageSize=1000", "", 400)
}
func TestNewMutationRoutesHaveHumanReadableAuditLabels(t *testing.T) {
	s, _, _ := auditFixture(t)
	for _, route := range s.Router().Routes() {
		if route.Method != "POST" && route.Method != "PUT" && route.Method != "DELETE" {
			continue
		}
		if !strings.HasPrefix(route.Path, "/api/v1/") {
			continue
		}
		r := gin.New()
		r.Handle(route.Method, route.Path, func(c *gin.Context) {
			if shouldAuditOperation(c) && operationName(c, auditOperationInput{}).Action == "resource.update" {
				t.Errorf("missing operation label: %s %s", route.Method, route.Path)
			}
		})
		path := route.Path
		for _, part := range strings.Split(path, "/") {
			if strings.HasPrefix(part, ":") {
				path = strings.ReplaceAll(path, part, "example")
			}
		}
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(route.Method, path, nil))
	}
}
