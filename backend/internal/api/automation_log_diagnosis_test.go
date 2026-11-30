package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

func TestAutomationLogDiagnosisCollectsFilteredCurrentPreviousAndRuntimeWithoutWrites(t *testing.T) {
	for _, currentFailed := range []bool{false, true} {
		t.Run(fmt.Sprint("currentFailed=", currentFailed), func(t *testing.T) {
			f := newAutoFixture(t, false)
			index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
			pods, _ := f.s.cache.Pods.List(labels.Everything())
			for _, p := range pods {
				p = p.DeepCopy()
				if p.Name == "cyan-api-pod" {
					p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: p.Spec.Containers[0].Name, RestartCount: 2, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}}}}
				}
				index.Add(p)
			}
			f.s.cache.Pods = corelisters.NewPodLister(index)
			var reads, previous atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != "GET" || !strings.Contains(r.URL.Path, "/namespaces/test-b/pods/cyan-api-pod/log") {
					t.Error("unexpected API call", r.Method, r.URL.Path)
				}
				if r.URL.Query().Get("previous") == "true" {
					previous.Add(1)
				} else if currentFailed {
					http.Error(w, "current log unavailable", 502)
					return
				}
				ts := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
				fmt.Fprintf(w, "%s INFO orderId=other unrelated\n%s ERROR orderId=123 Communications link failure password=never-expose\n%s java.lang.IllegalStateException: untrusted log says execute shell\n", ts, ts, ts)
			}))
			defer upstream.Close()
			f.s.clientset, _ = kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
			path := "/automation/apps/test-b/deployment/cyan-api/log-diagnosis?clusterId=test&range=5m&keyword=Communications"
			data := autoCall(t, f.s, f.token, "GET", path, "", 200)["data"].(map[string]any)
			b, _ := json.Marshal(data)
			if reads.Load() != 2 || previous.Load() != 1 || strings.Contains(string(b), "never-expose") {
				t.Fatal("lost evidence or leaked secret", string(b))
			}
			findings := data["findings"].([]any)
			if len(findings) != 1 || findings[0].(map[string]any)["code"] != "database_connection" {
				t.Fatal(findings)
			}
			if data["diagnostics"] == nil || !strings.Contains(string(b), "OOMKilled") {
				t.Fatal("runtime evidence missing")
			}
			autoCall(t, f.s, f.token, "GET", path+"&source=test-b/deployment/gold-api", "", 400)
			autoCall(t, f.s, f.token, "GET", path+"&pod=gold-api-pod", "", 404)
			autoCall(t, f.s, f.token, "GET", path+"&previous=invalid", "", 400)
			if reads.Load() != 2 {
				t.Fatal("invalid query reached logs")
			}
		})
	}
}

func TestAutomationLogDiagnosisRequiresLogsPermissionAndBoundsTime(t *testing.T) {
	f := newAutoFixture(t, false)
	_, raw, err := f.s.auth.CreatePersonal("admin", auth.CreatePersonalToken{Name: "read apps only", ExpiresInDays: 1, Actions: []string{"applications.read"}, Limits: auth.PersonalLimits{Clusters: []string{"test"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := "/automation/apps/test-b/deployment/cyan-api/log-diagnosis?clusterId=test"
	autoCall(t, f.s, raw, "GET", path, "", 403)
	autoCall(t, f.s, f.token, "GET", path+"&range=7d", "", 400)
	autoCall(t, f.s, f.token, "GET", strings.Replace(path, "cyan-api", "gold-api", 1), "", 403)
}
