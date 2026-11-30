package jenkins

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParamsDeduplicateAndKeepFullDefinitions(t *testing.T) {
	stub := map[string]any{"name": "ACTION", "type": "StringParameterDefinition", "defaultParameterValue": map[string]any{"value": "BUILD_AND_DEPLOY"}}
	full := map[string]any{"name": "ACTION", "type": "ChoiceParameterDefinition", "description": "发布方式", "choices": []string{"BUILD_AND_DEPLOY", "ROLLBACK"}, "defaultParameterValue": map[string]any{"value": "ROLLBACK"}}
	for _, defs := range [][]map[string]any{{stub, full}, {full, stub}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewEncoder(w).Encode(map[string]any{"property": []any{map[string]any{"parameterDefinitions": defs}}})
		}))
		p, err := New(s.URL, "test", "token").Params("folder/job")
		s.Close()
		if err != nil || len(p) != 1 || p[0].Type != "ChoiceParameterDefinition" || p[0].DefaultValue != "ROLLBACK" || len(p[0].Choices) != 2 || p[0].Description != "发布方式" {
			t.Fatalf("%+v %v", p, err)
		}
	}
}

func TestDuplicatePasswordDefinitionRemainsProtected(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"property":[{"parameterDefinitions":[{"name":"TOKEN","type":"PasswordParameterDefinition","defaultParameterValue":{"value":"hidden"}},{"name":"TOKEN","type":"StringParameterDefinition","defaultParameterValue":{"value":"do-not-expose"},"description":"password"}]}]}`)
	}))
	defer s.Close()
	p, err := New(s.URL, "test", "token").Params("folder/job")
	if err != nil || len(p) != 1 || p[0].Type != "PasswordParameterDefinition" || p[0].DefaultValue != "" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestJobsFilterIsCaseInsensitiveAndCacheIndependent(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"jobs":[{"name":"common","jobs":[{"name":"test-b-app-k8s"},{"name":"APP-K8S"},{"name":"other"}]}]}`)
	}))
	defer s.Close()
	c := New(s.URL, "test", "token")
	jobs, err := c.Jobs(true)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("filtered: %v %v", jobs, err)
	}
	jobs, err = c.Jobs(false)
	if err != nil || len(jobs) != 3 || calls != 1 {
		t.Fatalf("cache poisoned: %v %v calls=%d", jobs, err, calls)
	}
	if jobs[0].FullName != "common/test-b-app-k8s" {
		t.Fatal(jobs[0].FullName)
	}
}
func TestParamsDecodeNestedDefaultsAndDoNotExposePassword(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"property":[{"parameterDefinitions":[{"name":"BRANCH","_class":"hudson.model.StringParameterDefinition","defaultParameterValue":{"value":"main"}},{"name":"FLAG","type":"BooleanParameterDefinition","defaultParameterValue":{"value":false}},{"name":"SECRET","_class":"hudson.model.PasswordParameterDefinition","defaultParameterValue":{"value":"do-not-return"}}]}]}`)
	}))
	defer s.Close()
	p, e := New(s.URL, "test", "token").Params("folder/job")
	if e != nil || len(p) != 3 {
		t.Fatalf("%v %v", p, e)
	}
	if p[0].DefaultValue != "main" || p[0].Type == "" || p[1].DefaultValue != "false" || p[2].DefaultValue != "" {
		t.Fatal(p)
	}
}
func TestTriggerUsesCanonicalBuildPath(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/folder/job/app/buildWithParameters" || r.Method != "POST" {
			t.Errorf("wrong request %s %s", r.Method, r.URL.Path)
		}
		if r.FormValue("BRANCH") != "test-b" {
			t.Error("missing parameter")
		}
		w.Header().Set("Location", "/queue/item/1")
		w.WriteHeader(201)
	}))
	defer s.Close()
	_, err := New(s.URL, "test", "token").TriggerWithParams("folder/app", map[string]string{"BRANCH": "test-b"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueueCanonicalLocationAndHTTPStatus(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/jenkins/queue/item/1478/api/json" {
			t.Errorf("bad path %s", r.URL.Path)
		}
		if calls == 3 {
			w.WriteHeader(404)
			fmt.Fprint(w, `{}`)
			return
		}
		fmt.Fprint(w, `{"executable":{"number":11}}`)
	}))
	defer s.Close()
	c := New(s.URL+"/jenkins", "test", "token")
	for _, location := range []string{s.URL + "/jenkins/queue/item/1478/", "/jenkins/queue/item/1478"} {
		_, _, number, err := c.QueueItem(location)
		if err != nil || number != 11 {
			t.Fatalf("%d %v", number, err)
		}
	}
	if _, _, _, err := c.QueueItem("/jenkins/queue/item/1478/"); err == nil {
		t.Fatal("404 decoded as an empty pending queue")
	}
	for _, location := range []string{"http://different.invalid/jenkins/queue/item/1478/", "/jenkins/queue/item/0/", "/jenkins/queue/item/../", s.URL + "/jenkins/queue/item/1478/?other=1"} {
		if _, err := c.QueueID(location); err == nil {
			t.Fatalf("accepted %s", location)
		}
	}
	if calls != 3 {
		t.Fatalf("invalid locations made network requests: %d", calls)
	}
}

func TestBuildRecoveryPaginatesWithoutUsingLatestBuild(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			builds := make([]BuildInfo, 100)
			for i := range builds {
				builds[i] = BuildInfo{Number: int64(200 - i), QueueID: int64(3000 - i), Result: "SUCCESS"}
			}
			json.NewEncoder(w).Encode(map[string]any{"builds": builds})
			return
		}
		if r.URL.Query().Get("tree") != "builds[number,queueId,building,result,timestamp,duration]{100,200}" {
			t.Error("missing history pagination")
		}
		fmt.Fprint(w, `{"builds":[{"number":11,"queueId":1478,"result":"FAILURE"}]}`)
	}))
	defer s.Close()
	b, err := New(s.URL, "test", "token").BuildByQueueID("TEAM/app", 1478)
	if err != nil || b == nil || b.Number != 11 || b.Result != "FAILURE" || calls != 2 {
		t.Fatalf("%+v %v calls=%d", b, err, calls)
	}
}

func TestRecoverSubmissionOnlyMatchesExactRequest(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprint(queued), func(t *testing.T) {
			var upstream *httptest.Server
			upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/queue/") {
					if queued {
						fmt.Fprintf(w, `{"items":[{"id":6,"task":{"url":%q},"actions":[{"parameters":[{"name":"RELEASE_ID","value":"rel-exact"}]}]}]}`, upstream.URL+"/job/rollback/")
					} else {
						fmt.Fprint(w, `{"items":[]}`)
					}
					return
				}
				fmt.Fprint(w, `{"builds":[{"number":10,"actions":[{"parameters":[{"name":"RELEASE_ID","value":"other"}]}]},{"number":9,"result":"SUCCESS","actions":[{"parameters":[{"name":"RELEASE_ID","value":"rel-exact"}]}]}]}`)
			}))
			defer upstream.Close()
			c := New(upstream.URL, "u", "t")
			q, b, e := c.RecoverSubmission("rollback", "rel-exact")
			if e != nil {
				t.Fatal(e)
			}
			if queued {
				if !strings.HasSuffix(q, "/queue/item/6/") || b != nil {
					t.Fatal(q, b)
				}
			} else if b == nil || b.Number != 9 {
				t.Fatal(b)
			}
		})
	}
}
