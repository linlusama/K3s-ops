package api

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

type workloadServiceOwnership struct {
	controllers      map[types.UID]bool
	foreignTemplates []map[string]string
	pods             []corev1.Pod
}

// Check both currently selected Pods and other controller templates, including
// workloads with zero replicas which could later acquire traffic.
func (o workloadServiceOwnership) shared(selector labels.Selector) bool {
	for _, template := range o.foreignTemplates {
		if selector.Matches(labels.Set(template)) {
			return true
		}
	}
	for i := range o.pods {
		pod := &o.pods[i]
		if !selector.Matches(labels.Set(pod.Labels)) {
			continue
		}
		owner := metav1.GetControllerOfNoCopy(pod)
		if owner == nil || !o.controllers[owner.UID] {
			return true
		}
	}
	return false
}

func (s *Server) readWorkloadServiceOwnership(ctx context.Context, ns string, uid types.UID) (workloadServiceOwnership, error) {
	ds, err := s.clientset.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对入口是否由其他应用共享")
	}
	ss, err := s.clientset.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对入口是否由其他应用共享")
	}
	da, err := s.clientset.AppsV1().DaemonSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对入口是否由其他应用共享")
	}
	rs, err := s.clientset.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对 Pod 归属")
	}
	pods, err := s.clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对 Pod 归属")
	}
	batchJobs, err := s.clientset.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对批处理任务的入口归属")
	}
	cronJobs, err := s.clientset.BatchV1().CronJobs(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return workloadServiceOwnership{}, gatewayErr(503, "无法核对定时任务的入口归属")
	}
	owners := map[types.UID]bool{uid: true}
	foreign := []map[string]string{}
	for _, r := range rs.Items {
		if controllerOwnedBy(&r, uid) {
			owners[r.UID] = true
		} else {
			foreign = append(foreign, r.Spec.Template.Labels)
		}
	}
	for _, d := range ds.Items {
		if d.UID != uid {
			foreign = append(foreign, d.Spec.Template.Labels)
		}
	}
	for _, d := range ss.Items {
		if d.UID != uid {
			foreign = append(foreign, d.Spec.Template.Labels)
		}
	}
	for _, d := range da.Items {
		if d.UID != uid {
			foreign = append(foreign, d.Spec.Template.Labels)
		}
	}
	for _, j := range batchJobs.Items {
		foreign = append(foreign, j.Spec.Template.Labels)
	}
	for _, j := range cronJobs.Items {
		foreign = append(foreign, j.Spec.JobTemplate.Spec.Template.Labels)
	}
	return workloadServiceOwnership{controllers: owners, foreignTemplates: foreign, pods: pods.Items}, nil
}
