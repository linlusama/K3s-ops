package appdeploy

import (
	"encoding/json"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	WorkloadStandbyTaint            = "k3s-ops.io/standby"
	schedulingTolerationsAnnotation = "k3s-ops.io/scheduling-tolerations"
	PreferredHostnameAnnotation     = "k3s-ops.io/preferred-hostname"
)

func standbyToleration(effect corev1.TaintEffect) corev1.Toleration {
	return corev1.Toleration{Key: WorkloadStandbyTaint, Operator: corev1.TolerationOpEqual, Value: "true", Effect: effect}
}

func hostnamePreference(hostname string) corev1.PreferredSchedulingTerm {
	return corev1.PreferredSchedulingTerm{Weight: 100, Preference: corev1.NodeSelectorTerm{
		MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{hostname},
		}},
	}}
}

// Clear only the preference installed by this editor. Other affinity terms
// can encode application placement requirements.
func clearHostnamePreference(template *corev1.PodTemplateSpec) {
	hostname := template.Annotations[PreferredHostnameAnnotation]
	delete(template.Annotations, PreferredHostnameAnnotation)
	affinity := template.Spec.Affinity
	if hostname == "" || affinity == nil || affinity.NodeAffinity == nil {
		return
	}
	node := affinity.NodeAffinity
	terms := node.PreferredDuringSchedulingIgnoredDuringExecution
	for i := len(terms) - 1; i >= 0; i-- {
		if equality.Semantic.DeepEqual(terms[i], hostnamePreference(hostname)) {
			node.PreferredDuringSchedulingIgnoredDuringExecution = slices.Delete(terms, i, i+1)
			break
		}
	}
	if len(node.PreferredDuringSchedulingIgnoredDuringExecution) == 0 && node.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		affinity.NodeAffinity = nil
		if affinity.PodAffinity == nil && affinity.PodAntiAffinity == nil {
			template.Spec.Affinity = nil
		}
	}
}

// ValidateFallbackScheduling keeps placement changes away from stateful
// workloads, node-local mounts and blanket tolerations.
func ValidateFallbackScheduling(kind string, pod *corev1.PodSpec) error {
	if kind != "deployment" || pod.NodeName != "" || pod.HostNetwork || pod.HostPID || pod.HostIPC {
		return fmt.Errorf("节点回退仅适用于可跨节点运行的 Deployment")
	}
	for _, volume := range pod.Volumes {
		if volume.HostPath != nil || volume.PersistentVolumeClaim != nil || volume.Ephemeral != nil || volume.CSI != nil {
			return fmt.Errorf("应用挂载了数据卷或节点目录，需要保留存储调度规则")
		}
	}
	for _, toleration := range pod.Tolerations {
		if toleration.Key == "" && toleration.Operator == corev1.TolerationOpExists &&
			(toleration.Effect == "" || toleration.Effect == corev1.TaintEffectNoSchedule || toleration.Effect == corev1.TaintEffectNoExecute) {
			return fmt.Errorf("应用具有允许所有节点的通用容忍，需要先调整容忍范围")
		}
	}
	return nil
}

// ApplyWorkloadScheduling changes the dedicated hostname selection. A
// preference allows Kubernetes to use other nodes that satisfy hard rules.
func ApplyWorkloadScheduling(template *corev1.PodTemplateSpec, hostname string, standbyEffects []corev1.TaintEffect, fallback bool) error {
	var owned []corev1.TaintEffect
	if raw := template.Annotations[schedulingTolerationsAnnotation]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &owned); err != nil || len(owned) > 2 {
			return fmt.Errorf("应用的调度记录无效")
		}
	}
	pod := &template.Spec
	for _, effect := range owned {
		if effect != corev1.TaintEffectNoSchedule && effect != corev1.TaintEffectNoExecute {
			return fmt.Errorf("应用的待机容忍记录无效")
		}
		toleration := standbyToleration(effect)
		index := slices.Index(pod.Tolerations, toleration)
		if index >= 0 {
			pod.Tolerations = slices.Delete(pod.Tolerations, index, index+1)
		}
	}
	delete(template.Annotations, schedulingTolerationsAnnotation)
	clearHostnamePreference(template)
	if hostname == "" || fallback {
		delete(pod.NodeSelector, corev1.LabelHostname)
		if len(pod.NodeSelector) == 0 {
			pod.NodeSelector = nil
		}
	}
	if fallback {
		// Standby and cordon exceptions were granted for explicit placement.
		// A movable Pod must let the scheduler enforce those restrictions.
		pod.Tolerations = slices.DeleteFunc(pod.Tolerations, func(t corev1.Toleration) bool {
			return t.Key == WorkloadStandbyTaint || t.Key == corev1.TaintNodeUnschedulable
		})
		if len(pod.Tolerations) == 0 {
			pod.Tolerations = nil
		}
		if hostname != "" {
			if pod.Affinity == nil {
				pod.Affinity = &corev1.Affinity{}
			}
			if pod.Affinity.NodeAffinity == nil {
				pod.Affinity.NodeAffinity = &corev1.NodeAffinity{}
			}
			node := pod.Affinity.NodeAffinity
			node.PreferredDuringSchedulingIgnoredDuringExecution = append(node.PreferredDuringSchedulingIgnoredDuringExecution, hostnamePreference(hostname))
			if template.Annotations == nil {
				template.Annotations = map[string]string{}
			}
			template.Annotations[PreferredHostnameAnnotation] = hostname
		}
	}
	if hostname == "" || fallback {
		return nil
	}
	if pod.NodeSelector == nil {
		pod.NodeSelector = map[string]string{}
	}
	pod.NodeSelector[corev1.LabelHostname] = hostname
	owned = nil
	for _, effect := range standbyEffects {
		toleration := standbyToleration(effect)
		if !slices.Contains(pod.Tolerations, toleration) {
			pod.Tolerations = append(pod.Tolerations, toleration)
			owned = append(owned, effect)
		}
	}
	if len(owned) > 0 {
		if template.Annotations == nil {
			template.Annotations = map[string]string{}
		}
		raw, _ := json.Marshal(owned)
		template.Annotations[schedulingTolerationsAnnotation] = string(raw)
	}
	return nil
}

