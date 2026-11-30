package api

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Report confirmed image errors without copying registry URLs or credentials
// from kubelet error messages into the operation history.
func podImagePullFailure(pod *corev1.Pod) error {
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, container := range statuses {
			waiting := container.State.Waiting
			if waiting == nil {
				continue
			}
			var detail string
			switch waiting.Reason {
			case "InvalidImageName":
				detail = "镜像引用格式无效，请核对当前镜像"
			case "ErrImageNeverPull":
				detail = "节点没有缓存该镜像，当前拉取策略禁止下载"
			case "ErrImagePull", "ImagePullBackOff":
				message := strings.ToLower(waiting.Message)
				switch {
				case strings.Contains(message, "no basic auth credentials"), strings.Contains(message, "authorization failed"), strings.Contains(message, "401 unauthorized"), strings.Contains(message, "403 forbidden"), strings.Contains(message, "insufficient_scope"):
					detail = "镜像仓库鉴权失败，请核对镜像拉取凭据（imagePullSecrets）"
				case strings.Contains(message, "manifest unknown"), strings.Contains(message, "failed to resolve reference") && strings.HasSuffix(strings.TrimSpace(message), "not found"):
					detail = "镜像标签或摘要在仓库中不存在，请核对当前镜像"
				case strings.Contains(message, "pull access denied"):
					detail = "镜像仓库拒绝拉取，请检查镜像引用和仓库权限"
				}
			}
			if detail != "" {
				return fmt.Errorf("Pod %s 容器 %s %s", pod.Name, container.Name, detail)
			}
		}
	}
	return nil
}

func (s *Server) environmentImagePullFailure(ctx context.Context, namespace string, selector *metav1.LabelSelector, changeID string) error {
	if selector == nil || changeID == "" {
		return nil
	}
	selection, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil || selection.Empty() {
		return nil
	}
	pods, err := s.clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selection.String()})
	if err != nil {
		return nil
	}
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp == nil && pod.Annotations["k3s-ops.io/environment-change"] == changeID {
			if err := podImagePullFailure(&pod); err != nil {
				return err
			}
		}
	}
	return nil
}
