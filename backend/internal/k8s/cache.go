package k8s

import (
	"context"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	appsv1listers "k8s.io/client-go/listers/apps/v1"
	corev1listers "k8s.io/client-go/listers/core/v1"
	eventsv1listers "k8s.io/client-go/listers/events/v1"
	networkingv1listers "k8s.io/client-go/listers/networking/v1"
	storagev1listers "k8s.io/client-go/listers/storage/v1"
	"k8s.io/client-go/metadata"
	metadatainformer "k8s.io/client-go/metadata/metadatainformer"
	"k8s.io/client-go/tools/cache"
)

// Cache 全站数据地基：SharedInformer(常规资源) + metadata-only informer(Secret)。
// resyncPeriod=0：只读快照由 watch 增量维护，避免无谓全量重放。
type Cache struct {
	factory     informers.SharedInformerFactory
	metaFactory metadatainformer.SharedInformerFactory
	clientset   kubernetes.Interface

	Nodes          corev1listers.NodeLister
	Namespaces     corev1listers.NamespaceLister
	Pods           corev1listers.PodLister
	Services       corev1listers.ServiceLister
	PVCs           corev1listers.PersistentVolumeClaimLister
	PVs            corev1listers.PersistentVolumeLister
	ConfigMaps     corev1listers.ConfigMapLister
	Deployments    appsv1listers.DeploymentLister
	StatefulSets   appsv1listers.StatefulSetLister
	ReplicaSets    appsv1listers.ReplicaSetLister
	DaemonSets     appsv1listers.DaemonSetLister
	Ingresses      networkingv1listers.IngressLister
	StorageClasses storagev1listers.StorageClassLister
	Events         eventsv1listers.EventLister
	SecretMeta     cache.GenericLister // 仅 ObjectMeta；data 不进进程内存

	informers     []cache.SharedIndexInformer
	informerNames []string
}

// NewCache 注册所有 informer（未启动）。
func NewCache(cs kubernetes.Interface, mi metadata.Interface) *Cache {
	f := informers.NewSharedInformerFactory(cs, 0)
	c := &Cache{
		factory:   f,
		clientset: cs,
	}

	reg := func(name string, inf cache.SharedIndexInformer) {
		c.informers = append(c.informers, inf)
		c.informerNames = append(c.informerNames, name)
	}

	reg("nodes", f.Core().V1().Nodes().Informer())
	reg("namespaces", f.Core().V1().Namespaces().Informer())
	reg("pods", f.Core().V1().Pods().Informer())
	reg("services", f.Core().V1().Services().Informer())
	reg("persistentvolumeclaims", f.Core().V1().PersistentVolumeClaims().Informer())
	reg("persistentvolumes", f.Core().V1().PersistentVolumes().Informer())
	reg("configmaps", f.Core().V1().ConfigMaps().Informer())
	reg("deployments", f.Apps().V1().Deployments().Informer())
	reg("statefulsets", f.Apps().V1().StatefulSets().Informer())
	reg("replicasets", f.Apps().V1().ReplicaSets().Informer()) // Pod→Deployment 归属链必需
	reg("daemonsets", f.Apps().V1().DaemonSets().Informer())
	reg("ingresses", f.Networking().V1().Ingresses().Informer())
	reg("storageclasses", f.Storage().V1().StorageClasses().Informer())
	reg("events", f.Events().V1().Events().Informer())

	// Secret 只缓存元数据（名称/类型/标签），机制上杜绝值进入进程内存。
	if mi != nil {
		c.metaFactory = metadatainformer.NewSharedInformerFactory(mi, 0)
		secInf := c.metaFactory.ForResource(corev1.SchemeGroupVersion.WithResource("secrets"))
		c.SecretMeta = secInf.Lister()
		reg("secrets-metadata", secInf.Informer())
	}

	c.Nodes = f.Core().V1().Nodes().Lister()
	c.Namespaces = f.Core().V1().Namespaces().Lister()
	c.Pods = f.Core().V1().Pods().Lister()
	c.Services = f.Core().V1().Services().Lister()
	c.PVCs = f.Core().V1().PersistentVolumeClaims().Lister()
	c.PVs = f.Core().V1().PersistentVolumes().Lister()
	c.ConfigMaps = f.Core().V1().ConfigMaps().Lister()
	c.Deployments = f.Apps().V1().Deployments().Lister()
	c.StatefulSets = f.Apps().V1().StatefulSets().Lister()
	c.ReplicaSets = f.Apps().V1().ReplicaSets().Lister()
	c.DaemonSets = f.Apps().V1().DaemonSets().Lister()
	c.Ingresses = f.Networking().V1().Ingresses().Lister()
	c.StorageClasses = f.Storage().V1().StorageClasses().Lister()
	c.Events = f.Events().V1().Events().Lister()
	return c
}

