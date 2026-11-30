package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	podresources "k8s.io/component-helpers/resource"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	"k8s.io/klog/v2"
)

type schedulingNode struct {
	Name             string `json:"name"`
	Reason           string `json:"reason,omitempty"`
	PreferenceReason string `json:"preferenceReason,omitempty"`
	Standby          bool   `json:"standby"`
	NeedsAccess      bool   `json:"needsAccess,omitempty"`
	hostname         string
	uid              string
	effects          []corev1.TaintEffect
	pipelineEffects  []corev1.TaintEffect
	fallback         bool
}

func schedulingWorker(node *corev1.Node) bool {
	for _, role := range []string{"control-plane", "master", "etcd"} {
		if _, exists := node.Labels["node-role.kubernetes.io/"+role]; exists {
			return false
		}
	}
	for _, taint := range node.Spec.Taints {
		if taint.Key == "node-role.kubernetes.io/control-plane" || taint.Key == "node-role.kubernetes.io/master" {
			return false
		}
	}
	return true
}

func toleratesPlacementTaint(pod *corev1.PodSpec, taint *corev1.Taint) bool {
	for _, toleration := range pod.Tolerations {
		if toleration.ToleratesTaint(klog.Background(), taint, false) {
			return taint.Effect != corev1.TaintEffectNoExecute || toleration.TolerationSeconds == nil
		}
	}
	return false
}

func schedulingNodeReason(node *corev1.Node, explicit bool) string {
	ready := false
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			ready = condition.Status == corev1.ConditionTrue
		}
		switch condition.Type {
		case corev1.NodeMemoryPressure, corev1.NodeDiskPressure, corev1.NodePIDPressure:
			if condition.Status == corev1.ConditionTrue {
				return "节点资源压力过高"
			}
		}
	}
	if node.DeletionTimestamp != nil || !ready {
		return "节点未就绪"
	}
	if explicit && node.Spec.Unschedulable {
		return "节点已封锁"
	}
	return ""
}

func schedulingConstraints(pod *corev1.PodSpec, node *corev1.Node, allowStandby bool, volumes []*corev1.PersistentVolume) ([]corev1.TaintEffect, string) {
	if pod.NodeName != "" {
		return nil, "模板使用 nodeName 直接绑定"
	}
	affinity := nodeaffinity.GetRequiredNodeAffinity(&corev1.Pod{Spec: *pod})
	if matches, err := affinity.Match(node); err != nil || !matches {
		return nil, "不符合应用现有的节点选择或必需亲和性规则"
	}
	for _, pv := range volumes {
		matcher := &corev1.Pod{}
		if pv.Spec.NodeAffinity != nil {
			matcher.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: pv.Spec.NodeAffinity.Required}}
		}
		if matches, err := nodeaffinity.GetRequiredNodeAffinity(matcher).Match(node); err != nil || !matches {
			return nil, "已绑定的数据卷无法挂载到此节点"
		}
	}
	for name, request := range podresources.PodRequests(&corev1.Pod{Spec: *pod}, podresources.PodResourcesOptions{}) {
		if allocatable, ok := node.Status.Allocatable[name]; request.Sign() > 0 && (!ok || allocatable.Cmp(request) < 0) {
			return nil, "节点可分配资源低于单个 Pod 的申请量"
		}
	}
	if node.Spec.Unschedulable && !toleratesPlacementTaint(pod, &corev1.Taint{Key: corev1.TaintNodeUnschedulable, Effect: corev1.TaintEffectNoSchedule}) {
		return nil, "节点已封锁"
	}
	var standby []corev1.TaintEffect
	for _, taint := range node.Spec.Taints {
		if taint.Effect != corev1.TaintEffectNoSchedule && taint.Effect != corev1.TaintEffectNoExecute || toleratesPlacementTaint(pod, &taint) {
			continue
		}
		if taint.Key != appdeploy.WorkloadStandbyTaint || taint.Value != "true" {
			return nil, "应用未容忍该节点的调度限制"
		}
		if !allowStandby {
			return nil, "待机节点需要应用已有容忍，或由集群管理员指定"
		}
		if taint.Effect == corev1.TaintEffectNoExecute {
			for _, tol := range pod.Tolerations {
				if tol.ToleratesTaint(klog.Background(), &taint, false) && tol.TolerationSeconds != nil {
					return nil, "应用在此节点的现有容忍有时限"
				}
			}
		}
		standby = append(standby, taint.Effect)
	}
	return standby, ""
}

func (s *Server) schedulingVolumes(ctx context.Context, w *environmentWorkload, pod *corev1.PodSpec) ([]*corev1.PersistentVolume, error) {
	claims := map[string]*corev1.PersistentVolumeClaim{}
	for _, mount := range pod.Volumes {
		if mount.HostPath != nil {
			return nil, fmt.Errorf("应用使用节点目录（hostPath），请先通过存储迁移处理")
		}
		if mount.PersistentVolumeClaim != nil {
			claims[mount.PersistentVolumeClaim.ClaimName] = nil
		}
	}
	if len(w.ClaimTemplates) > 0 {
		list, err := s.clientset.CoreV1().PersistentVolumeClaims(w.Namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("暂时无法核对有状态应用的数据卷")
		}
		for _, template := range w.ClaimTemplates {
			prefix := template + "-" + w.Name + "-"
			for i := range list.Items {
				claim := &list.Items[i]
				suffix, ok := strings.CutPrefix(claim.Name, prefix)
				if _, err := strconv.ParseUint(suffix, 10, 32); ok && err == nil {
					claims[claim.Name] = claim
				}
			}
		}
	}
	volumes := make([]*corev1.PersistentVolume, 0, len(claims))
	for name, claim := range claims {
		if claim == nil {
			var err error
			claim, err = s.clientset.CoreV1().PersistentVolumeClaims(w.Namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return nil, fmt.Errorf("无法读取数据卷声明 %s", name)
			}
		}
		if claim.Spec.VolumeName == "" || claim.Status.Phase != corev1.ClaimBound {
			return nil, fmt.Errorf("数据卷 %s 尚未绑定，请先检查存储", name)
		}
		pv, err := s.clientset.CoreV1().PersistentVolumes().Get(ctx, claim.Spec.VolumeName, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("暂时无法核对数据卷 %s 的节点绑定", name)
		}
		if pv.Spec.HostPath != nil && pv.Spec.NodeAffinity == nil {
			return nil, fmt.Errorf("数据卷 %s 使用节点目录且没有节点绑定记录", name)
		}
		volumes = append(volumes, pv)
	}
	return volumes, nil
}
