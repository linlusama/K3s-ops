// Package aggregate 首页与列表页的聚合规则：Pod 状态归一、资源水位、健康条、overview 编排。
package aggregate

import (
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Severity 异常等级：ok / warning / danger / unknown。
type Severity string

const (
	SevOK      Severity = "ok"
	SevWarning Severity = "warning"
	SevDanger  Severity = "danger"
	SevUnknown Severity = "unknown"
)

// ContainerStateSummary 容器状态摘要。
type ContainerStateSummary struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
	State    string `json:"state"`            // Waiting/Running/Terminated
	Reason   string `json:"reason,omitempty"` // CrashLoopBackOff 等
}

// PodSummary Pod 统一摘要（列表、详情、抽屉共用）。
type PodSummary struct {
	UID          string                  `json:"uid"`
	Deleting     bool                    `json:"deleting"`
	Deletable    bool                    `json:"deletable"`
	Restartable  bool                    `json:"restartable"`
	Name         string                  `json:"name"`
	Namespace    string                  `json:"namespace"`
	Node         string                  `json:"node,omitempty"`
	PodIP        string                  `json:"podIP,omitempty"`
	Phase        string                  `json:"phase"`
	StatusText   string                  `json:"statusText"` // Running / CrashLoopBackOff / Pending / Completed...
	Severity     Severity                `json:"severity"`
	Reason       string                  `json:"reason,omitempty"`
	Ready        string                  `json:"ready"` // "2/2"
	RestartCount int32                   `json:"restartCount"`
	CreatedAt    metav1.Time             `json:"createdAt"`
	StartedAt    *metav1.Time            `json:"startedAt,omitempty"`
	CPUMilli     int64                   `json:"cpuMilli,omitempty"` // 即时用量（缺 metrics 时为 0）
	MemBytes     int64                   `json:"memBytes,omitempty"`
	Containers   []ContainerStateSummary `json:"containers"`
}

// PodAttention 按设计文档规则判定异常 Pod。
//
//	danger：CrashLoopBackOff / ErrImagePull / ImagePullBackOff / Failed / Evicted / OOMKilled(重启过)
//	warning：Running 但 NotReady；Pending 超 5 分钟
func PodAttention(p *corev1.Pod) (Severity, string) {
	if p.DeletionTimestamp != nil {
		return SevWarning, "Terminating"
	}
	if p.Status.Phase == corev1.PodFailed {
		return SevDanger, firstNonEmpty(p.Status.Reason, "Failed")
	}
	if p.Status.Reason == "Evicted" {
		return SevDanger, "Evicted"
	}
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		if cs.State.Waiting != nil {
			switch cs.State.Waiting.Reason {
			case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "InvalidImageName":
				return SevDanger, cs.State.Waiting.Reason
			}
		}
		if cs.State.Terminated != nil && cs.State.Terminated.Reason == "OOMKilled" {
			return SevDanger, "OOMKilled"
		}
		if cs.State.Terminated != nil && cs.State.Terminated.ExitCode != 0 {
			return SevDanger, firstNonEmpty(cs.State.Terminated.Reason, "Error")
		}
		// 历史 OOM 但容器已恢复运行且就绪 → 不再持续报红（避免重启后永久告警）
		if cs.LastTerminationState.Terminated != nil &&
			cs.LastTerminationState.Terminated.Reason == "OOMKilled" && cs.RestartCount > 0 && !cs.Ready {
			return SevDanger, "OOMKilled(未就绪)"
		}
	}
	if p.Status.Phase == corev1.PodRunning {
		if !podReady(p) {
			return SevWarning, "Running/NotReady"
		}
		return SevOK, ""
	}
	if p.Status.Phase == corev1.PodPending {
		age := time.Since(p.CreationTimestamp.Time)
		// 镜像拉取等待中不算异常；Pending 超 5 分钟视为调度/依赖问题
		if age > 5*time.Minute {
			return SevWarning, "Pending>" + time.Since(p.CreationTimestamp.Time).Round(time.Minute).String()
		}
		return SevWarning, "Pending"
	}
	return SevOK, "" // Succeeded 等
}

func podReady(p *corev1.Pod) bool {
	for _, cond := range p.Status.Conditions {
		if cond.Type == corev1.PodReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

// SummarizePod 生成 Pod 摘要（含即时用量，metrics 缺失时为 0）。
func SummarizePod(p *corev1.Pod, cpuMilli, memBytes int64) PodSummary {
	sev, reason := PodAttention(p)
	total := len(p.Spec.Containers)
	ready := 0
	var restarts int32
	containers := make([]ContainerStateSummary, 0, total)
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Ready {
			ready++
		}
		restarts += cs.RestartCount
		c := ContainerStateSummary{Name: cs.Name, Image: cs.Image, Ready: cs.Ready, Restarts: cs.RestartCount}
		switch {
		case cs.State.Running != nil:
			c.State = "Running"
		case cs.State.Waiting != nil:
			c.State = "Waiting"
			c.Reason = cs.State.Waiting.Reason
		case cs.State.Terminated != nil:
			c.State = "Terminated"
			c.Reason = cs.State.Terminated.Reason
		}
		containers = append(containers, c)
	}

	s := PodSummary{
		UID: string(p.UID), Deleting: p.DeletionTimestamp != nil, Deletable: FailedPodDeletable(p), Restartable: PodRestartable(p),
		Name:         p.Name,
		Namespace:    p.Namespace,
		Node:         p.Spec.NodeName,
		PodIP:        p.Status.PodIP,
		Phase:        string(p.Status.Phase),
		Severity:     sev,
		Reason:       reason,
		Ready:        fmtReady(ready, total),
		RestartCount: restarts,
		CreatedAt:    p.CreationTimestamp,
		StartedAt:    startedAt(p),
		CPUMilli:     cpuMilli,
		MemBytes:     memBytes,
		Containers:   containers,
	}
	s.StatusText = podStatusText(p, reason)
	return s
}

// Failure cleanup is distinct from restarting an otherwise healthy instance.
func FailedPodDeletable(p *corev1.Pod) bool {
	if p.DeletionTimestamp != nil || p.Status.Phase == corev1.PodSucceeded || podReady(p) {
		return false
	}
	sev, _ := PodAttention(p)
	return sev == SevDanger
}

func PodRestartable(p *corev1.Pod) bool {
	return p.DeletionTimestamp == nil && p.Status.Phase != corev1.PodSucceeded && p.Annotations["kubernetes.io/config.mirror"] == ""
}

func podStatusText(p *corev1.Pod, attentionReason string) string {
	if attentionReason != "" && p.Status.Phase != corev1.PodRunning {
		return attentionReason
	}
	if p.Status.Phase == corev1.PodRunning && attentionReason != "" {
		// Running 但有告警原因（如 NotReady）
		return attentionReason
	}
	switch p.Status.Phase {
	case corev1.PodRunning:
		return "Running"
	case corev1.PodSucceeded:
		return "Completed"
	case corev1.PodFailed:
		return firstNonEmpty(p.Status.Reason, "Failed")
	case corev1.PodPending:
		return "Pending"
	}
	return string(p.Status.Phase)
}

func startedAt(p *corev1.Pod) *metav1.Time {
	if p.Status.StartTime != nil {
		return p.Status.StartTime
	}
	return nil
}

func fmtReady(ready, total int) string {
	return strconv.Itoa(ready) + "/" + strconv.Itoa(total)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
