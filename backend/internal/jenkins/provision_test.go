package jenkins

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCreateManagedPipelineNeverOverwritesJob(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts.Add(1)
			return
		}
		fmt.Fprint(w, `<flow-definition/>`)
	}))
	defer server.Close()
	c := New(server.URL, "user", "token")
	if c.CreateManagedPipeline("K3S-PLATFORM/app-K8S", "<flow-definition/>") == nil {
		t.Fatal("existing job overwritten")
	}
	if c.CreateManagedPipeline("COURSEAPP/existing", "x") == nil {
		t.Fatal("outside managed folder")
	}
	if posts.Load() != 0 {
		t.Fatal("unexpected mutation")
	}
}
func TestCreatedJobHasInitialParameterDefinitions(t *testing.T) {
	var submitted string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		submitted = string(b)
		w.WriteHeader(200)
	}))
	defer server.Close()
	c := New(server.URL, "user", "token")
	if err := c.CreateManagedPipeline("K3S-PLATFORM/app-K8S", "<flow-definition><properties>params</properties></flow-definition>"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(submitted, "<properties>params</properties>") {
		t.Fatal("XML body changed")
	}
}

func TestConfigReadRetriesTransientAuthorizationWithoutMutation(t *testing.T) {
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("read retried as a mutation")
		}
		if reads.Add(1) == 1 {
			w.WriteHeader(401)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	c := New(server.URL, "user", "token")
	_, exists, err := c.Config("K3S-PLATFORM/new-job")
	if err != nil || exists || reads.Load() != 2 {
		t.Fatalf("%v %v %d", exists, err, reads.Load())
	}
}
