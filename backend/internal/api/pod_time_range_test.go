package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestPodCustomTimeRangeScansFromStartBeforeTakingTail(t *testing.T) {
	s, token := scopeFixture(t)
	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		q := r.URL.Query()
		if q.Get("sinceTime") != "2026-10-26T00:00:00Z" || q.Get("timestamps") != "true" || q.Get("tailLines") != "" {
			t.Error("custom interval was reduced to an unrelated latest tail", q)
		}
		fmt.Fprint(w, "2026-10-26T00:00:00Z first\n2026-10-26T00:10:00Z second\n2026-10-26T00:20:00Z third\n2026-10-26T01:00:00Z excluded-end\n2026-10-26T01:10:00Z outside\n")
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	path := "/namespaces/test-b/pods/cyan-api-pod/logs?range=custom&start=2026-10-26T00:00:00Z&end=2026-10-26T01:00:00Z&tailLines=2"
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	var result struct {
		Data struct {
			Lines     []string
			Truncated bool
		}
	}
	_ = json.Unmarshal([]byte(body), &result)
	if len(result.Data.Lines) != 2 || !strings.Contains(result.Data.Lines[0], "second") || !strings.Contains(result.Data.Lines[1], "third") || !result.Data.Truncated {
		t.Fatal(body)
	}
	before := reads.Load()
	scopeCall(t, s.Router(), token, "GET", strings.Replace(path, "end=2026-10-26T01:00:00Z", "end=2026-10-25T01:00:00Z", 1), "", 400)
	scopeCall(t, s.Router(), token, "GET", strings.Replace(path, "/logs?", "/logs/stream?", 1), "", 400)
	scopeCall(t, s.Router(), token, "GET", strings.Replace(path, "cyan-api-pod", "gold-api-pod", 1), "", 403)
	if reads.Load() != before {
		t.Fatal("invalid or unauthorized time query reached Kubernetes")
	}
}

func TestStructuredLogSearchFiltersSameCustomInterval(t *testing.T) {
	s, token := scopeFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tailLines") != "" || r.URL.Query().Get("sinceTime") == "" {
			t.Error("custom search not bounded by start")
		}
		fmt.Fprint(w, "2026-10-26T00:05:00Z INFO userId=1 inside\n2026-10-26T00:10:00Z ERROR userId=2 inside\n2026-10-26T01:00:00Z ERROR userId=3 outside\n")
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	path := "/clusters/test/observability/logs?source=" + url.QueryEscape("test-b/deployment/cyan-api") + "&range=custom&start=2026-10-26T00:00:00Z&end=2026-10-26T01:00:00Z&level=ERROR"
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	if !strings.Contains(body, `"matched":1`) || !strings.Contains(body, "userId=2") || strings.Contains(body, "userId=3") {
		t.Fatal(body)
	}
}
