package jenkins

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestUpdatePipelineChecksDriftAndReadsBackUncertainWrites(t *testing.T) {
	previous := `<?xml version="1.1"?><flow-definition><description>业务应用</description><definition><script>echo '原配置'</script><sandbox>true</sandbox></definition></flow-definition>`
	next := strings.Replace(previous, "原配置", "新配置", 1)
	var mu sync.Mutex
	current := previous
	posts := 0
	uncertain := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/config.xml") {
			t.Error("unexpected operation", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method == "GET" {
			fmt.Fprint(w, current)
			return
		}
		if !strings.Contains(r.Header.Get("Content-Type"), "charset=UTF-8") {
			t.Error("missing explicit XML charset")
		}
		posts++
		body, _ := io.ReadAll(r.Body)
		current = string(body)
		if uncertain {
			w.WriteHeader(503)
		}
	}))
	defer upstream.Close()
	client := New(upstream.URL, "user", "token")
	if err := client.UpdatePipelineConfig("SHOPAPP/DEV-API-BE-K8S", "stale", next); err == nil {
		t.Fatal("overwrote concurrent change")
	}
	if posts != 0 {
		t.Fatal("write before drift check")
	}
	uncertain = true
	if err := client.UpdatePipelineConfig("SHOPAPP/DEV-API-BE-K8S", previous, next); err != nil {
		t.Fatal("failed to recover a successful write", err)
	}
	if posts != 1 || !samePipelineDefinition(current, next) || !strings.Contains(current, "新配置") {
		t.Fatal("script changed or repeated submission")
	}
}
