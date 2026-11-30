package api

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/search"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

func TestSearchNodePortRespectsNamespaceBusinessAndPagePermissions(t *testing.T) {
	s, token := scopeFixture(t)
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, tc := range []struct {
		namespace, name string
		port            int32
	}{{"test-b", "cyan-api", 31001}, {"test-b", "gold-api", 31002}, {"test-b", "shared", 31003}, {"test-a", "cyan-api", 31004}} {
		selector := map[string]string{"app": tc.name}
		if tc.name == "shared" {
			selector = map[string]string{"shared": "yes"}
		}
		index.Add(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: tc.namespace}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: selector, Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080), NodePort: tc.port}}}})
	}
	s.cache.Services = corelisters.NewServiceLister(index)
	nodes := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	nodes.Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.237"}}}})
	s.cache.Nodes = corelisters.NewNodeLister(nodes)
	r := s.Router()
	for _, q := range []string{"31001", "３１００１", "test-b 31001", "http://192.0.2.237:31001/path"} {
		body := scopeCall(t, r, token, "GET", "/search?q="+url.QueryEscape(q), "", 200)
		var out struct{ Data search.Response }
		if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Data.Results) != 1 || out.Data.Results[0].Name != "cyan-api" {
			t.Fatalf("authorized service missing for %q: %s", q, body)
		}
	}
	for _, q := range []string{"31002", "31003", "31004", "192.0.2.237:31002"} {
		body := scopeCall(t, r, token, "GET", "/search?q="+url.QueryEscape(q), "", 200)
		var out struct{ Data search.Response }
		json.Unmarshal([]byte(body), &out)
		if out.Data.Total != 0 {
			t.Fatalf("search leaked foreign/shared services: %s", body)
		}
	}
	body := scopeCall(t, r, token, "GET", "/namespaces/test-b/services", "", 200)
	var out struct{ Data []serviceRow }
	json.Unmarshal([]byte(body), &out)
	if len(out.Data) != 1 || len(out.Data[0].PortDetails) != 1 || out.Data[0].PortDetails[0].NodePort != 31001 || len(out.Data[0].NodeAddresses) != 1 {
		t.Fatalf("missing scoped search metadata: %s", body)
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "仅搜索", Permissions: []string{"page.search"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	body = scopeCall(t, r, token, "GET", "/search?q=31001", "", 200)
	if strings.Contains(body, `"name":"cyan-api"`) {
		t.Fatal("search returned a service whose destination page is forbidden")
	}
}

func TestSearchRejectsEmptyAndOversizedNormalizedQueries(t *testing.T) {
	s, token := scopeFixture(t)
	for _, q := range []string{" ", "　　", "a", strings.Repeat("x", 257)} {
		scopeCall(t, s.Router(), token, "GET", "/search?q="+url.QueryEscape(q), "", 400)
	}
}
