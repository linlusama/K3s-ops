package api

import (
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	applisters "k8s.io/client-go/listers/apps/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	"k8s.io/client-go/tools/cache"
)

func TestUnregisteredNamespaceBrowsingIsCompleteScopedAndReadOnly(t *testing.T) {
	s, limited := scopeFixture(t)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	index := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, name := range []string{"test-a", "test-b", "default", "k3s-ops"} {
		index.Add(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	}
	s.cache.Namespaces = corelisters.NewNamespaceLister(index)
	deps := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	count := int32(2)
	deps.Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "paddleocr-vl", Namespace: "default"}, Spec: appsv1.DeploymentSpec{Replicas: &count}, Status: appsv1.DeploymentStatus{ReadyReplicas: 2}})
	s.cache.Deployments = applisters.NewDeploymentLister(deps)
	body := scopeCall(t, s.Router(), admin, "GET", "/environments", "", 200)
	var envs struct{ Data []envRow }
	json.Unmarshal([]byte(body), &envs)
	seen := map[string]bool{}
	for _, e := range envs.Data {
		for _, ns := range e.Namespaces {
			if seen[ns] {
				t.Fatal("namespace counted twice", ns)
			}
			seen[ns] = true
		}
		if e.ID == namespaceEnvironmentID("default") && (len(e.Namespaces) != 1 || e.Namespaces[0] != "default" || e.Stats.Deployments.Total != 1 || e.Stats.Deployments.Ready != 1) {
			t.Fatal("default statistics or namespace scope incorrect", e)
		}
	}
	if !seen["default"] || !seen["k3s-ops"] {
		t.Fatal("unregistered namespaces omitted")
	}
	if _, ok := s.reg.EnvironmentByID(namespaceEnvironmentID("default")); ok {
		t.Fatal("read-only namespace view registered as deployment environment")
	}
	body = scopeCall(t, s.Router(), admin, "GET", "/namespaces?environmentId=namespace:default", "", 200)
	var ns struct{ Data []nsRow }
	json.Unmarshal([]byte(body), &ns)
	if len(ns.Data) != 1 || ns.Data[0].Name != "default" || ns.Data[0].EnvironmentID != namespaceEnvironmentID("default") {
		t.Fatal("default namespace filter incorrect", body)
	}
	body = scopeCall(t, s.Router(), admin, "GET", "/namespaces?environmentId=unassigned", "", 200)
	json.Unmarshal([]byte(body), &ns)
	if len(ns.Data) != 2 {
		t.Fatal("legacy unassigned filter broke")
	}
	body = scopeCall(t, s.Router(), limited, "GET", "/environments", "", 200)
	if strings.Contains(body, "default") || strings.Contains(body, "k3s-ops") {
		t.Fatal("unauthorized namespace leaked")
	}
	scopeCall(t, s.Router(), admin, "GET", "/clusters/test/skywalking/services?environment=namespace:default&range=1h", "", 200)
	scopeCall(t, s.Router(), admin, "GET", "/clusters/test/skywalking/services?environment=namespace:default&ns=test-b&range=1h", "", 400)
	scopeCall(t, s.Router(), limited, "GET", "/clusters/test/skywalking/services?environment=namespace:default&range=1h", "", 404)
}
