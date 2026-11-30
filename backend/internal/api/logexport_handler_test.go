package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func exportUpstream(t *testing.T, reads *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if !strings.Contains(r.URL.Path, "/namespaces/test-b/pods/cyan-api-pod/log") {
			t.Error("unauthorized log request", r.URL.Path)
		}
		if r.URL.Query().Get("timestamps") != "true" || r.URL.Query().Get("sinceTime") == "" {
			t.Error("missing query bounds", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "2026-11-19T08:00:00Z INFO userId=1 ready\n2026-11-19T08:00:01Z ERROR userId=2 request failed\n2026-11-19T08:00:01Z 	at com.example.Task.run(Task.java:1)\n")
	}))
}

func TestLogExportStreamsAttachmentWithScopeAndValidation(t *testing.T) {
	s, token := scopeFixture(t)
	var reads atomic.Int32
	upstream := exportUpstream(t, &reads)
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	r := s.Router()
	base := "/clusters/test/observability/logs/export?source=test-b%2Fdeployment%2Fcyan-api&range=custom&start=2026-11-19T00:00:00Z&end=2026-11-19T23:59:59Z"
	// 未登录拒绝。
	scopeCall(t, r, "", "GET", base, "", 401)
	// 越权目标与非法参数在读取 Kubernetes 前拒绝。
	before := reads.Load()
	scopeCall(t, r, token, "GET", "/clusters/test/observability/logs/export?source=test-b%2Fdeployment%2Fgold-api&range=custom&start=2026-11-19T00:00:00Z&end=2026-11-19T23:59:59Z", "", 404)
	scopeCall(t, r, token, "GET", base+"&ns=test-a", "", 403)
	for _, suffix := range []string{"&level=INVALID", "&fields=bad", "&previous=other"} {
		scopeCall(t, r, token, "GET", base+suffix, "", 400)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/observability/logs/export?source=test-b%2Fdeployment%2Fcyan-api&range=100d", "", 400)
	if reads.Load() != before {
		t.Fatal("invalid export reached Kubernetes")
	}
	// 无 page.observability 的角色被拦。
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "观测只读", Permissions: []string{"page.observability"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false)
	scopeCall(t, r, token, "GET", base, "", 403)
	// 恢复完整权限后可导出。
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程 test-b", Permissions: append([]string{}, allPermissionIDs()...), Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false)
	scopeCallExport(t, r, token, base, 200)
}

func allPermissionIDs() []string {
	perms := []string{}
	for _, p := range auth.Capabilities() {
		perms = append(perms, p.ID)
	}
	return perms
}

func scopeCallExport(t *testing.T, r http.Handler, token, path string, want int) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/v1"+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("GET %s -> %d want %d: %s", path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}

func TestLogExportWritesHeaderSectionsAndFilteredLines(t *testing.T) {
	s, token := scopeFixture(t)
	var reads atomic.Int32
	upstream := exportUpstream(t, &reads)
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	r := s.Router()
	path := "/api/v1/clusters/test/observability/logs/export?source=test-b%2Fdeployment%2Fcyan-api&range=custom&start=2026-11-19T00:00:00Z&end=2026-11-19T23:59:59Z&level=ERROR&keyword=failed"
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("export -> %d: %s", w.Code, w.Body.String())
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "logs_test-b_cyan-api_") || !strings.HasSuffix(cd, ".log") {
		t.Fatalf("attachment filename missing: %q", cd)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type: %q", ct)
	}
	body := w.Body.String()
	for _, want := range []string{"# k3s-ops 日志导出", "# 应用: test-b/deployment/cyan-api", "# 时间窗: 2026-11-19T00:00:00Z ~ 2026-11-19T23:59:59Z", "# 筛选: 关键词=failed · 级别=ERROR", "===== cyan-api-pod / app =====", "ERROR userId=2 request failed", "at com.example.Task.run", "# ---- 导出结束 ----", "# 导出行数: 2 行"} {
		if !strings.Contains(body, want) {
			t.Fatalf("export body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "INFO userId=1 ready") {
		t.Fatal("filtered-out line leaked into export")
	}
	// 实例日志路径：仅命名空间+Pod 也能定位工作负载。
	req = httptest.NewRequest("GET", "/api/v1/clusters/test/observability/logs/export?ns=test-b&pod=cyan-api-pod&range=custom&start=2026-11-19T00:00:00Z&end=2026-11-19T23:59:59Z", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "===== cyan-api-pod / app =====") {
		t.Fatalf("pod-only export failed: %d %s", w.Code, w.Body.String())
	}
}

func TestLogExportTruncatesAtLineBudget(t *testing.T) {
	s, token := scopeFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		for i := 0; i < maxExportLines+500; i++ {
			b.WriteString("2026-11-19T08:00:00Z INFO noise line\n")
		}
		w.Write([]byte(b.String()))
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	req := httptest.NewRequest("GET", "/api/v1/clusters/test/observability/logs/export?source=test-b%2Fdeployment%2Fcyan-api&range=custom&start=2026-11-19T00:00:00Z&end=2026-11-19T23:59:59Z", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "# 截断: 达到行数或体积上限") {
		t.Fatalf("truncation not disclosed: %d %.300s", w.Code, body)
	}
	if got := strings.Count(body, "INFO noise line"); got != maxExportLines {
		t.Fatalf("exported %d lines, want budget %d", got, maxExportLines)
	}
}
