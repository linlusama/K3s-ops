package mcpbridge

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestProtocolRoundTripScopesErrorsAndNoCredentialOutput(t *testing.T) {
	token := "ops_pat_" + strings.Repeat("a", 24) + "_" + strings.Repeat("b", 64)
	var calls atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("credential missing")
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/automation/whoami":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"user": "developer", "accidentalCredential": token}})
		case "/api/v1/automation/page-actions":
			if r.URL.Query().Get("page") != "workloads" {
				t.Error("page filter not passed")
			}
			fmt.Fprint(w, `{"data":{"actions":[{"id":"GET /namespaces/:ns/workloads"}]}}`)
		case "/api/v1/namespaces/dev/workloads":
			if r.Method != http.MethodGet || r.URL.Query().Get("kind") != "deployment" {
				t.Error("incorrect page request")
			}
			fmt.Fprint(w, `{"data":[{"name":"fixture-workload"}]}`)
		case "/api/v1/automation/apps/dev/deployment/gold/logs":
			if r.URL.Query().Get("clusterId") != "k3s" || r.URL.Query().Get("fields") != "[{\"key\":\"orderId\",\"operator\":\"equals\",\"value\":\"123\"}]" {
				t.Error("lost target or filter")
			}
			fmt.Fprint(w, `{"data":{"lines":["ok"]}}`)
		default:
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"type":"RESOURCE_SCOPE_DENIED","message":"not authorized"}}`)
		}
	}))
	defer api.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}), 0600)
	c, e := NewClient(Profile{Server: api.URL, CAFile: ca}, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	ss, e := ToolServer(c, "test").Connect(ctx, st, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	cs, e := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, ct, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	list, e := cs.ListTools(ctx, nil)
	if e != nil {
		t.Fatalf("tools: %v %v", list, e)
	}
	registered := map[string]bool{}
	for _, tool := range list.Tools {
		registered[tool.Name] = true
		if tool.Name == "release_execute" && (tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint || !tool.Annotations.IdempotentHint) {
			t.Fatal("write annotation missing")
		}
	}
	for _, name := range []string{"ops_whoami", "ops_page_actions", "ops_page_call", "logs_search", "release_execute"} {
		if !registered[name] {
			t.Fatalf("missing tool %s", name)
		}
	}
	out, e := cs.CallTool(ctx, &mcp.CallToolParams{Name: "ops_whoami", Arguments: map[string]any{}})
	if e != nil || out.IsError {
		t.Fatalf("whoami %v %v", out, e)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), token) {
		t.Fatal("credential leaked")
	}
	out, e = cs.CallTool(ctx, &mcp.CallToolParams{Name: "logs_search", Arguments: map[string]any{"target": map[string]any{"clusterId": "k3s", "namespace": "dev", "kind": "deployment", "name": "gold"}, "fields": []map[string]any{{"key": "orderId", "operator": "equals", "value": "123"}}}})
	if e != nil || out.IsError {
		t.Fatalf("logs: %v %v", out, e)
	}
	out, e = cs.CallTool(ctx, &mcp.CallToolParams{Name: "apps_list", Arguments: map[string]any{}})
	if e != nil || !out.IsError {
		t.Fatal("403 must be a tool error")
	}
	out, e = cs.CallTool(ctx, &mcp.CallToolParams{Name: "ops_page_actions", Arguments: map[string]any{"page": "workloads"}})
	if e != nil || out.IsError {
		t.Fatalf("page discovery failed: %v %v", out, e)
	}
	out, e = cs.CallTool(ctx, &mcp.CallToolParams{Name: "ops_page_call", Arguments: map[string]any{
		"action": "GET /namespaces/:ns/workloads",
		"params": map[string]string{"ns": "dev"},
		"query":  map[string]string{"kind": "deployment"},
	}})
	if e != nil || out.IsError {
		t.Fatalf("page request failed: %v %v", out, e)
	}
	b, _ = json.Marshal(out)
	if !strings.Contains(string(b), "fixture-workload") {
		t.Fatal("page response lost its list data")
	}
	before := calls.Load()
	out, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "app_get", Arguments: map[string]any{"target": map[string]any{"clusterId": "k3s", "namespace": "../dev", "kind": "deployment", "name": "gold"}}})
	if !out.IsError || calls.Load() != before {
		t.Fatal("invalid target reached HTTP")
	}
	out, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "ops_page_call", Arguments: map[string]any{
		"action": "GET /namespaces/:ns/workloads", "params": map[string]string{"ns": ""},
	}})
	if !out.IsError || calls.Load() != before {
		t.Fatal("page call with a missing path parameter reached HTTP")
	}
}
func TestLocalProfileAndRedirectBoundaries(t *testing.T) {
	token := "ops_pat_" + strings.Repeat("a", 24) + "_" + strings.Repeat("b", 64)
	for _, base := range []string{"ftp://localhost", "http://a/x", "https://a/x", "https://user:pass@a", "https://a?token=x"} {
		if _, e := NewClient(Profile{Server: base}, token); e == nil {
			t.Fatalf("accepted %s", base)
		}
	}
	var captured atomic.Int32
	dst := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { captured.Add(1) }))
	defer dst.Close()
	src := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dst.URL, 302) }))
	defer src.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: src.Certificate().Raw}), 0600)
	c, _ := NewClient(Profile{Server: src.URL, CAFile: ca}, token)
	if _, e := c.Call(context.Background(), "GET", "/whoami", nil, nil); e == nil || captured.Load() != 0 {
		t.Fatal("followed redirect")
	}
	profile := filepath.Join(t.TempDir(), "profile.json")
	if e := WritePrivate(profile, []byte(`{"server":"https://ops"}`)); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadProfile(profile); e != nil {
		t.Fatal(e)
	}
	os.Chmod(profile, 0644)
	if _, e := ReadProfile(profile); e == nil {
		t.Fatal("public-readable profile accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	os.Symlink(profile, link)
	if _, e := ReadProfile(link); e == nil {
		t.Fatal("credential symlink accepted")
	}
}

func TestHTTPClientUsesSameAuthenticationAndNeverRequiresCA(t *testing.T) {
	token := "ops_pat_" + strings.Repeat("a", 24) + "_" + strings.Repeat("b", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/automation/whoami" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("HTTP auth/path changed")
		}
		fmt.Fprint(w, `{"data":{"user":"developer"}}`)
	}))
	defer server.Close()
	client, e := NewClient(Profile{Server: server.URL, CAFile: "/missing/old-ca.pem"}, token)
	if e != nil {
		t.Fatal(e)
	}
	out, e := client.Call(context.Background(), "GET", "/whoami", nil, nil)
	if e != nil || out["user"] != "developer" {
		t.Fatalf("%v %v", out, e)
	}
}
