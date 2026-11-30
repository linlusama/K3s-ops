package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

func TestApplicationHistoryFiltersBeforeLimitsAndReusesJenkinsBuilds(t *testing.T) {
	s, token := scopeFixture(t)
	store, err := releases.Open(filepath.Join(t.TempDir(), "releases.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.releases = store
	s.jobs, err = jobstore.Open(filepath.Join(t.TempDir(), "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.jobs.Close() })
	record := func(id, namespace, name, job string, number int64) {
		t.Helper()
		_, created, err := store.Begin(releases.Record{
			ID: id, Namespace: namespace, App: name, Job: job, Number: number,
			Mode: "deploy", Actor: "scoped", CreatedAt: time.Now(),
			Status: releases.Status{Phase: "success"},
			Before: []releases.Target{{Namespace: namespace, Name: name, UID: "deployment-id"}},
		})
		if err != nil || !created {
			t.Fatalf("record %s: created=%v err=%v", id, created, err)
		}
	}
	addJob := func(id, target string) {
		t.Helper()
		err := s.jobs.Create(&jobstore.Job{ID: id, Namespace: "test-b", Target: target, Actor: "scoped", Type: "scale"})
		if err != nil {
			t.Fatal(err)
		}
	}
	record("older-cyan-release", "test-b", "cyan-api", "test-b/cyan-api", 8)
	addJob("older-cyan-scale", "deployment/cyan-api")
	record("other-environment", "test-a", "cyan-api", "test-a/cyan-api", 9)
	addJob("similar-name", "deployment/cyan-api-canary")
	for i := range 105 {
		record(fmt.Sprintf("other-release-%d", i), "test-b", "gold-api", "test-b/gold-api", int64(i+1))
		addJob(fmt.Sprintf("other-job-%d", i), "deployment/gold-api")
	}
	jenkinsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/test-b/job/cyan-api/api/json":
			if !strings.Contains(r.URL.Query().Get("tree"), "builds[number,queueId") {
				t.Errorf("unexpected Jenkins history query %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"builds":[
				{"number":11,"timestamp":11,"result":"SUCCESS","actions":[{"parameters":[{"name":"CHECK_ONLY","value":true}]}]},
				{"number":10,"timestamp":10,"result":"SUCCESS","actions":[{"parameters":[{"name":"TARGET_ENV","value":"test-a"}]}]},
				{"number":9,"timestamp":9,"result":"SUCCESS","actions":[{"parameters":[{"name":"BRANCH","value":"release"},{"name":"PASSWORD","value":"fixture-secret"}],"causes":[{"userId":"jenkins-user"}]}]},
				{"number":8,"timestamp":8,"result":"SUCCESS","actions":[{"parameters":[{"name":"GIT_BRANCH","value":"main"}]}]}
			]}`)
		case "/job/test-b/job/cyan-api/9/api/json":
			fmt.Fprint(w, `{"number":9,"timestamp":9,"result":"SUCCESS"}`)
		case "/job/test-b/job/cyan-api/10/api/json":
			fmt.Fprint(w, `{"number":10,"timestamp":10,"result":"SUCCESS","actions":[{"parameters":[{"name":"TARGET_ENV","value":"test-a"}]}]}`)
		case "/job/test-b/job/cyan-api/9/consoleText":
			fmt.Fprint(w, "fixture log ok\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer jenkinsServer.Close()
	s.jenkins = jenkins.New(jenkinsServer.URL, "reader", "fixture-token")

	router := s.Router()
	path := "/namespaces/test-b/applications/deployment/cyan-api/history"
	body := scopeCall(t, router, token, "GET", path, "", http.StatusOK)
	var response struct{ Data applicationHistory }
	if err := json.Unmarshal([]byte(body), &response); err != nil {
		t.Fatal(err)
	}
	history := response.Data
	if !history.ShowReleases || !history.ShowJobs || history.Pipeline.State != "ready" || history.Limited {
		t.Fatalf("history unready: %+v", history)
	}
	if len(history.Releases) != 1 || history.Releases[0].ID != "older-cyan-release" || history.Releases[0].Branch != "main" {
		t.Fatalf("incorrect platform releases: %+v", history.Releases)
	}
	if len(history.Jobs) != 1 || history.Jobs[0].ID != "older-cyan-scale" {
		t.Fatalf("incorrect jobs: %+v", history.Jobs)
	}
	if len(history.Builds) != 1 || history.Builds[0].Number != 9 || history.Builds[0].Actor != "jenkins-user" ||
		!reflect.DeepEqual(history.Builds[0].Parameters, map[string]string{"BRANCH": "release"}) {
		t.Fatalf("incorrect Jenkins build set: %+v", history.Builds)
	}

	body = scopeCall(t, router, token, "GET", "/clusters/test/jenkins/releases", "", http.StatusOK)
	if !strings.Contains(body, "older-cyan-release") || strings.Contains(body, "other-release-") {
		t.Fatal("task list counted unauthorized releases against the visible limit")
	}
	body = scopeCall(t, router, token, "GET", path+"/builds/9/console", "", http.StatusOK)
	if !strings.Contains(body, "fixture log ok") {
		t.Fatal("known build console unavailable")
	}
	scopeCall(t, router, token, "GET", path+"/builds/10/console", "", http.StatusNotFound)
	scopeCall(t, router, token, "GET", "/namespaces/test-b/applications/deployment/gold-api/history", "", http.StatusForbidden)
	scopeCall(t, router, token, "GET", "/namespaces/test-a/applications/deployment/cyan-api/history", "", http.StatusForbidden)
}

func TestApplicationHistoryAttributionForSharedPipelines(t *testing.T) {
	cyan := catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-api"}
	peer := catalog.Entry{Namespace: "test-a", Kind: "deployment", Name: "cyan-api"}
	sibling := catalog.Entry{Namespace: "test-b", Kind: "statefulset", Name: "cyan-worker"}
	for _, tt := range []struct {
		name       string
		targets    []catalog.Entry
		parameters map[string]string
		want       bool
	}{
		{"dedicated", []catalog.Entry{cyan}, nil, true},
		{"dedicated-other", []catalog.Entry{peer}, nil, false},
		{"shared-without-environment", []catalog.Entry{cyan, peer}, nil, false},
		{"shared-with-environment", []catalog.Entry{cyan, peer}, map[string]string{"TEST_ENV": "test-b"}, true},
		{"contradictory", []catalog.Entry{cyan, peer}, map[string]string{"TEST_ENV": "test-b", "TARGET_ENV": "test-a"}, false},
		{"shared-in-same-environment", []catalog.Entry{cyan, sibling}, map[string]string{"TEST_ENV": "test-b"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := historyBuildMatches(jenkins.BuildDetails{Parameters: tt.parameters}, cyan, tt.targets)
			if got != tt.want {
				t.Fatalf("historyBuildMatches=%v want %v", got, tt.want)
			}
		})
	}
	record := releases.Record{
		Namespace: peer.Namespace, App: peer.Name,
		Before: []releases.Target{{Namespace: peer.Namespace, Name: peer.Name, UID: "peer"}},
		After:  []releases.Target{{Namespace: cyan.Namespace, Name: cyan.Name, UID: "cyan"}},
	}
	if !historyReleaseMatches(record, cyan, nil) {
		t.Fatal("record with an explicit target in the current environment is missing")
	}
	cyan.Kind = "statefulset"
	if historyReleaseMatches(record, cyan, nil) {
		t.Fatal("deployment record attributed to a statefulset")
	}
}
