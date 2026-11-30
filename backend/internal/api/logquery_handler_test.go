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
	"time"

	"k3s-ops/backend/internal/auth"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

func TestLogQueriesEnforceScopesBeforeReadingKubernetes(t *testing.T) {
	s, token := scopeFixture(t)
	var reads atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if !strings.Contains(r.URL.Path, "/namespaces/test-b/pods/cyan-api-pod/log") {
			t.Error("unauthorized log request", r.URL.Path)
		}
		if r.URL.Query().Get("timestamps") != "true" || r.URL.Query().Get("limitBytes") != "" || r.URL.Query().Get("tailLines") != "" || r.URL.Query().Get("sinceTime") == "" {
			t.Error("missing query bounds", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "text/plain")
		ts := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
		fmt.Fprintf(w, "%s INFO userId=1 ready\n%s ERROR userId=2 request failed\n%s \tat com.example.Task.run(Task.java:1)\n", ts, ts, ts)
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	r := s.Router()
	body := scopeCall(t, r, token, "GET", "/clusters/test/observability/log-sources", "", 200)
	if strings.Contains(body, "gold-api") || strings.Contains(body, "test-a") || !strings.Contains(body, "cyan-api") {
		t.Fatal("sources leaked scope", body)
	}
	base := "/clusters/test/observability/logs?source=" + url.QueryEscape("test-b/deployment/cyan-api")
	fields := url.QueryEscape(`[{"key":"userId","operator":"equals","value":"2"}]`)
	body = scopeCall(t, r, token, "GET", base+"&keyword=failed&level=ERROR&fields="+fields, "", 200)
	if !strings.Contains(body, `"matched":1`) || !strings.Contains(body, "Task.java") || !strings.Contains(body, `"successfulSources":1`) {
		t.Fatal("query not filtered", body)
	}
	before := reads.Load()
	for _, p := range []string{"/clusters/test/observability/logs?source=test-b/deployment/gold-api", base + "&pod=gold-api-pod", base + "&container=foreign"} {
		scopeCall(t, r, token, "GET", p, "", 404)
	}
	for _, suffix := range []string{"&tailLines=1000000000", "&fields=bad", "&level=INVALID", "&range=100d", "&previous=other", "&traceId=" + url.QueryEscape("bad\ntrace")} {
		scopeCall(t, r, token, "GET", base+suffix, "", 400)
	}
	scopeCall(t, r, token, "GET", base+"&ns=test-a", "", 403)
	if reads.Load() != before {
		t.Fatal("invalid query reached Kubernetes")
	}
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "观测只读", Permissions: []string{"page.observability"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}, false)
	scopeCall(t, r, token, "GET", base, "", 403)
	scopeCall(t, r, "", "GET", base, "", 401)
}
func TestLogQueryReportsPartialFailuresAndCapsResults(t *testing.T) {
	s, token := scopeFixture(t)
	pods, _ := s.cache.Pods.List(labels.Everything())
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, p := range pods {
		index.Add(p)
		if p.Name == "cyan-api-pod" && p.Namespace == "test-b" {
			v := p.DeepCopy()
			v.Name = "cyan-api-broken"
			index.Add(v)
		}
	}
	s.cache.Pods = corelisters.NewPodLister(index)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "broken") {
			http.Error(w, "container not started", 400)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		for i := 0; i < 600; i++ {
			fmt.Fprintf(w, "%s INFO hello\n", time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano))
		}
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/observability/logs?source=test-b/deployment/cyan-api&tailLines=500", "", 200)
	var envelope struct {
		Data struct {
			Entries       []any    `json:"entries"`
			Matched       int      `json:"matched"`
			Warnings      []string `json:"warnings"`
			ScanLimited   bool     `json:"scanLimited"`
			ResultLimited bool     `json:"resultLimited"`
		}
	}
	if json.Unmarshal([]byte(body), &envelope) != nil {
		t.Fatal(body)
	}
	d := envelope.Data
	if d.Matched != 600 || len(d.Entries) != 200 || len(d.Warnings) != 1 || !d.ScanLimited || !d.ResultLimited {
		t.Fatal("partial or capped response not disclosed", body[:min(len(body), 1000)])
	}
}

func TestLogQueryFindsTraceOutsideOldTailAndByteLimits(t *testing.T) {
	s, token := scopeFixture(t)
	traceID := "1912345678901234567.literal[trace].42"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("tailLines") != "" || q.Get("limitBytes") != "" || q.Get("sinceTime") != "2026-10-26T00:00:00Z" || q.Get("previous") != "true" {
			t.Error("historical trace scan was truncated or changed container run", q)
		}
		for i := 0; i < 65000; i++ {
			message := "INFO " + strings.Repeat("noise", 15)
			if i == 3 || i == 60003 {
				message = "ERROR tid=" + traceID + " request failed"
			}
			fmt.Fprintf(w, "2026-10-26T00:01:00Z %s\n", message)
		}
	}))
	defer upstream.Close()
	s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
	path := "/clusters/test/observability/logs?source=test-b/deployment/cyan-api&range=custom&start=2026-10-26T00:00:00Z&end=2026-10-26T01:00:00Z&previous=true&tailLines=5000&traceId=" + url.QueryEscape(traceID)
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	var envelope struct {
		Data struct {
			Entries []struct {
				Line int
				Raw  string
			}
			Matched, ScannedLines int
			Complete, ScanLimited bool
		}
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil {
		t.Fatal(err)
	}
	d := envelope.Data
	if d.Matched != 2 || len(d.Entries) != 2 || d.ScannedLines != 65000 || !d.Complete || d.ScanLimited || d.Entries[0].Line != 60004 || d.Entries[1].Line != 4 {
		t.Fatal("trace lookup missed historical records", body)
	}
}
