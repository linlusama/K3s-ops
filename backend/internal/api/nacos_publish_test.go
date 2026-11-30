package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/nacos"
)

func TestNacosCreationRefusesOverwriteAndCanBeRolledBack(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	admin, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	contents := map[string]string{"existing.yaml": "unchanged"}
	newReads := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		r.ParseForm()
		if r.URL.Path == "/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"token"}`)
			return
		}
		if r.URL.Path != "/v1/cs/configs" {
			http.NotFound(w, r)
			return
		}
		id := r.Form.Get("dataId")
		switch r.Method {
		case "GET":
			if id == "new.yaml" && contents[id] != "" {
				newReads++
				if newReads < 3 {
					http.NotFound(w, r)
					return
				}
			}
			content, ok := contents[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, content)
		case "POST":
			contents[id] = r.Form.Get("content")
			fmt.Fprint(w, "true")
		case "DELETE":
			delete(contents, id)
			fmt.Fprint(w, "true")
		}
	}))
	t.Cleanup(upstream.Close)
	s.nacos = &nacos.Registry{Instances: []*nacos.Instance{nacos.NewInstance("test", "2.5.3", upstream.URL, "admin", "password")}}
	r := s.Router()
	payload := `{"inst":"test","tenant":"dev","group":"PLATFORM_GROUP","dataId":"existing.yaml","content":"overwrite","reason":"configuration creation test","create":true}`
	scopeCall(t, r, admin, "POST", "/clusters/test/nacos/publish", payload, 409)
	payload = strings.ReplaceAll(payload, "existing.yaml", "new.yaml")
	bad := strings.Replace(payload, `"content":"overwrite"`, `"content":"spring:\n  example-private-value: a\n  example-private-value: b"`, 1)
	invalid := scopeCall(t, r, admin, "POST", "/clusters/test/nacos/publish", bad, 400)
	if !strings.Contains(invalid, "YAML") || strings.Contains(invalid, "example-private-value") {
		t.Fatal("invalid YAML was accepted or exposed configuration content", invalid)
	}
	body := scopeCall(t, r, admin, "POST", "/clusters/test/nacos/publish", payload, 200)
	var envelope struct {
		Data struct {
			JobID string `json:"jobId"`
		}
	}
	json.Unmarshal([]byte(body), &envelope)
	var job *jobstore.Job
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job, _ = s.jobs.Get(envelope.Data.JobID)
		if job.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job == nil || job.State != jobstore.StateSucceeded {
		t.Fatal("New configuration publication did not verify", job)
	}
	if err := s.nacosRollback(job, "admin"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if contents["existing.yaml"] != "unchanged" {
		t.Fatal("Existing config overwritten")
	}
	if _, exists := contents["new.yaml"]; exists {
		t.Fatal("New config was not removed by rollback")
	}
}