// StartAndWait 启动全部 informer 并阻塞等待初始同步。
// 关键语义：stopCh 必须是进程生命周期（watch 持续供数据），
// timeout 只约束"等待同步完成"——绝不能把超时 ctx 当 stopCh 传给 Start，
// 否则超时后 informer 停止 watch，缓存永远停留在初始快照（真实踩过的坑）。
func (c *Cache) StartAndWait(stopCh <-chan struct{}, timeout time.Duration) error {
	c.factory.Start(stopCh)
	if c.metaFactory != nil {
		c.metaFactory.Start(stopCh)
	}

	waitCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	synced := make([]cache.InformerSynced, 0, len(c.informers))
	for _, inf := range c.informers {
		synced = append(synced, inf.HasSynced)
	}
	if !cache.WaitForCacheSync(waitCtx.Done(), synced...) {
		var pending []string
		for i, inf := range c.informers {
			if !inf.HasSynced() {
				pending = append(pending, c.informerNames[i])
			}
		}
		return fmt.Errorf("informer 同步超时（%s），未同步: %v", timeout, pending)
	}
	return nil
}

// AllPods 返回全集群非终态语义下的 Pod 快照（含终态，由调用方过滤）。
func (c *Cache) AllPods() []*corev1.Pod {
	pods, _ := c.Pods.List(labels.Everything())
	return pods
}

// PodsIn 返回某命名空间的全部 Pod。
func (c *Cache) PodsIn(ns string) []*corev1.Pod {
	pods, _ := c.Pods.Pods(ns).List(labels.Everything())
	return pods
}

// PodsForWorkload 返回归属于指定工作负载的 Pod。
// 归属链：Deployment ← ReplicaSet ← Pod；StatefulSet/DaemonSet ← Pod。
func (c *Cache) PodsForWorkload(ns, kind, name string) []*corev1.Pod {
	var out []*corev1.Pod
	for _, p := range c.PodsIn(ns) {
		if k, n, ok := c.OwningWorkload(p); ok && k == kind && n == name {
			out = append(out, p)
		}
	}
	return out
}

// OwningWorkload 解析 Pod 的直接控制器归属（Deployment 借道 ReplicaSet）。
func (c *Cache) OwningWorkload(pod *corev1.Pod) (kind, name string, ok bool) {
	for _, ref := range pod.OwnerReferences {
		switch ref.Kind {
		case "ReplicaSet":
			if rs, err := c.ReplicaSets.ReplicaSets(pod.Namespace).Get(ref.Name); err == nil {
				for _, r2 := range rs.OwnerReferences {
					if r2.Kind == "Deployment" && r2.Controller != nil && *r2.Controller {
						return "deployment", r2.Name, true
					}
				}
			}
			return "replicaset", ref.Name, true // 独立 RS（如回滚悬挂）
		case "Deployment":
			return "deployment", ref.Name, true
		case "StatefulSet":
			return "statefulset", ref.Name, true
		case "DaemonSet":
			return "daemonset", ref.Name, true
		case "Job":
			return "job", ref.Name, true
		}
	}
	return "", "", false
}

// NodeRoles 从节点标签解析角色列表（control-plane/etcd/master → 简化展示）。
func NodeRoles(node *corev1.Node) []string {
	var roles []string
	l := node.Labels
	if _, ok := l["node-role.kubernetes.io/control-plane"]; ok {
		roles = append(roles, "control-plane")
	} else if _, ok := l["node-role.kubernetes.io/master"]; ok {
		roles = append(roles, "control-plane")
	}
	if _, ok := l["node-role.kubernetes.io/etcd"]; ok {
		roles = append(roles, "etcd")
	}
	if len(roles) == 0 {
		roles = append(roles, "worker")
	}
	return roles
}

// NodeReady 判断节点 Ready 条件。
func NodeReady(node *corev1.Node) bool {
	for _, cond := range node.Status.Conditions {
		if cond.Type == corev1.NodeReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

// DeploymentReady 判断 Deployment 副本是否全部就绪。
func DeploymentReady(d *appsv1.Deployment) bool {
	if d.Spec.Replicas == nil || *d.Spec.Replicas == 0 {
		return false
	}
	return d.Status.ReadyReplicas == *d.Spec.Replicas
}
