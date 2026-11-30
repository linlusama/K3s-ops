package auth

import "testing"

func TestApplicationScopeKeepsTypesInsideRoleBoundary(t *testing.T) {
	dev := &DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}
	front := &DataScope{AllBusinesses: true, Namespaces: []string{"dev", "test-b"}, ApplicationTypes: []string{"frontend"}}
	grant := combineScopes(true, dev, front)
	for _, tc := range []struct {
		ns, business, kind string
		allowed            bool
	}{
		{"dev", "gold", "backend", true}, {"dev", "cyan", "unknown", true}, {"test-b", "gold", "frontend", true}, {"test-b", "cyan", "frontend", true}, {"test-b", "gold", "backend", false}, {"test-b", "gold", "unknown", false}, {"production", "gold", "frontend", false},
	} {
		if grant.AllowsApplication(tc.ns, tc.business, tc.kind) != tc.allowed {
			t.Fatal(tc)
		}
	}
	if grant.Allows("test-b", "gold") || grant.AllowsAllBusinesses("test-b") {
		t.Fatal("type-only role became an untyped grant")
	}
	if !grant.Allows("dev", "gold") || !grant.AllowsAllBusinesses("dev") {
		t.Fatal("legacy backend grant lost")
	}
	read := &DataScope{AllBusinesses: true, AllNamespaces: true}
	if !combineScopes(false, read, grant).AllowsApplication("test-b", "gold", "frontend") || combineScopes(false, read, grant).AllowsApplication("test-b", "gold", "backend") {
		t.Fatal("readonly role widened write scope")
	}
}

func TestApplicationScopeTokenCeilingsAndCloning(t *testing.T) {
	front := &DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}, ApplicationTypes: []string{"frontend"}}
	if !front.Covers(&DataScope{Businesses: []string{"gold"}, Namespaces: []string{"test-b"}, ApplicationTypes: []string{"frontend"}}) {
		t.Fatal("frontend ceiling denied")
	}
	for _, scope := range []*DataScope{nil, {AllBusinesses: true, Namespaces: []string{"test-b"}}, {AllBusinesses: true, Namespaces: []string{"test-b"}, ApplicationTypes: []string{"backend"}}, {AllBusinesses: true, Namespaces: []string{"dev"}, ApplicationTypes: []string{"frontend"}}} {
		if front.Covers(scope) {
			t.Fatal("token ceiling widened", scope)
		}
	}
	copy := front.Clone()
	copy.ApplicationTypes[0] = "backend"
	if front.ApplicationTypes[0] != "frontend" {
		t.Fatal("shared type slice")
	}
	if !(&DataScope{AllBusinesses: true, AllNamespaces: true}).Covers(front) {
		t.Fatal("administrator cannot grant narrower scope")
	}
	for _, types := range [][]string{{"unknown"}, {"frontend", "frontend"}, {"frontend", "production"}} {
		if validateScope(&DataScope{ApplicationTypes: types}) == nil {
			t.Fatal("invalid types accepted", types)
		}
	}
	p := Principal{Actions: []string{"jenkins.trigger"}, ActionScopes: map[string]*DataScope{"jenkins.trigger": front}, Token: PersonalToken{Limits: PersonalLimits{Clusters: []string{"main"}, Scope: front}}}
	if !p.AllowsAction("jenkins.trigger", "main", "test-b", "gold", "deployment", "web", "frontend") || p.AllowsAction("jenkins.trigger", "main", "test-b", "gold", "deployment", "api", "backend") || p.AllowsAction("jenkins.trigger", "main", "test-b", "gold", "deployment", "web") {
		t.Fatal("principal type boundary missing")
	}
}
