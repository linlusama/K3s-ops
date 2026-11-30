package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	docs "k3s-ops/backend/internal/releaserecords"
	"k3s-ops/backend/internal/releases"
)

func recordFixture(t *testing.T) (*Server, string) {
	t.Helper()
	s, token := scopeFixture(t)
	var err error
	s.releaseRecords, err = docs.Open(filepath.Join(t.TempDir(), "records"))
	if err != nil {
		t.Fatal(err)
	}
	s.jobs, err = jobstore.Open(filepath.Join(t.TempDir(), "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return s, token
}
func recordContent() docs.Content {
	return docs.Content{Title: "课程生产 Docker 发布", Business: "cyan", Environment: "生产", DeploymentType: "docker", Server: "aliyun-prod-01", Operator: "生产发布人", Status: "published", Projects: []docs.Project{{Name: "courseapp-org", Source: "git", Branch: "release/new"}}, Configs: []docs.ConfigChange{{Kind: "Nacos", Target: "app.yaml", Summary: "增加开关"}}, SQL: []docs.SQLChange{{Database: "prod_cyan", Dialect: "mysql", Content: "DELETE FROM sample_table", Execution: "pending"}}}
}
func createRecord(t *testing.T, s *Server, token string, content docs.Content, request string) docs.Record {
	t.Helper()
	body := map[string]any{}
	b, _ := json.Marshal(content)
	json.Unmarshal(b, &body)
	body["requestId"] = request
	var out struct{ Data docs.Record }
	text := scopeCall(t, s.Router(), token, "POST", "/release-records", environmentJSON(body), 200)
	json.Unmarshal([]byte(text), &out)
	return out.Data
}
func TestReleaseRecordIsDocumentationWithoutApprovalOrDeployment(t *testing.T) {
	s, token := recordFixture(t)
	content := recordContent()
	r := createRecord(t, s, token, content, "production-record-1234")
	if r.Namespace != "" || r.Status != "published" || r.CreatedBy != "limited" || r.SQL[0].Audit.Risk != "critical" {
		t.Fatal(r)
	}
	if len(s.jobs.List(100)) != 0 {
		t.Fatal("record creation dispatched an execution task")
	}
	text := scopeCall(t, s.Router(), token, "GET", "/release-records", "", 200)
	if strings.Contains(text, "DELETE FROM sample_table") {
		t.Fatal("list leaked SQL script")
	}
	update := map[string]any{}
	data, _ := json.Marshal(r.Content)
	json.Unmarshal(data, &update)
	update["version"] = r.Version
	update["title"] = "补充发布结果"
	scopeCall(t, s.Router(), token, "PUT", "/release-records/"+r.ID, environmentJSON(update), 200)
	old := scopeCall(t, s.Router(), token, "GET", "/release-records/"+r.ID+"/versions/1", "", 200)
	if !strings.Contains(old, "课程生产 Docker 发布") {
		t.Fatal("original snapshot missing")
	}
	scopeCall(t, s.Router(), token, "PUT", "/release-records/"+r.ID, environmentJSON(update), 409)
}
func TestReleaseRecordsCheckBusinessNamespaceAndCapabilitiesOnEveryPath(t *testing.T) {
	s, token := recordFixture(t)
	foreign := recordContent()
	foreign.Business = "gold"
	foreign.Projects[0].JenkinsJob = "SHOPAPP/PRODUCTION-API"
	r, err := s.releaseRecords.Create(foreign, "admin", "foreign-record-1234")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/release-records/" + r.ID, "/release-records/" + r.ID + "/versions/1", "/release-records/" + r.ID + "/projects/0/console"} {
		scopeCall(t, s.Router(), token, "GET", path, "", 404)
	}
	scopeCall(t, s.Router(), token, "POST", "/release-records/"+r.ID+"/sync", `{"version":1}`, 404)
	list := scopeCall(t, s.Router(), token, "GET", "/release-records", "", 200)
	if strings.Contains(list, r.ID) || strings.Contains(list, "prod_cyan") {
		t.Fatal("foreign record exposed", list)
	}
	foreign.Namespace = "test-a"
	foreign.Business = "cyan"
	foreign.DeploymentType = "kubernetes"
	b, _ := json.Marshal(foreign)
	var payload map[string]any
	json.Unmarshal(b, &payload)
	payload["requestId"] = "forbidden-ns-1234"
	scopeCall(t, s.Router(), token, "POST", "/release-records", environmentJSON(payload), 403)
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "发布单只读", Permissions: []string{"page.operations", "release-records.read"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false)
	own := recordContent()
	data, _ := json.Marshal(own)
	json.Unmarshal(data, &payload)
	payload["requestId"] = "readonly-record-1234"
	scopeCall(t, s.Router(), token, "POST", "/release-records", environmentJSON(payload), 403)
	scopeCall(t, s.Router(), token, "GET", "/release-records", "", 200)
	scopeCall(t, s.Router(), "", "GET", "/release-records", "", 401)
}
func TestRecordSyncBindsExactNonKubernetesBuildAndRetainsManualOutcome(t *testing.T) {
	s, token := recordFixture(t)
	posts := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			posts++
			t.Error("documentation mutated Jenkins")
		}
		if strings.HasSuffix(r.URL.Path, "/consoleText") {
			fmt.Fprint(w, "build output\npassword=private\n")
			return
		}
		fmt.Fprint(w, `{"number":8,"building":false,"result":"SUCCESS","timestamp":1793840000000,"actions":[{"parameters":[{"name":"GIT_BRANCH","value":"release/actual"},{"name":"PASSWORD","value":"do-not-persist"}],"causes":[{"userName":"jenkins-user"}]}]}`)
	}))
	defer upstream.Close()
	s.jenkins = jenkins.New(upstream.URL, "user", "token")
	content := recordContent()
	content.Status = "planned"
	content.Projects[0].JenkinsJob = "COURSEAPP/PRODUCTION-ORG"
	content.Projects[0].BuildNumber = 8
	r := createRecord(t, s, token, content, "sync-external-1234")
	text := scopeCall(t, s.Router(), token, "POST", "/release-records/"+r.ID+"/sync", `{"version":1}`, 200)
	var out struct{ Data docs.Record }
	json.Unmarshal([]byte(text), &out)
	if out.Data.Status != "planned" || out.Data.Projects[0].Build.Result != "SUCCESS" || out.Data.Projects[0].Build.Branch != "release/actual" || strings.Contains(text, "do-not-persist") {
		t.Fatal(text)
	}
	logs := scopeCall(t, s.Router(), token, "GET", "/release-records/"+r.ID+"/projects/0/console", "", 200)
	if strings.Contains(logs, "private") || !strings.Contains(logs, "[REDACTED]") {
		t.Fatal(logs)
	}
	if posts != 0 {
		t.Fatal("sync executed deployment")
	}
}
func TestReleaseContextReusesScopedBranchWithoutOtherParameters(t *testing.T) {
	s, token := recordFixture(t)
	store, err := releases.Open(filepath.Join(t.TempDir(), "releases.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.releases = store
	_, _, err = store.Begin(releases.Record{ID: "previous-code-release", App: "cyan-api", Job: "test-b/cyan-api", ExecutionJob: "test-b/cyan-api", Namespace: "test-b", Mode: "deploy", Actor: "publisher", Branch: "feature/previous", Before: []releases.Target{{Namespace: "test-b", Name: "cyan-api"}}, Parameters: map[string]string{"GIT_BRANCH": "feature/previous", "TEST_ENV": "test-b"}, Status: releases.Status{Phase: "success"}})
	if err != nil {
		t.Fatal(err)
	}
	text := scopeCall(t, s.Router(), token, "GET", "/clusters/test/jenkins/release-context?job=test-b/cyan-api&ns=test-b", "", 200)
	if !strings.Contains(text, "feature/previous") || strings.Contains(text, `"TEST_ENV"`) {
		t.Fatal(text)
	}
	scopeCall(t, s.Router(), token, "GET", "/clusters/test/jenkins/release-context?job=test-b/gold-api&ns=test-b", "", 403)
}
