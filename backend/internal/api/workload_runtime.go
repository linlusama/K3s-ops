package api

import (
	"context"
	"fmt"
	"sort"

	"k3s-ops/backend/internal/aggregate"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
)

func controlledBy(meta metav1.Object, kind string, uid types.UID) bool {
	for _, owner := range meta.GetOwnerReferences() {
		if owner.Kind == kind && owner.UID == uid && owner.Controller != nil && *owner.Controller {
			return true
		}
	}
	return false
}

// Read the controller and its exact owned instances directly after a mutation;
// informer delivery may lag behind a successful DELETE acknowledgement.
func (s *Server) freshWorkloadDetail(ctx context.Context, ns, kind, name string) (*workloadDetail, error) {
	detail := &workloadDetail{CanPower: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns), ResumeReplicas: 1, workloadRow: workloadRow{Kind: kind, Name: name, Namespace: ns}, Pods: []aggregate.PodSummary{}, Events: []aggregate.EventSummary{}, CanDeleteFailedPods: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns), CanRestartPods: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns)}
	var selector *metav1.LabelSelector
	if kind == "deployment" {
		d, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		detail.UID = string(d.UID)
		detail.ApplicationType = classifyApplication(&d.Spec.Template, d.Labels, s.cat.Lookup(ns, kind, name))
		detail.ResumeReplicas = savedResumeReplicas(d.Annotations)
		detail.Ready = d.Status.ReadyReplicas
		detail.Images = templateImages(&d.Spec.Template)
		detail.Labels = d.Spec.Template.Labels
		detail.CreatedAt = d.CreationTimestamp.UTC().Format(timeFormat)
		detail.Strategy = string(d.Spec.Strategy.Type)
		detail.deploymentRollout(d)
		if d.Spec.Replicas != nil {
			detail.Desired = *d.Spec.Replicas
		} else {
			detail.Desired = 1
		}
		selector = d.Spec.Selector
	} else if kind == "statefulset" {
		d, err := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		detail.UID = string(d.UID)
		detail.ApplicationType = classifyApplication(&d.Spec.Template, d.Labels, s.cat.Lookup(ns, kind, name))
		detail.ResumeReplicas = savedResumeReplicas(d.Annotations)
		detail.Ready = d.Status.ReadyReplicas
		detail.Images = templateImages(&d.Spec.Template)
		detail.Labels = d.Spec.Template.Labels
		detail.CreatedAt = d.CreationTimestamp.UTC().Format(timeFormat)
		detail.Strategy = "RollingUpdate(stateful)"
		if d.Spec.Replicas != nil {
			detail.Desired = *d.Spec.Replicas
		} else {
			detail.Desired = 1
		}
		selector = d.Spec.Selector
	} else {
		return nil, fmt.Errorf("工作负载类型无效")
	}
	if selector == nil || detail.UID == "" {
		return nil, fmt.Errorf("工作负载标识或 selector 不完整")
	}
	sel, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return nil, err
	}
	options := metav1.ListOptions{LabelSelector: sel.String()}
	ownedRS := map[types.UID]bool{}
	if kind == "deployment" {
		sets, err := s.clientset.AppsV1().ReplicaSets(ns).List(ctx, options)
		if err != nil {
			return nil, err
		}
		for _, rs := range sets.Items {
			if controlledBy(&rs, "Deployment", types.UID(detail.UID)) {
				ownedRS[rs.UID] = true
			}
		}
	}
	pods, err := s.clientset.CoreV1().Pods(ns).List(ctx, options)
	if err != nil {
		return nil, err
	}
	ready := int32(0)
	snapshot := s.metrics.Snapshot()
	for _, p := range pods.Items {
		ownerKind := "Deployment"
		if kind == "statefulset" {
			ownerKind = "StatefulSet"
		}
		owned := controlledBy(&p, ownerKind, types.UID(detail.UID))
		for _, ref := range p.OwnerReferences {
			if kind == "deployment" && ref.Kind == "ReplicaSet" && ref.Controller != nil && *ref.Controller && ownedRS[ref.UID] {
				owned = true
			}
		}
		if !owned {
			continue
		}
		detail.addPodStats(&p)
		cpu, mem, _ := snapshot.PodUsage(ns, p.Name)
		detail.Pods = append(detail.Pods, aggregate.SummarizePod(&p, cpu, mem))
		if p.DeletionTimestamp == nil {
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
					ready++
					break
				}
			}
		}
	}
	if detail.Ready > ready {
		detail.Ready = ready
	}
	sort.Slice(detail.Pods, func(i, j int) bool { return detail.Pods[i].Name < detail.Pods[j].Name })
	// Existing event data is read-only; a lagging event must never resurrect a Pod.
	if s.cache != nil {
		podNames := map[string]struct{}{}
		for _, p := range detail.Pods {
			podNames[p.Name] = struct{}{}
		}
		events, _ := s.cache.Events.List(labels.Everything())
		for _, e := range aggregate.EventsForTarget(events, ns, kind, name, podNames) {
			detail.Events = append(detail.Events, aggregate.SummarizeEvent(e))
		}
		aggregate.SortEventsByLastSeen(detail.Events)
		if len(detail.Events) > 100 {
			detail.Events = detail.Events[:100]
		}
	}
	return detail, nil
}
