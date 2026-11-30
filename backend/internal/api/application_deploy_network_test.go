package api

import (
	"context"
	"encoding/json"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	netlisters "k8s.io/client-go/listers/networking/v1"
	"k8s.io/client-go/tools/cache"
	"strings"
	"testing"
)

func TestIngressPreviewChecksControllerAndRoutesAcrossNamespaces(t *testing.T) {
	s, token, _ := deploymentFixture(t)
	spec := newApplicationSpec()
	spec.Exposure = "both"
	spec.IngressClass = "traefik"
	ctx := context.Background()
	s.clientset.NetworkingV1().IngressClasses().Create(ctx, &netv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, metav1.CreateOptions{})
	p := applicationPlan(t, s, token, spec)
	if len(p.Endpoints) != 3 || !strings.Contains(p.Manifest, "type: NodePort") {
		t.Fatal(p)
	}
	var ing netv1.Ingress
	for _, r := range appdeploy.NetworkResources(spec) {
		if r.Kind == "ingress" {
			json.Unmarshal(r.JSON, &ing)
		}
	}
	ing.Namespace = "test-a"
	ing.Name = "foreign-private-routing"
	s.clientset.NetworkingV1().Ingresses("test-a").Create(ctx, &ing, metav1.CreateOptions{})
	raw, _ := json.Marshal(spec)
	body := scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(raw), 409)
	if strings.Contains(body, ing.Name) || strings.Contains(body, "test-a") {
		t.Fatal("conflict leaked foreign routing details")
	}
	spec.IngressHost = "new.example.org"
	spec.IngressClass = "missing"
	raw, _ = json.Marshal(spec)
	scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(raw), 409)
	for _, c := range []struct {
		host, path, oldHost, oldPath string
		overlap                      bool
	}{{"app.example.org", "/api", "*.example.org", "/", true}, {"app.example.org", "/api", "app.example.org", "/api/", true}, {"app.example.org", "/api", "app.example.org", "/apix", false}, {"nested.app.example.org", "/", "*.example.org", "/", false}} {
		if (ingressHostsOverlap(c.host, c.oldHost) && ingressPathsOverlap(c.path, c.oldPath)) != c.overlap {
			t.Fatal(c)
		}
	}
}
func TestNetworkVerificationRequiresRealPortAndMatchingIngress(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	spec := newApplicationSpec()
	spec.Exposure = "both"
	spec.IngressClass = "traefik"
	spec.Kind = "statefulset"
	ctx := context.Background()
	n := appdeploy.NetworkPlan(spec)
	j := &jobstore.Job{ID: "network-verification-123", Type: "application-create", Namespace: spec.Namespace, Target: spec.Kind + "/" + spec.Name, Params: map[string]any{"network": n}}
	if err := s.jobs.Create(j); err != nil {
		t.Fatal(err)
	}
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{})
	idx.Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}, Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.10"}}}})
	s.cache.Nodes = corelisters.NewNodeLister(idx)
	var ing netv1.Ingress
	for _, r := range appdeploy.NetworkResources(spec) {
		if r.Kind == "service" {
			var v corev1.Service
			json.Unmarshal(r.JSON, &v)
			if v.Spec.Type == corev1.ServiceTypeNodePort {
				v.Spec.Ports[0].NodePort = 31234
			}
			s.clientset.CoreV1().Services(spec.Namespace).Create(ctx, &v, metav1.CreateOptions{})
		} else {
			json.Unmarshal(r.JSON, &ing)
		}
	}
	if ok, _ := s.verifyApplicationNetwork(ctx, j); ok {
		t.Fatal("missing ingress counted as ready")
	}
	ing.Spec.Rules[0].Host = "wrong.example.org"
	s.clientset.NetworkingV1().Ingresses(spec.Namespace).Create(ctx, &ing, metav1.CreateOptions{})
	if ok, _ := s.verifyApplicationNetwork(ctx, j); ok {
		t.Fatal("wrong route counted as ready")
	}
	ing.Spec.Rules[0].Host = appdeploy.IngressHost(spec)
	s.clientset.NetworkingV1().Ingresses(spec.Namespace).Update(ctx, &ing, metav1.UpdateOptions{})
	if ok, detail := s.verifyApplicationNetwork(ctx, j); !ok {
		t.Fatal(detail)
	}
	j, _ = s.jobs.Get(j.ID)
	raw, _ := json.Marshal(j.Params["accessEndpoints"])
	if !strings.Contains(string(raw), "http://192.0.2.10:31234") || !strings.Contains(string(raw), "http://cyan-new-api.test-b.local/") {
		t.Fatal(string(raw))
	}
	v, _ := s.clientset.CoreV1().Services(spec.Namespace).Get(ctx, n.Service, metav1.GetOptions{})
	v.Spec.Ports[0].NodePort = 0
	s.clientset.CoreV1().Services(spec.Namespace).Update(ctx, v, metav1.UpdateOptions{})
	if ok, _ := s.verifyApplicationNetwork(ctx, j); ok {
		t.Fatal("unallocated port counted as ready")
	}
}
func TestExposedIngressEntriesRespectBusinessScope(t *testing.T) {
	s, token := scopeFixture(t)
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, name := range []string{"cyan-api", "gold-api"} {
		idx.Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test-b"}, Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{Host: name + ".example.org", IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Path: "/", Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: name, Port: netv1.ServiceBackendPort{Number: 8080}}}}}}}}}}})
	}
	s.cache.Ingresses = netlisters.NewIngressLister(idx)
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/exposed-endpoints?ns=test-b", "", 200)
	if !strings.Contains(body, "http://cyan-api.example.org/") || strings.Contains(body, "gold-api") || !strings.Contains(body, `"accessType":"ingress"`) {
		t.Fatal(body)
	}
}
