package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	corelisters "k8s.io/client-go/listers/core/v1"
	ktesting "k8s.io/client-go/testing"
	kcache "k8s.io/client-go/tools/cache"
)

func TestNodePortMappingsUseClusterAllocationAndCurrentWebPermissions(t *testing.T) {
	s, browser := scopeFixture(t)
	d, err := s.cache.Deployments.Deployments("test-b").Get("cyan-api")
	if err != nil {
		t.Fatal(err)
	}
	d = d.DeepCopy()
	d.UID = "cyan-deployment-uid"
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "cyan-api"}}
	d.Spec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 8080}}
	client := fake.NewSimpleClientset(d)
	s.clientset = client
	nodes := kcache.NewIndexer(kcache.MetaNamespaceKeyFunc, nil)
	services := kcache.NewIndexer(kcache.MetaNamespaceKeyFunc, kcache.Indexers{kcache.NamespaceIndex: kcache.MetaNamespaceIndexFunc})
	nodes.Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{
		Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		Addresses:  []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.15"}},
	}})
	s.cache.Nodes = corelisters.NewNodeLister(nodes)
	s.cache.Services = corelisters.NewServiceLister(services)
	createCalls := 0
	client.PrependReactor("create", "services", func(a ktesting.Action) (bool, runtime.Object, error) {
		createCalls++
		svc := a.(ktesting.CreateAction).GetObject().(*corev1.Service).DeepCopy()
		p := &svc.Spec.Ports[0]
		if p.NodePort != 0 || p.Port != 8080 || p.TargetPort.IntVal != 8080 ||
			svc.Spec.Type != corev1.ServiceTypeNodePort || svc.Spec.Selector["app"] != "cyan-api" {
			t.Fatalf("incorrect allocation request: %+v", svc.Spec)
		}
		p.NodePort = 31120 + int32(createCalls)
		svc.UID = types.UID(svc.Name + "-uid")
		svc.ResourceVersion = "1"
		if err := client.Tracker().Create(a.GetResource(), svc, a.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, svc, services.Add(svc)
	})
	if err := s.auth.EnablePersonalTokens(filepath.Join(t.TempDir(), "personal.json")); err != nil {
		t.Fatal(err)
	}
	_, mcp, err := s.auth.CreatePersonal("limited", auth.CreatePersonalToken{
		Name: "test", ExpiresInDays: 1, InheritWebPermissions: true, Limits: auth.PersonalLimits{Clusters: []string{"test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const route = "/workloads/deployment/cyan-api/nodeport-mappings"
	path := "/namespaces/test-b" + route
	read := func(credential string) map[string]any {
		t.Helper()
		return autoCall(t, s, credential, "GET", path, "", 200)["data"].(map[string]any)
	}
	discover := func(write bool) {
		t.Helper()
		data := autoCall(t, s, mcp, "GET", "/automation/page-actions?page=applications", "", 200)["data"].(map[string]any)
		var found []string
		for _, item := range data["actions"].([]any) {
			id := item.(map[string]any)["id"].(string)
			if strings.Contains(id, "/nodeport-mappings") {
				found = append(found, strings.Fields(id)[0])
			}
		}
		want := []string{"GET"}
		if write {
			want = []string{"DELETE", "GET", "POST"}
		}
		if !slices.Equal(found, want) {
			t.Fatalf("discovered actions %v, want %v", found, want)
		}
	}
	initial := read(browser)
	if initial["workloadUID"] != string(d.UID) || initial["editable"] != true || len(initial["ports"].([]any)) != 1 {
		t.Fatal(initial)
	}
	discover(true)
	post := func(credential, protocol, uid string, port, status int) map[string]any {
		t.Helper()
		return autoCall(t, s, credential, "POST", path,
			environmentJSON(nodePortInput{WorkloadUID: uid, Protocol: protocol, TargetPort: int32(port)}), status)
	}
	post(browser, "HTTP", "stale-uid", 8080, 409)
	post(browser, "HTTP", string(d.UID), 65536, 400)
	post(browser, "sctp", string(d.UID), 8080, 400)
	foreign := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: d.Namespace, Labels: d.Spec.Selector.MatchLabels}}
	if _, err := client.CoreV1().Pods(d.Namespace).Create(context.Background(), foreign, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	post(browser, "HTTP", string(d.UID), 8080, 409)
	client.CoreV1().Pods(d.Namespace).Delete(context.Background(), foreign.Name, metav1.DeleteOptions{})
	created := post(browser, "HTTP", string(d.UID), 8080, 200)["data"].(map[string]any)
	if created["nodePort"] != float64(31121) || created["address"] != "http://192.0.2.15:31121/" {
		t.Fatal(created)
	}
	repeat := post(mcp, "http", string(d.UID), 8080, 200)["data"].(map[string]any)
	if repeat["service"] != created["service"] || repeat["nodePort"] != created["nodePort"] {
		t.Fatal("repeated submission did not reuse allocated port")
	}
	post(mcp, "TCP", string(d.UID), 8080, 409)
	udp := post(mcp, "UDP", string(d.UID), 8080, 200)["data"].(map[string]any)
	if udp["nodePort"] != float64(31122) || udp["address"] != "192.0.2.15:31122" || createCalls != 2 {
		t.Fatal(udp, createCalls)
	}
	listed := read(mcp)
	if len(listed["items"].([]any)) != 2 {
		t.Fatal(listed)
	}
	raw := scopeCall(t, s.Router(), browser, "GET", "/clusters/test/exposed-endpoints?ns=test-b", "", 200)
	var directory struct{ Data struct{ Items []exposedRow } }
	if err := json.Unmarshal([]byte(raw), &directory); err != nil {
		t.Fatal(err)
	}
	if len(directory.Data.Items) != 2 {
		t.Fatal(directory)
	}
	for _, row := range directory.Data.Items {
		if !slices.Equal(row.Workloads, []string{"deployment/cyan-api"}) || row.ServicePort != 8080 ||
			row.NodePort == 31122 && (row.Protocol != "UDP" || !slices.Equal(row.Addresses, []string{"192.0.2.15:31122"})) {
			t.Fatal(row)
		}
	}
	autoCall(t, s, mcp, "GET", "/namespaces/test-a"+route, "", 403)
	autoCall(t, s, mcp, "GET", strings.Replace(path, "cyan-api", "gold-api", 1), "", 403)
	removePath := path + "/" + created["service"].(string)
	autoCall(t, s, mcp, "DELETE", removePath+"?uid=stale-service", "", 409)
	ing := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "uses-mapping", Namespace: d.Namespace}, Spec: netv1.IngressSpec{
		DefaultBackend: &netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: created["service"].(string)}},
	}}
	client.NetworkingV1().Ingresses(d.Namespace).Create(context.Background(), ing, metav1.CreateOptions{})
	removePath += "?uid=" + created["serviceUID"].(string)
	autoCall(t, s, mcp, "DELETE", removePath, "", 409)
	client.NetworkingV1().Ingresses(d.Namespace).Delete(context.Background(), ing.Name, metav1.DeleteOptions{})
	autoCall(t, s, mcp, "DELETE", removePath, "", 200)
	if len(read(mcp)["items"].([]any)) != 1 {
		t.Fatal("mapping still exists after deletion")
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程只读", Permissions: []string{"page.applications"},
		Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	discover(false)
	if read(mcp)["editable"] != false {
		t.Fatal("read-only caller offered write actions")
	}
	post(mcp, "HTTP", string(d.UID), 8080, 403)
	autoCall(t, s, mcp, "DELETE", path+"/"+udp["service"].(string)+"?uid="+udp["serviceUID"].(string), "", 403)
	for _, a := range client.Actions() {
		if a.GetResource().Resource == "deployments" && a.GetVerb() != "get" && a.GetVerb() != "list" {
			t.Fatal("mapping touched workload", a)
		}
	}
}

func TestNodePortRequiresSelectorsThatCanMapWithoutChangingMeaning(t *testing.T) {
	w := &environmentWorkload{
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "sample", "tier": "api"}}},
		Selector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"sample"}},
			{Key: "tier", Operator: metav1.LabelSelectorOpIn, Values: []string{"api"}},
		}},
	}
	if match := nodePortSelector(w); len(match) != 2 || match["tier"] != "api" {
		t.Fatal(match)
	}
	w.Selector.MatchExpressions[1].Values = []string{"api", "portal"}
	if match := nodePortSelector(w); match != nil {
		t.Fatal("non-equivalent Service selector", match)
	}
	if address := nodePortAddress("2001:db8::17", 31121, "https"); address != "https://[2001:db8::17]:31121/" {
		t.Fatal(address)
	}
}
