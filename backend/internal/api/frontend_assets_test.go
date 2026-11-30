package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/rest"
)

func TestFrontendAssetReaderKeepsServicePathAndNeverFollowsRedirects(t *testing.T) {
	var foreignReads atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreignReads.Add(1); fmt.Fprint(w, "must-not-be-read") }))
	defer foreign.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/test-b/services/http:frontend:80/proxy/":
			fmt.Fprint(w, `<script src="/assets/index.js"></script>`)
		case "/api/v1/namespaces/test-b/services/http:frontend:80/proxy/assets/index.js":
			http.Redirect(w, r, foreign.URL+"/private.js", http.StatusFound)
		default:
			t.Error("unexpected service proxy path", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := &Server{frontends: newFrontendInspector()}
	s.ConfigureFrontendInspection(&rest.Config{Host: upstream.URL})
	text, err := s.frontends.readAsset(context.Background(), "test-b", "frontend", 80, "/")
	if err != nil || text != `<script src="/assets/index.js"></script>` {
		t.Fatal(text, err)
	}
	s.frontends.readAsset(context.Background(), "test-b", "frontend", 80, "/assets/index.js")
	if foreignReads.Load() != 0 {
		t.Fatal("service redirect escaped the selected frontend")
	}
}
