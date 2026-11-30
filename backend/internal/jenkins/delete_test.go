package jenkins

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeletePipelineChecksDisabledSnapshotQueueAndUncertainResponse(t *testing.T) {
	const job = "SHOPAPP/DEV-EXAMPLE-API-BE-K8S"
	const raw = `<flow-definition><description>application</description><disabled>true</disabled><definition><sandbox>true</sandbox></definition></flow-definition>`
	for _, mode := range []string{"success", "uncertain-success", "denied", "queued", "drift"} {
		t.Run(mode, func(t *testing.T) {
			posts, exists := 0, true
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if user, token, ok := r.BasicAuth(); !ok || user != "user" || token != "token" {
					t.Error("missing configured token authentication")
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/config.xml") && r.Method == "GET":
					if !exists {
						http.NotFound(w, r)
						return
					}
					if mode == "drift" {
						fmt.Fprint(w, strings.Replace(raw, "application", "changed", 1))
					} else {
						fmt.Fprint(w, raw)
					}
				case strings.HasSuffix(r.URL.Path, "/api/json"):
					fmt.Fprintf(w, `{"inQueue":%t,"lastBuild":null}`, mode == "queued")
				case strings.HasSuffix(r.URL.Path, "/doDelete") && r.Method == "POST":
					posts++
					if mode == "denied" {
						w.WriteHeader(403)
						return
					}
					exists = false
					if mode == "uncertain-success" {
						w.WriteHeader(503)
					} else {
						w.WriteHeader(302)
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := New(server.URL, "user", "token")
			err := client.DeletePipeline(job, raw)
			if mode == "success" || mode == "uncertain-success" {
				if err != nil || exists || posts != 1 {
					t.Fatalf("delete not reconciled: %v, exists=%t, posts=%d", err, exists, posts)
				}
				if err := client.DeletePipeline(job, raw); err != nil || posts != 1 {
					t.Fatal("repeated the delete mutation", err)
				}
			} else {
				if err == nil || !exists {
					t.Fatal("unsafe cleanup accepted")
				}
				if mode != "denied" && posts != 0 {
					t.Fatal("mutation before validation")
				}
				if mode == "denied" && !strings.Contains(err.Error(), "Item/Delete") {
					t.Fatal("missing actionable permission error", err)
				}
			}
			for _, target := range []string{"SHOPAPP", "SHOPAPP/DEV-EXAMPLE-API-BE-K8S/CHILD", "../SHOPAPP"} {
				if client.DeletePipeline(target, raw) == nil {
					t.Fatal("accepted a non-leaf target")
				}
			}
			if client.DeletePipeline(job, strings.Replace(raw, "true</disabled>", "false</disabled>", 1)) == nil {
				t.Fatal("deleted an enabled pipeline")
			}
		})
	}
}
