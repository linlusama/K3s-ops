package api

import (
	"k3s-ops/backend/internal/k8s"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	appslisters "k8s.io/client-go/listers/apps/v1"
	"k8s.io/client-go/tools/cache"
	"reflect"
	"testing"
)

func TestServiceWorkloadsFollowPodTemplateAndNamespace(t *testing.T) {
	d := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	st := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, item := range []struct{ ns, name, app string }{{"test-b", "cyan-api", "cyan"}, {"test-a", "gold-api", "cyan"}, {"test-b", "other-api", "other"}} {
		d.Add(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: item.ns, Name: item.name}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": item.app, "tier": "backend"}}}}})
	}
	s := &Server{cache: &k8s.Cache{Deployments: appslisters.NewDeploymentLister(d), StatefulSets: appslisters.NewStatefulSetLister(st)}}
	got := s.serviceWorkloads("test-b", map[string]string{"app": "cyan", "tier": "backend"})
	if !reflect.DeepEqual(got, []string{"deployment/cyan-api"}) {
		t.Fatal(got)
	}
	if got = s.serviceWorkloads("test-b", nil); len(got) != 0 {
		t.Fatalf("empty selector matched: %v", got)
	}
	if got = s.serviceWorkloads("test-b", map[string]string{"app": "cyan", "tier": "frontend"}); len(got) != 0 {
		t.Fatal(got)
	}
}
