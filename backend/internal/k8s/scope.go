package k8s

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	appsv1 "k8s.io/client-go/listers/apps/v1"
	corev1 "k8s.io/client-go/listers/core/v1"
	eventsv1 "k8s.io/client-go/listers/events/v1"
	netv1 "k8s.io/client-go/listers/networking/v1"
	storagev1 "k8s.io/client-go/listers/storage/v1"
	"k8s.io/client-go/tools/cache"
)

func filteredIndex[T metav1.Object](items []T, kind string, allow func(string, string, string) bool) cache.Indexer {
	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	for _, v := range items {
		if allow(kind, v.GetNamespace(), v.GetName()) {
			_ = idx.Add(v)
		}
	}
	return idx
}
func (c *Cache) Filter(allow func(string, string, string) bool) *Cache {
	out := *c
	if c.Nodes != nil {
		items, _ := c.Nodes.List(labels.Everything())
		out.Nodes = corev1.NewNodeLister(filteredIndex(items, "node", allow))
	}
	if c.Namespaces != nil {
		items, _ := c.Namespaces.List(labels.Everything())
		out.Namespaces = corev1.NewNamespaceLister(filteredIndex(items, "namespace", allow))
	}
	if c.Pods != nil {
		items, _ := c.Pods.List(labels.Everything())
		out.Pods = corev1.NewPodLister(filteredIndex(items, "pod", allow))
	}
	if c.Services != nil {
		items, _ := c.Services.List(labels.Everything())
		out.Services = corev1.NewServiceLister(filteredIndex(items, "service", allow))
	}
	if c.PVCs != nil {
		items, _ := c.PVCs.List(labels.Everything())
		out.PVCs = corev1.NewPersistentVolumeClaimLister(filteredIndex(items, "persistentvolumeclaim", allow))
	}
	if c.PVs != nil {
		items, _ := c.PVs.List(labels.Everything())
		out.PVs = corev1.NewPersistentVolumeLister(filteredIndex(items, "persistentvolume", allow))
	}
	if c.ConfigMaps != nil {
		items, _ := c.ConfigMaps.List(labels.Everything())
		out.ConfigMaps = corev1.NewConfigMapLister(filteredIndex(items, "configmap", allow))
	}
	if c.Deployments != nil {
		items, _ := c.Deployments.List(labels.Everything())
		out.Deployments = appsv1.NewDeploymentLister(filteredIndex(items, "deployment", allow))
	}
	if c.StatefulSets != nil {
		items, _ := c.StatefulSets.List(labels.Everything())
		out.StatefulSets = appsv1.NewStatefulSetLister(filteredIndex(items, "statefulset", allow))
	}
	if c.ReplicaSets != nil {
		items, _ := c.ReplicaSets.List(labels.Everything())
		out.ReplicaSets = appsv1.NewReplicaSetLister(filteredIndex(items, "replicaset", allow))
	}
	if c.DaemonSets != nil {
		items, _ := c.DaemonSets.List(labels.Everything())
		out.DaemonSets = appsv1.NewDaemonSetLister(filteredIndex(items, "daemonset", allow))
	}
	if c.Ingresses != nil {
		items, _ := c.Ingresses.List(labels.Everything())
		out.Ingresses = netv1.NewIngressLister(filteredIndex(items, "ingress", allow))
	}
	if c.StorageClasses != nil {
		items, _ := c.StorageClasses.List(labels.Everything())
		out.StorageClasses = storagev1.NewStorageClassLister(filteredIndex(items, "storageclass", allow))
	}
	if c.Events != nil {
		items, _ := c.Events.List(labels.Everything())
		out.Events = eventsv1.NewEventLister(filteredIndex(items, "event", allow))
	}
	if c.SecretMeta != nil {
		items, _ := c.SecretMeta.List(labels.Everything())
		metas := []metav1.Object{}
		for _, item := range items {
			if m, ok := item.(metav1.Object); ok {
				metas = append(metas, m)
			}
		}
		out.SecretMeta = cache.NewGenericLister(filteredIndex(metas, "secret", allow), schema.GroupResource{Resource: "secrets"})
	}
	return &out
}
