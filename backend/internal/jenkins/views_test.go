package jenkins

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBusinessFolderAndViewsPreserveExistingMembers(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			view := existing
			created := 0
			members := []map[string]string{{"name": "MANUALLY-KEPT-JOB"}}
			var viewXML string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/job/SHOPAPP/config.xml":
					fmt.Fprint(w, `<?xml version="1.1"?><com.cloudbees.hudson.plugins.folder.Folder/>`)
				case strings.HasSuffix(r.URL.Path, "/view/DEV/config.xml"):
					if view {
						fmt.Fprint(w, `<?xml version="1.1"?><hudson.model.ListView/>`)
					} else {
						http.NotFound(w, r)
					}
				case strings.HasSuffix(r.URL.Path, "/createView"):
					b, _ := io.ReadAll(r.Body)
					viewXML = string(b)
					created++
					view = true
				case strings.HasSuffix(r.URL.Path, "/view/DEV/api/json"):
					json.NewEncoder(w).Encode(map[string]any{"jobs": members})
				case strings.HasSuffix(r.URL.Path, "/addJobToView"):
					members = append(members, map[string]string{"name": r.URL.Query().Get("name")})
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			c := New(server.URL, "user", "token")
			job := "SHOPAPP/DEV-SHOP-APP-COURSE-API-BE-K8S"
			if err := c.EnsurePipelineFolder(job); err != nil {
				t.Fatal(err)
			}
			for n := 0; n < 2; n++ {
				if err := c.EnsureEnvironmentView(job, "dev"); err != nil {
					t.Fatal(err)
				}
				if err := c.IncludeInEnvironmentView(job, "dev"); err != nil {
					t.Fatal(err)
				}
			}
			wantCreates := 1
			if existing {
				wantCreates = 0
			}
			if created != wantCreates || len(members) != 2 || members[0]["name"] != "MANUALLY-KEPT-JOB" {
				t.Fatal(created, members)
			}
			if !existing && !strings.Contains(viewXML, "^DEV-.*-K8S$") {
				t.Fatal(viewXML)
			}
			if c.JobURL(job) != server.URL+"/job/SHOPAPP/job/DEV-SHOP-APP-COURSE-API-BE-K8S/" {
				t.Fatal(c.JobURL(job))
			}
		})
	}
}
func TestEnvironmentViewRejectsPermissionErrorsAndWrongTargets(t *testing.T) {
	posts := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			posts++
		}
		w.WriteHeader(403)
	}))
	defer s.Close()
	c := New(s.URL, "user", "token")
	if c.EnsureEnvironmentView("SHOPAPP/DEV-APP-BE-K8S", "dev") == nil || c.EnsureEnvironmentView("SHOPAPP/TEST-B-APP-BE-K8S", "dev") == nil || posts != 0 {
		t.Fatal("permission/target bypass")
	}
}
