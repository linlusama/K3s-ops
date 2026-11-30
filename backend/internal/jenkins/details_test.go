package jenkins

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBuildDetailsOnlyRetainSafeParametersAndActualActor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatal("metadata mutated Jenkins")
		}
		fmt.Fprint(w, `{"number":42,"building":false,"result":"SUCCESS","timestamp":1793840000000,"actions":[{"parameters":[{"name":"GIT_BRANCH","value":"feature/new-api"},{"name":"PASSWORD","value":"private-password"},{"name":"API_TOKEN","value":"private-token"},{"name":"REPLICAS","value":2}],"causes":[{"userId":"publisher","userName":"发布人"}]}]}`)
	}))
	defer server.Close()
	c := New(server.URL, "user", "token")
	detail, err := c.Details(context.Background(), "SHOPAPP/PRODUCTION-API", 42)
	if err != nil || detail.Actor != "发布人" || Branch(detail.Parameters) != "feature/new-api" || detail.Parameters["REPLICAS"] != "2" || len(detail.Parameters) != 2 {
		t.Fatal(detail, err)
	}
	for _, job := range []string{"../credentials", "folder/../../secret", "http://untrusted.test/job"} {
		if _, err = c.Details(context.Background(), job, 42); err == nil {
			t.Fatal("invalid job accepted", job)
		}
	}
}
func TestConsoleChunksAreContinuousForRangeAndLegacyServers(t *testing.T) {
	for _, ranges := range []bool{false, true} {
		t.Run(strconv.FormatBool(ranges), func(t *testing.T) {
			original := strings.Repeat("构建一行，中文与 ASCII 12345\n", 14000) + "final output\n"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/consoleText") {
					t.Error("unexpected request", r.Method, r.URL.Path)
				}
				start, end := 0, len(original)-1
				if ranges {
					fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end)
					if start >= len(original) {
						w.WriteHeader(416)
						return
					}
					if end >= len(original) {
						end = len(original) - 1
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(original)))
					w.WriteHeader(206)
				}
				fmt.Fprint(w, original[start:end+1])
			}))
			defer server.Close()
			client := New(server.URL, "user", "token")
			cursor := int64(0)
			got := ""
			for n := 0; n < 10; n++ {
				part, err := client.Console(context.Background(), "FOLDER/publish", 12, cursor)
				if err != nil {
					t.Fatal(err)
				}
				if !utf8.ValidString(part.Text) {
					t.Fatal("split UTF8")
				}
				got += part.Text
				if part.Next < cursor || part.More && part.Next == cursor {
					t.Fatal("cursor did not advance")
				}
				cursor = part.Next
				if !part.More {
					break
				}
			}
			if got != original {
				t.Fatal("console chunks lost or repeated output", len(got), len(original))
			}
		})
	}
}
