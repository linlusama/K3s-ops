package frontendapi

import (
	"strings"
	"testing"
)

func TestStaticInterfaceEvidenceIgnoresGenericLinksAndStripsSecrets(t *testing.T) {
	routes := StaticRoutes(`const x={baseURL:"http://user:password@192.0.2.237:30080/api?token=private",VUE_APP_BASE_API:'https://api.example.com/v1'}; const docs="https://docs.example.com"; let dynamic={baseURL:"http://${host}/api"};`, "app.js")
	if len(routes) != 2 || routes[0].Upstream != "http://192.0.2.237:30080/api" || routes[1].Upstream != "https://api.example.com/v1" {
		t.Fatal(routes)
	}
	for _, r := range routes {
		if strings.Contains(r.Upstream, "password") || strings.Contains(r.Upstream, "private") {
			t.Fatal(r)
		}
	}
	prefix := "/api/v1/namespaces/test-b/services/http:front:80/proxy/"
	assets := ScriptAssets(`<script src="/js/vendor.js"></script><script src="/js/app.123.js"></script><script src="https://foreign.example.com/api.js"></script><script src="/../private.js"></script><script src="`+prefix+`config.js"></script>`, prefix)
	if len(assets) != 3 || assets[0] != "/config.js" || assets[1] != "/js/app.123.js" {
		t.Fatal(assets)
	}
	for _, p := range []string{"file:///etc/passwd", "//foreign.example/x.js", "/a/../b.js", "/%2e%2e/private.js", "/assets/a.js?token=secret", "javascript:alert(1)", "/redirect"} {
		if ScriptPath(p, prefix) != "" {
			t.Fatal("unsafe asset path", p)
		}
	}
}
