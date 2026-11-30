package frontendapi

import (
	"strings"
	"testing"
)

func TestNginxRoutesKeepLocationVariableScopeAndUpstreamMembers(t *testing.T) {
	text := `# configuration file /etc/nginx/conf.d/default.conf:
upstream api_pool { server api.dev.svc.cluster.local:8080; server api.dev.svc.cluster.local:8081 backup; }
server {
 # proxy_pass http://not-a-real-route;
 location ^~ /interface/ { set $backend "http://course.dev.svc.cluster.local:8087"; rewrite ^/interface/(.*)$ /$1 break; proxy_pass $backend; }
 location ^~ /messages/ { set $backend "http://message.dev.svc.cluster.local:8099"; proxy_pass $backend; }
 location /pool/ { proxy_pass http://api_pool/v1/; }
 location /dynamic/ { proxy_pass $runtime_target; }
 location / { proxy_pass http://127.0.0.1:3000; }
}`
	routes, err := Parse(text, "runtime")
	if err != nil || len(routes) != 5 {
		t.Fatal(err, routes)
	}
	byPath := map[string][]Route{}
	for _, r := range routes {
		byPath[r.Path] = append(byPath[r.Path], r)
		if r.File != "/etc/nginx/conf.d/default.conf" || r.Line < 1 {
			t.Fatal("lost runtime provenance", r)
		}
	}
	if byPath["/interface/"][0].Upstream != "http://course.dev.svc.cluster.local:8087" || byPath["/messages/"][0].Upstream != "http://message.dev.svc.cluster.local:8099" || !strings.Contains(byPath["/interface/"][0].Rewrite, "/$1") {
		t.Fatal(routes)
	}
	if len(byPath["/pool/"]) != 2 || byPath["/dynamic/"][0].Upstream != "" {
		t.Fatal(routes)
	}
}

func TestFrontendURLsCannotExposeCredentialsOrExecuteDynamicValues(t *testing.T) {
	routes, err := Parse(`server { location = /api {proxy_pass https://user:password@example.com/api?token=private; rewrite ^/api https://user:password@example.com/new?secret=yes permanent;} }`, "cm")
	if err != nil || len(routes) != 1 || routes[0].Upstream != "https://example.com/api" || strings.Contains(routes[0].Rewrite, "password") || strings.Contains(routes[0].Rewrite, "secret") {
		t.Fatal(err, routes)
	}
	for _, raw := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://x/\nheader", strings.Repeat("x", 2050)} {
		if SafeURL(raw) != "" {
			t.Fatal("unsafe URL", raw)
		}
	}
	for _, text := range []string{`server {location / {proxy_pass http://a;}`, `server {location / {proxy_pass "http://a;}}`, strings.Repeat("a", 513*1024)} {
		if _, e := Parse(text, "test"); e == nil {
			t.Fatal("accepted incomplete configuration")
		}
	}
}
