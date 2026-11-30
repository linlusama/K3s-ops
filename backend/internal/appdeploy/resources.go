package appdeploy

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

type ContainerResources struct {
	Container     string `json:"container"`
	CPURequest    string `json:"cpuRequest"`
	CPULimit      string `json:"cpuLimit"`
	MemoryRequest string `json:"memoryRequest"`
	MemoryLimit   string `json:"memoryLimit"`
}

func ReadContainerResources(c corev1.Container) ContainerResources {
	value := func(m corev1.ResourceList, k corev1.ResourceName) string {
		q, ok := m[k]
		if !ok {
			return ""
		}
		return q.String()
	}
	return ContainerResources{c.Name, value(c.Resources.Requests, corev1.ResourceCPU), value(c.Resources.Limits, corev1.ResourceCPU), value(c.Resources.Requests, corev1.ResourceMemory), value(c.Resources.Limits, corev1.ResourceMemory)}
}

// Edit only CPU/memory. Extended resources, ephemeral storage and claims survive.
func ApplyContainerResources(current corev1.ResourceRequirements, values ContainerResources) (corev1.ResourceRequirements, error) {
	out := *current.DeepCopy()
	if out.Requests == nil {
		out.Requests = corev1.ResourceList{}
	}
	if out.Limits == nil {
		out.Limits = corev1.ResourceList{}
	}
	for _, row := range []struct {
		name                corev1.ResourceName
		request, limit, max string
	}{{corev1.ResourceCPU, values.CPURequest, values.CPULimit, "32"}, {corev1.ResourceMemory, values.MemoryRequest, values.MemoryLimit, "64Gi"}} {
		for _, item := range []struct {
			raw    string
			target corev1.ResourceList
		}{{row.request, out.Requests}, {row.limit, out.Limits}} {
			if item.raw == "" {
				delete(item.target, row.name)
				continue
			}
			q, err := resource.ParseQuantity(item.raw)
			if err != nil || q.Sign() <= 0 || q.Cmp(resource.MustParse(row.max)) > 0 {
				return out, fmt.Errorf("CPU 须为不超过 32 核的正数，内存须为不超过 64Gi 的正数；留空表示不设置")
			}
			if row.name == corev1.ResourceCPU && q.Cmp(*resource.NewMilliQuantity(q.MilliValue(), resource.DecimalSI)) != 0 {
				return out, fmt.Errorf("CPU 最小精度为 1m")
			}
			if row.name == corev1.ResourceMemory && q.Cmp(*resource.NewQuantity(q.Value(), resource.BinarySI)) != 0 {
				return out, fmt.Errorf("内存不能包含不足一个字节的小数，请使用 Mi 或 Gi")
			}
			item.target[row.name] = q
		}
		request, rok := out.Requests[row.name]
		limit, lok := out.Limits[row.name]
		if rok && lok && request.Cmp(limit) > 0 {
			return out, fmt.Errorf("资源申请不能大于资源上限")
		}
	}
	return out, nil
}

// Preserve every unrelated pending setting; only the selected container's
// CPU/memory values become the defaults of future Jenkins deployments.
func UpdateManagedResources(raw []byte, spec Spec, values []ContainerResources) ([]byte, error) {
	_, pod, err := readRuntimeDoc(raw)
	if err != nil {
		return nil, err
	}
	settings, err := ReadRuntimeSettings(raw)
	if err != nil {
		return nil, err
	}
	for _, v := range values {
		if v.Container != pod.Containers[0].Name {
			return nil, fmt.Errorf("发布模板中不存在容器 %s", v.Container)
		}
		next, e := ApplyContainerResources(pod.Containers[0].Resources, v)
		if e != nil {
			return nil, e
		}
		container := pod.Containers[0]
		container.Resources = next
		effective := ReadContainerResources(container)
		settings.CPURequest = effective.CPURequest
		settings.CPULimit = effective.CPULimit
		settings.MemoryRequest = effective.MemoryRequest
		settings.MemoryLimit = effective.MemoryLimit
	}
	return UpdateRuntimeManifest(raw, spec, *settings)
}
