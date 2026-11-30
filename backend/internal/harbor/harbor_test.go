package harbor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArtifactsUseProjectAndDoubleEscapeNestedRepository(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v2.0/projects/project/repositories/team%252Fapp/artifacts" {
			t.Error(r.URL.EscapedPath())
		}
		if r.URL.Query().Get("with_tag") != "true" {
			t.Error("missing tags")
		}
		fmt.Fprint(w, `[{"digest":"sha256:abc","tags":[{"name":"v1"}]}]`)
	}))
	defer s.Close()
	c := &Client{BaseURL: s.URL, user: "test", pass: "token"}
	a, e := c.Artifacts("project/team/app")
	if e != nil || len(a) != 1 || a[0].Tags[0].Name != "v1" {
		t.Fatalf("%v %v", a, e)
	}
	if _, e = c.Artifacts("invalid"); e == nil {
		t.Fatal("invalid path accepted")
	}
}
func TestRepositoryPaginationAndAuthenticationError(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("page_size") != "100" {
			t.Error("wrong page size")
		}
		n := 100
		if r.URL.Query().Get("page") == "2" {
			n = 1
		}
		json.NewEncoder(w).Encode(make([]Repository, n))
	}))
	defer s.Close()
	c := &Client{BaseURL: s.URL, user: "test", pass: "token"}
	a, e := c.Repositories("project")
	if e != nil || len(a) != 101 || calls != 2 {
		t.Fatalf("count=%d calls=%d err=%v", len(a), calls, e)
	}
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer denied.Close()
	c.BaseURL = denied.URL
	if _, e = c.Projects(); e == nil || !strings.Contains(e.Error(), "401") {
		t.Fatal(e)
	}
}
