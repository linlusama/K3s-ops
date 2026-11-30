package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEnvironmentAndLogDiagnosisToolsRoundTripAndMutationAnnotations(t *testing.T) {
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/environment-plans") {
			var body EnvironmentPlanInput
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Changes[0].Resource != "mysql-auth" || body.Changes[0].Source != "secret" {
				t.Error("lost environment change")
			}
		}
		if strings.HasSuffix(r.URL.Path, "/log-diagnosis") && r.URL.Query().Get("keyword") != "failed" {
			t.Error("lost diagnosis filter")
		}
		fmt.Fprint(w, `{"data":{"ok":true}}`)
	}))
	defer upstream.Close()
	c, err := NewClient(Profile{Server: upstream.URL}, "ops_pat_"+strings.Repeat("a", 24)+"_"+strings.Repeat("b", 64))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := ToolServer(c, "1.1.0").Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name == "environment_apply" && (tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint || !tool.Annotations.IdempotentHint) {
			t.Fatal("missing write annotations")
		}
		if (tool.Name == "environment_get" || tool.Name == "logs_diagnose") && !tool.Annotations.ReadOnlyHint {
			t.Fatal("missing read annotation")
		}
	}
	target := map[string]any{"clusterId": "k3s-main", "namespace": "dev", "kind": "deployment", "name": "gold"}
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"environment_get", map[string]any{"target": target}},
		{"environment_plan", map[string]any{"target": target, "revision": "r1", "reason": "change database auth reference", "changes": []map[string]any{{"container": "app", "name": "DB_PASSWORD", "source": "secret", "resource": "mysql-auth", "key": "password"}}}},
		{"environment_apply", map[string]any{"planId": "env_" + strings.Repeat("a", 32), "requestId": "env-request-12345"}},
		{"environment_stop_waiting", map[string]any{"id": "env_" + strings.Repeat("a", 32)}},
		{"logs_diagnose", map[string]any{"target": target, "keyword": "failed", "range": "5m"}},
	} {
		out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: call.name, Arguments: call.args})
		if err != nil || out.IsError {
			t.Fatalf("%s: %v %v", call.name, out, err)
		}
	}
	if len(paths) != 5 || !strings.HasSuffix(paths[2], "/environment-changes") || !strings.HasSuffix(paths[4], "/log-diagnosis") {
		t.Fatal(paths)
	}
}
