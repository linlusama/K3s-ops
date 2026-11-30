package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/k8s"
)

func TestReleaseStatusRecoversExactBuildAfterQueueExpires(t *testing.T) {
	for _, result := range []struct{ result, phase string }{{"SUCCESS", "success"}, {"FAILURE", "failure"}, {"ABORTED", "aborted"}} {
		t.Run(result.result, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/queue/item/1478/api/json":
					http.NotFound(w, r)
				case "/job/TEAM/job/app/api/json":
					fmt.Fprintf(w, `{"builds":[{"number":12,"queueId":1500,"result":"SUCCESS"},{"number":11,"queueId":1478,"result":%q,"building":false}]}`, result.result)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			data := releaseStatusResponse(t, upstream.URL, "/queue/item/1478/", "0")
			if data["phase"] != result.phase || data["number"] != float64(11) {
				t.Fatalf("expected exact build #11 %s, got %v", result.phase, data)
			}
		})
	}
}

func releaseStatusResponse(t *testing.T, upstream, queue, number string) map[string]any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/?job=TEAM/app&queue="+url.QueryEscape(queue)+"&number="+number, nil)
	s := &Server{jenkins: jenkins.New(upstream, "test", "token"), state: &k8s.ClusterState{}, cfg: &config.AppConfig{}}
	s.handleJenkinsReleaseStatus(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var envelope struct{ Data map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestReleaseStatusNeverUsesLatestBuildForMissingQueue(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/queue/") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"builds":[{"number":12,"queueId":1500,"result":"SUCCESS"}]}`)
	}))
	defer upstream.Close()
	data := releaseStatusResponse(t, upstream.URL, "/queue/item/1478/", "0")
	if data["phase"] != "unknown" {
		t.Fatal(data)
	}
}

func TestReleaseStatusKeepsBuildNumberDuringTemporaryFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/queue/item/1478/api/json" {
			fmt.Fprint(w, `{"executable":{"number":11}}`)
			return
		}
		http.Error(w, "temporarily unavailable", 503)
	}))
	defer upstream.Close()
	data := releaseStatusResponse(t, upstream.URL, "/queue/item/1478/", "0")
	if data["phase"] != "unknown" || data["number"] != float64(11) {
		t.Fatal(data)
	}
}

func TestReleaseStatusPendingCancelledAndMissingResult(t *testing.T) {
	for _, tc := range []struct{ name, queue, build, phase string }{
		{"queued", `{"blocked":true,"why":"waiting for executor"}`, "", "queued"},
		{"cancelled", `{"cancelled":true}`, "", "aborted"},
		{"building", `{"executable":{"number":11}}`, `{"number":11,"building":true,"result":null}`, "building"},
		{"result unavailable", `{"executable":{"number":11}}`, `{"number":11,"building":false,"result":null}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/queue/") {
					fmt.Fprint(w, tc.queue)
				} else {
					fmt.Fprint(w, tc.build)
				}
			}))
			defer upstream.Close()
			data := releaseStatusResponse(t, upstream.URL, "/queue/item/1478/", "0")
			if data["phase"] != tc.phase {
				t.Fatal(data)
			}
		})
	}
}