// Replace just the supported scheduling fields, retaining unknown fields,
// the network resources and all other Jenkins settings.
func UpdateManagedWorkloadScheduling(manifest []byte, spec Spec, hostname string, standbyEffects []corev1.TaintEffect, fallback bool) ([]byte, error) {
	if err := validateManagedManifest(manifest, spec); err != nil {
		return nil, err
	}
	var doc unstructured.Unstructured
	if err := doc.UnmarshalJSON(manifest); err != nil {
		return nil, fmt.Errorf("流水线的工作负载模板不可读取")
	}
	var typed struct {
		Spec struct {
			Template corev1.PodTemplateSpec `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(manifest, &typed); err != nil {
		return nil, fmt.Errorf("流水线的调度规则不可读取")
	}
	template := &typed.Spec.Template
	if fallback {
		if err := ValidateFallbackScheduling(spec.Kind, &template.Spec); err != nil {
			return nil, err
		}
	}
	if err := ApplyWorkloadScheduling(template, hostname, standbyEffects, fallback); err != nil {
		return nil, err
	}
	pod, ok, err := unstructured.NestedMap(doc.Object, "spec", "template", "spec")
	if err != nil || !ok {
		return nil, fmt.Errorf("流水线缺少 Pod 模板")
	}
	for key, value := range map[string]any{
		"nodeSelector": template.Spec.NodeSelector,
		"tolerations":  template.Spec.Tolerations,
	} {
		raw, _ := json.Marshal(value)
		var field any
		if err := json.Unmarshal(raw, &field); err != nil {
			return nil, err
		}
		if field == nil || key == "tolerations" && len(template.Spec.Tolerations) == 0 {
			delete(pod, key)
		} else {
			pod[key] = field
		}
	}
	var preferences []corev1.PreferredSchedulingTerm
	if affinity := template.Spec.Affinity; affinity != nil && affinity.NodeAffinity != nil {
		preferences = affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution
	}
	const preferenceField = "preferredDuringSchedulingIgnoredDuringExecution"
	if len(preferences) > 0 {
		raw, err := json.Marshal(preferences)
		if err != nil {
			return nil, err
		}
		var preferred []any
		if err := json.Unmarshal(raw, &preferred); err != nil {
			return nil, err
		}
		if err := unstructured.SetNestedSlice(pod, preferred, "affinity", "nodeAffinity", preferenceField); err != nil {
			return nil, err
		}
	} else {
		unstructured.RemoveNestedField(pod, "affinity", "nodeAffinity", preferenceField)
		if child, ok, _ := unstructured.NestedMap(pod, "affinity", "nodeAffinity"); ok && len(child) == 0 {
			unstructured.RemoveNestedField(pod, "affinity", "nodeAffinity")
		}
		if affinity, ok, _ := unstructured.NestedMap(pod, "affinity"); ok && len(affinity) == 0 {
			delete(pod, "affinity")
		}
	}
	if err := unstructured.SetNestedMap(doc.Object, pod, "spec", "template", "spec"); err != nil {
		return nil, err
	}
	if len(template.Annotations) == 0 {
		unstructured.RemoveNestedField(doc.Object, "spec", "template", "metadata", "annotations")
	} else if err := unstructured.SetNestedStringMap(doc.Object, template.Annotations, "spec", "template", "metadata", "annotations"); err != nil {
		return nil, err
	}
	return doc.MarshalJSON()
}
