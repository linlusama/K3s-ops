package api

import (
	"encoding/json"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/k8s"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	appslisters "k8s.io/client-go/listers/apps/v1"
	corelisters "k8s.io/client-go/listers/core/v1"
	netlisters "k8s.io/client-go/listers/networking/v1"
	"k8s.io/client-go/tools/cache"
)

func TestExposedServiceGroupUsesMetadataAndSelectorOwnership(t *testing.T) {
	for _, tc := range []struct {
		name, serviceName, serviceType, ownerType, podType, ownerKind, ownerNS, want string
		selector, conflict, unknown                                                  bool
	}{
		{name: "service label", serviceName: "portal", serviceType: "frontend", want: "frontend"},
		{name: "explicit backend overrides name", serviceName: "portal-fe", serviceType: "backend", want: "backend"},
		{name: "deployment metadata", serviceName: "portal", ownerType: "frontend", selector: true, want: "frontend"},
		{name: "pod template metadata", serviceName: "portal", podType: "frontend", selector: true, want: "frontend"},
		{name: "statefulset metadata", serviceName: "portal", ownerType: "frontend", ownerKind: "statefulset", selector: true, want: "frontend"},
		{name: "namespace isolation", serviceName: "portal", ownerType: "frontend", ownerNS: "other", selector: true, want: "backend"},
		{name: "selectorless service", serviceName: "portal", ownerType: "frontend", want: "backend"},
		{name: "legacy frontend", serviceName: "portal-fe", selector: true, want: "frontend"},
		{name: "legacy middleware", serviceName: "redis-access", want: "middleware"},
		{name: "conflicting owners", serviceName: "portal", ownerType: "frontend", selector: true, conflict: true, want: "backend"},
		{name: "untyped owner", serviceName: "portal", ownerType: "frontend", selector: true, unknown: true, want: "backend"},
		{name: "unknown service type falls back to owner", serviceName: "portal", serviceType: "future", ownerType: "frontend", selector: true, want: "frontend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := func() cache.Indexer {
				return cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
			}
			deployments, statefulsets := index(), index()
			ns := tc.ownerNS
			if ns == "" {
				ns = "dev"
			}
			metadata := metav1.ObjectMeta{Name: tc.serviceName, Namespace: ns, Labels: map[string]string{appdeploy.ApplicationTypeLabel: tc.ownerType}}
			template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "portal", appdeploy.ApplicationTypeLabel: tc.podType}}}
			if tc.ownerKind == "statefulset" {
				statefulsets.Add(&appsv1.StatefulSet{ObjectMeta: metadata, Spec: appsv1.StatefulSetSpec{Template: template}})
			} else {
				deployments.Add(&appsv1.Deployment{ObjectMeta: metadata, Spec: appsv1.DeploymentSpec{Template: template}})
			}
			if tc.conflict || tc.unknown {
				second := metadata.DeepCopy()
				second.Name += "-second"
				second.Labels = map[string]string{appdeploy.ApplicationTypeLabel: "backend"}
				if tc.unknown {
					second.Labels = nil
				}
				deployments.Add(&appsv1.Deployment{ObjectMeta: *second, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "portal"}}}}})
			}
			s := &Server{cache: &k8s.Cache{Deployments: appslisters.NewDeploymentLister(deployments), StatefulSets: appslisters.NewStatefulSetLister(statefulsets)}}
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: tc.serviceName, Namespace: "dev", Labels: map[string]string{appdeploy.ApplicationTypeLabel: tc.serviceType}}}
			if tc.selector {
				svc.Spec.Selector = map[string]string{"app": "portal"}
			}
			workloads := s.serviceWorkloads(svc.Namespace, svc.Spec.Selector)
			if got := s.exposedServiceGroup(svc, workloads); got != tc.want {
				t.Fatalf("group = %q, want %q; matched owners: %v", got, tc.want, workloads)
			}
		})
	}
}

func TestExposedUsesSelectedWorkloadTypeForNodePortAndIngress(t *testing.T) {
	s, token := scopeFixture(t)
	index := func() cache.Indexer {
		return cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	}
	deployments, services, ingresses, nodes := index(), index(), index(), index()
	name, ns := "golden-dev-admin", "test-b"
	selector := map[string]string{"app": name}
	deployments.Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{appdeploy.ApplicationTypeLabel: "frontend"}}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: selector}}}})
	services.Add(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: selector, Ports: []corev1.ServicePort{{Name: "http", Port: 80, NodePort: 30265}}}})
	ingresses.Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: netv1.IngressSpec{Rules: []netv1.IngressRule{{Host: "portal.example.test", IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Path: "/", Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: name, Port: netv1.ServiceBackendPort{Number: 80}}}}}}}}}}})
	nodes.Add(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}, Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.10"}}}})
	s.cache.Deployments = appslisters.NewDeploymentLister(deployments)
	s.cache.Services = corelisters.NewServiceLister(services)
	s.cache.Ingresses = netlisters.NewIngressLister(ingresses)
	s.cache.Nodes = corelisters.NewNodeLister(nodes)
	s.cat.Upsert(catalog.Entry{Namespace: ns, Kind: "deployment", Name: name, BusinessGroup: "cyan"})
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/exposed-endpoints?ns="+ns, "", 200)
	var result struct {
		Data struct {
			Items []exposedRow `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data.Items) != 2 {
		t.Fatalf("expected both access methods: %s", body)
	}
	for _, row := range result.Data.Items {
		if row.Group != "frontend" || row.Name != name || len(row.Workloads) != 1 || row.Workloads[0] != "deployment/"+name {
			t.Fatalf("explicit frontend lost for %s: %+v", row.AccessType, row)
		}
	}
}
