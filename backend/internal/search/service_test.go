package search

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"k3s-ops/backend/internal/k8s"
)

func searchFixture(t *testing.T, extra ...*corev1.Service) (*k8s.Cache, *corev1.Service) {
	t.Helper()
	f := informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0)
	f.Core().V1().Nodes().Informer()
	f.Core().V1().Pods().Informer()
	f.Core().V1().Services().Informer()
	f.Core().V1().PersistentVolumeClaims().Informer()
	f.Networking().V1().Ingresses().Informer()
	f.Apps().V1().Deployments().Informer()
	f.Apps().V1().StatefulSets().Informer()
	c := &k8s.Cache{Nodes: f.Core().V1().Nodes().Lister(), Pods: f.Core().V1().Pods().Lister(), Services: f.Core().V1().Services().Lister(), PVCs: f.Core().V1().PersistentVolumeClaims().Lister(), Ingresses: f.Networking().V1().Ingresses().Lister(), Deployments: f.Apps().V1().Deployments().Lister(), StatefulSets: f.Apps().V1().StatefulSets().Lister()}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "shopapp-api", Namespace: "test-b"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, ClusterIP: "10.43.1.20", ClusterIPs: []string{"10.43.1.20", "fd00::20"}, ExternalIPs: []string{"203.0.113.20"}, Ports: []corev1.ServicePort{
		{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080), NodePort: 30888, Protocol: corev1.ProtocolTCP},
		{Name: "dubbo", Port: 20880, TargetPort: intstr.FromString("rpc"), NodePort: 31818, Protocol: corev1.ProtocolTCP},
	}}}
	for _, s := range append([]*corev1.Service{service}, extra...) {
		if err := f.Core().V1().Services().Informer().GetStore().Add(s); err != nil {
			t.Fatal(err)
		}
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.237"}, {Type: corev1.NodeInternalIP, Address: "fd00::237"}, {Type: corev1.NodeHostName, Address: "worker.example"}}}}
	f.Core().V1().Nodes().Informer().GetStore().Add(node)
	f.Core().V1().Pods().Informer().GetStore().Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "cyan-api-pod", Namespace: "dev"}, Spec: corev1.PodSpec{NodeName: "worker", Containers: []corev1.Container{{Name: "app", Image: "registry.example/cyan/api:v21"}}}, Status: corev1.PodStatus{PodIP: "10.42.0.9"}})
	f.Apps().V1().Deployments().Informer().GetStore().Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "cyan-api", Namespace: "dev"}})
	f.Networking().V1().Ingresses().Informer().GetStore().Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "gateway", Namespace: "dev"}, Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{Host: "api.example.com"}}}})
	return c, service
}

func TestServicePortAndAddressQueries(t *testing.T) {
	cache, service := searchFixture(t)
	before := service.DeepCopy()
	for _, q := range []string{"30888", ":30888", "  ３１８１８  ", "test-b 31818", "NodePort dubbo 31818", "8080", "rpc", "10.43.1.20", "fd00::20", "shopapp-api.test-b.svc.cluster.local", "192.0.2.237:30888", "http://192.0.2.237:30888/health?x=1", "dubbo://192.0.2.237:31818", "[fd00::237]:30888", "http://[fd00::237]:30888/", "worker.example:30888", "10.43.1.20:80", "203.0.113.20:80", "shopapp-api.test-b.svc:80"} {
		t.Run(q, func(t *testing.T) {
			hits := searchServices(cache, NormalizeQuery(q), NodeAddresses(cache))
			if len(hits) != 1 || hits[0].Name != service.Name || hits[0].Namespace != service.Namespace {
				t.Fatalf("%q: %#v", q, hits)
			}
			if !strings.Contains(hits[0].Subtitle, "30888") || !strings.Contains(hits[0].Subtitle, "31818") {
				t.Fatalf("lost another port: %#v", hits[0])
			}
			u, err := url.Parse(hits[0].Target)
			if err != nil || u.Path != "/network" || u.Query().Get("ns") != "test-b" || u.Query().Get("service") != "shopapp-api" {
				t.Fatalf("unfocused target: %s", hits[0].Target)
			}
		})
	}
	for _, q := range []string{"dev 30888", "99999", ":30889", "192.0.2.999:30888", "192.0.2.237:8080", "10.43.1.20:30888", "https://other.example:30888/"} {
		if hits := searchServices(cache, q, NodeAddresses(cache)); len(hits) != 0 {
			t.Errorf("unrelated endpoint %q matched %#v", q, hits)
		}
	}
	if !reflect.DeepEqual(service, before) {
		t.Fatal("search reordered or mutated informer ports")
	}
	if hits := searchServices(cache, "31818", NodeAddresses(cache)); strings.Index(hits[0].Subtitle, "31818") > strings.Index(hits[0].Subtitle, "30888") {
		t.Fatal("matching port should be shown first")
	}
}

func TestExactNodePortRanksBeforeIncidentalNumbersAndLimit(t *testing.T) {
	var extras []*corev1.Service
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"} {
		extras = append(extras, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name + "-30888", Namespace: "dev"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Ports: []corev1.ServicePort{{Port: 80}}}})
	}
	c, _ := searchFixture(t, extras...)
	for range 10 {
		hits := searchServices(c, "30888", NodeAddresses(c))
		if len(hits) != limit || hits[0].Name != "shopapp-api" || hits[1].Name != "a-30888" {
			t.Fatalf("ranking/limit is unstable: %#v", hits)
		}
	}
}

func TestPortResultsPrecedeIncidentalOtherResourceNames(t *testing.T) {
	c, _ := searchFixture(t)
	results := append(Search(c, "30888").Results, Result{Kind: "node", Name: "node-30888"}, Result{Kind: "image", Name: "registry/app:30888"})
	SortResults(results)
	if len(results) < 3 || results[0].Kind != "service" || results[0].Name != "shopapp-api" {
		t.Fatalf("exact NodePort should be the first result: %#v", results)
	}
}

func TestOtherSearchKindsAndEmptyResults(t *testing.T) {
	c, _ := searchFixture(t)
	for _, tc := range []struct{ q, kind string }{{"dev cyan-api", "deployment"}, {"dev 10.42.0.9", "pod"}, {"dev :v21", "image"}, {"https://api.example.com/path", "ingress"}, {"worker", "node"}, {"30888", "service"}} {
		found := false
		for _, hit := range Search(c, tc.q).Results {
			found = found || hit.Kind == tc.kind
		}
		if !found {
			t.Errorf("lost %s result for %q", tc.kind, tc.q)
		}
	}
	for _, q := range []string{"", "　 ", "nothing-matches-here"} {
		data, _ := json.Marshal(Search(c, q))
		if !strings.Contains(string(data), `"results":[]`) {
			t.Errorf("empty results should be an array: %s", data)
		}
	}
}
