package jenkins

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCancelExecutionTargetsExactQueueOrBuild(t *testing.T) {
	for _, mode := range []string{"running", "queued", "queue-start-race", "already-finished", "permission-denied", "wrong-queue", "foreign-task", "pending-stop", "expired-queue"} {
		t.Run(mode, func(t *testing.T) {
			posts := []string{}
			stopped := mode == "already-finished"
			cancelled := false
			started := false
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					posts = append(posts, r.URL.RequestURI())
					if mode == "permission-denied" {
						w.WriteHeader(403)
						return
					}
					if strings.HasPrefix(r.URL.Path, "/queue/cancelItem") {
						if mode == "queue-start-race" {
							started = true
						} else {
							cancelled = true
						}
					} else if mode != "pending-stop" {
						stopped = true
					}
					if strings.HasPrefix(r.URL.Path, "/queue/cancelItem") {
						w.WriteHeader(204)
					} else {
						w.WriteHeader(302)
					}
					return
				}
				switch {
				case r.URL.Path == "/queue/item/19/api/json":
					if mode == "expired-queue" {
						w.WriteHeader(404)
						return
					}
					task := server.URL + "/job/TEAM/job/app/"
					if mode == "foreign-task" {
						task = server.URL + "/job/TEAM/job/other/"
					}
					n := 0
					if started {
						n = 7
					}
					fmt.Fprintf(w, `{"cancelled":%t,"task":{"url":%q},"executable":{"number":%d}}`, cancelled, task, n)
				case r.URL.Path == "/job/TEAM/job/app/7/api/json":
					qid := 19
					if mode == "wrong-queue" {
						qid = 22
					}
					result := ""
					if stopped {
						result = "ABORTED"
					}
					fmt.Fprintf(w, `{"number":7,"queueId":%d,"building":%t,"result":%q}`, qid, !stopped, result)
				case r.URL.Path == "/job/TEAM/job/app/api/json":
					fmt.Fprint(w, `{"builds":[{"number":7,"queueId":19,"building":true}]}`)
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			number := int64(7)
			if mode == "queued" || mode == "queue-start-race" || mode == "foreign-task" || mode == "expired-queue" {
				number = 0
			}
			result, err := New(server.URL, "u", "t").CancelExecution("TEAM/app", "/queue/item/19/", number, "release-example")
			expectedError := mode == "permission-denied" || mode == "wrong-queue" || mode == "foreign-task"
			if (err != nil) != expectedError {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if result.Stopped == (expectedError || mode == "pending-stop") {
				t.Fatalf("unsafe stopped result: %+v", result)
			}
			for _, path := range posts {
				if path != "/queue/cancelItem?id=19" && path != "/job/TEAM/job/app/7/stop" {
					t.Fatal("stopped unrelated execution", path)
				}
			}
			if (mode == "wrong-queue" || mode == "foreign-task" || mode == "already-finished") && len(posts) > 0 {
				t.Fatal("should not send stop", posts)
			}
			if mode == "queue-start-race" && len(posts) != 2 {
				t.Fatal("missed queue to executor handoff", posts)
			}
		})
	}
}

func TestCancelRejectsForeignQueueWithoutContactingIt(t *testing.T) {
	c := New("http://jenkins.example", "u", "t")
	if _, err := c.CancelExecution("TEAM/app", "https://foreign.example/queue/item/1/", 7, "release-example"); err == nil {
		t.Fatal("foreign queue accepted")
	}
}
