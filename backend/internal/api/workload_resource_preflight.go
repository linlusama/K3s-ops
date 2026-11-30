package api

import (
	"context"
	"fmt"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func resourceDefaults(pod corev1.PodSpec, ranges []corev1.LimitRange) (corev1.PodSpec, error) {
	copy := *pod.DeepCopy()
	for _, list := range []*[]corev1.Container{&copy.Containers, &copy.InitContainers} {
		for i := range *list {
			c := &(*list)[i]
			if c.Resources.Requests == nil {
				c.Resources.Requests = corev1.ResourceList{}
			}
			if c.Resources.Limits == nil {
				c.Resources.Limits = corev1.ResourceList{}
			}
			for _, lr := range ranges {
				for _, rule := range lr.Spec.Limits {
					if rule.Type != corev1.LimitTypeContainer {
						continue
					}
					for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
						if _, ok := c.Resources.Limits[name]; !ok {
							if v, exists := rule.Default[name]; exists {
								c.Resources.Limits[name] = v
							}
						}
						if _, ok := c.Resources.Requests[name]; !ok {
							if v, exists := rule.DefaultRequest[name]; exists {
								c.Resources.Requests[name] = v
							}
						}
					}
				}
			}
			for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				if _, ok := c.Resources.Requests[name]; !ok {
					if limit, exists := c.Resources.Limits[name]; exists {
						c.Resources.Requests[name] = limit
					}
				}
			}
			for _, lr := range ranges {
				for _, rule := range lr.Spec.Limits {
					if rule.Type != corev1.LimitTypeContainer {
						continue
					}
					for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
						req, rok := c.Resources.Requests[name]
						limit, lok := c.Resources.Limits[name]
						if min, ok := rule.Min[name]; ok && (!rok || req.Cmp(min) < 0) {
							return copy, fmt.Errorf("容器 %s 的 %s 申请低于 LimitRange %s 最小值 %s", c.Name, name, lr.Name, min.String())
						}
						if max, ok := rule.Max[name]; ok && (!lok || limit.Cmp(max) > 0) {
							return copy, fmt.Errorf("容器 %s 的 %s 上限超过 LimitRange %s 最大值 %s", c.Name, name, lr.Name, max.String())
						}
						if ratio, ok := rule.MaxLimitRequestRatio[name]; ok && (!rok || !lok || req.Sign() == 0 || limit.AsApproximateFloat64()/req.AsApproximateFloat64() > ratio.AsApproximateFloat64()) {
							return copy, fmt.Errorf("容器 %s 的 %s 上限与申请比例不符合 LimitRange %s", c.Name, name, lr.Name)
						}
					}
				}
			}
		}
	}
	for _, lr := range ranges {
		for _, rule := range lr.Spec.Limits {
			if rule.Type != corev1.LimitTypePod {
				continue
			}
			for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				request, limit := podResourceAmount(copy, name, false), podResourceAmount(copy, name, true)
				if min, ok := rule.Min[name]; ok && request.Cmp(min) < 0 {
					return copy, fmt.Errorf("Pod 的 %s 申请低于 LimitRange %s 最小值 %s", name, lr.Name, min.String())
				}
				if max, ok := rule.Max[name]; ok && (request.Cmp(max) > 0 || limit.Cmp(max) > 0) {
					return copy, fmt.Errorf("Pod 的 %s 资源超过 LimitRange %s 最大值 %s", name, lr.Name, max.String())
				}
			}
		}
	}
	return copy, nil
}
func podResourceAmount(pod corev1.PodSpec, name corev1.ResourceName, limits bool) resource.Quantity {
	total := resource.Quantity{}
	read := func(c corev1.Container) resource.Quantity {
		if limits {
			return c.Resources.Limits[name]
		}
		return c.Resources.Requests[name]
	}
	for _, c := range pod.Containers {
		q := read(c)
		total.Add(q)
	}
	// Restartable init sidecars have a different overlap calculation. The API
	// marks that case below rather than presenting an incorrect quota estimate.
	for _, c := range pod.InitContainers {
		q := read(c)
		if q.Cmp(total) > 0 {
			total = q.DeepCopy()
		}
	}
	if q, ok := pod.Overhead[name]; ok {
		total.Add(q)
	}
	return total
}
func (s *Server) resourcePreflight(ctx context.Context, p environmentPlan) ([]string, error) {
	warnings := []string{"配额预检以当前上报用量计算；滚动更新时新旧 Pod 可能并存，仍需额外调度余量。"}
	ranges, err := s.clientset.CoreV1().LimitRanges(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("无法读取此名称空间的 LimitRange，请核对资源预检读取权限")
	}
	next, err := resourceDefaults(p.template.Spec, ranges.Items)
	if err != nil {
		return nil, err
	}
	before, err := resourceDefaults(p.state.workload.Template.Spec, ranges.Items)
	if err != nil {
		before = p.state.workload.Template.Spec
	}
	quotas, err := s.clientset.CoreV1().ResourceQuotas(p.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("无法读取此名称空间的资源配额，请核对资源预检读取权限")
	}
	for _, c := range next.InitContainers {
		if c.RestartPolicy != nil {
			warnings = append(warnings, "此应用含常驻初始化容器，完整资源计量以 Kubernetes 准入结果为准。")
			return warnings, nil
		}
	}
	for _, quota := range quotas.Items {
		if len(quota.Spec.Scopes) > 0 || quota.Spec.ScopeSelector != nil {
			warnings = append(warnings, "配额 "+quota.Name+" 含条件范围，最终用量将由 Kubernetes 在创建 Pod 时校验。")
			continue
		}
		for key, hard := range quota.Spec.Hard {
			name := corev1.ResourceCPU
			limits := false
			switch key {
			case "cpu", "requests.cpu":
			case "memory", "requests.memory":
				name = corev1.ResourceMemory
			case "limits.cpu":
				limits = true
			case "limits.memory":
				limits = true
				name = corev1.ResourceMemory
			default:
				continue
			}
			oldAmount, newAmount := podResourceAmount(before, name, limits), podResourceAmount(next, name, limits)
			if newAmount.Cmp(oldAmount) <= 0 {
				continue
			}
			delta := newAmount.DeepCopy()
			delta.Sub(oldAmount)
			projected := quota.Status.Used[key].DeepCopy()
			for i := int32(0); i < p.Replicas; i++ {
				projected.Add(delta)
			}
			if projected.Cmp(hard) > 0 {
				return warnings, fmt.Errorf("名称空间配额 %s 的 %s 不足：调整后预计 %s，上限 %s", quota.Name, key, projected.String(), hard.String())
			}
		}
	}
	return warnings, nil
}
