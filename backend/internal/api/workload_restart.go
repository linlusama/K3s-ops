package api

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const restartIDAnnotation = "k3s-ops.io/restart-id"
const restartPodAnnotation = "k3s-ops.io/restart-source-pod"

func (r *workloadRow) deploymentRollout(d *appsv1.Deployment) {
	r.RolloutID = d.Spec.Template.Annotations[restartIDAnnotation]
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	r.RolloutComplete = d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas == desired && d.Status.Replicas == desired && d.Status.AvailableReplicas >= desired && (d.Status.TerminatingReplicas == nil || *d.Status.TerminatingReplicas == 0)
}

// Restart a Deployment through its controller. Never evict the last healthy
// instance to implement a rolling restart. A UID-bound source makes retries
// idempotent even while the old Pod is still serving.
func (s *Server) restartDeploymentRolling(c *gin.Context, ctx context.Context, ns, name string, p *corev1.Pod, req failedPodDeleteRequest) {
	if !aggregate.PodRestartable(p) || p.DeletionTimestamp != nil {
		Fail(c, 409, "实例正在退出或已结束，请刷新后重试")
		return
	}
	d, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil || string(d.UID) != req.WorkloadUID || d.DeletionTimestamp != nil {
		Fail(c, 409, "应用已变化，请刷新后重试")
		return
	}
	if d.Spec.Strategy.Type != "" && d.Spec.Strategy.Type != appsv1.RollingUpdateDeploymentStrategyType {
		Fail(c, 409, "该应用当前不支持滚动重启")
		return
	}
	id := d.Spec.Template.Annotations[restartIDAnnotation]
	duplicate := d.Spec.Template.Annotations[restartPodAnnotation] == req.PodUID && id != ""
	if !duplicate {
		current, e := s.freshWorkloadDetail(ctx, ns, "deployment", name)
		if e != nil {
			Fail(c, 502, "无法核对当前应用状态，尚未重启")
			return
		}
		if current.Desired < 1 || current.Ready < current.Desired || current.PodDeleting > 0 || current.PodPending > 0 || !current.RolloutComplete {
			Fail(c, 409, "当前副本尚未全部就绪或发布尚未完成；未就绪实例请使用“重建异常实例”，正常实例请等待应用恢复后再滚动重启")
			return
		}
		annotations := map[string]string{}
		for k, v := range d.Spec.Template.Annotations {
			annotations[k] = v
		}
		id = appdeploy.Hash([]string{string(d.UID), req.PodUID})[:24]
		annotations[restartIDAnnotation] = id
		annotations[restartPodAnnotation] = req.PodUID
		annotations["kubectl.kubernetes.io/restartedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
		stable := d.Spec.MinReadySeconds
		if stable < 30 {
			stable = 30
		}
		patch := []map[string]any{
			{"op": "test", "path": "/metadata/uid", "value": string(d.UID)},
			{"op": "test", "path": "/metadata/resourceVersion", "value": d.ResourceVersion},
			{"op": "test", "path": "/spec/template", "value": d.Spec.Template},
			{"op": "add", "path": "/spec/strategy", "value": map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxUnavailable": 0, "maxSurge": 1}}},
			{"op": "add", "path": "/spec/minReadySeconds", "value": stable},
			{"op": "add", "path": "/spec/template/metadata/annotations", "value": annotations},
		}
		body, _ := json.Marshal(patch)
		_, err = s.clientset.AppsV1().Deployments(ns).Patch(ctx, name, types.JSONPatchType, body, metav1.PatchOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				Fail(c, 403, "此命名空间尚未授予滚动重启权限，请联系管理员")
				return
			}
			if apierrors.IsConflict(err) || apierrors.IsInvalid(err) {
				Fail(c, 409, "应用配置刚发生变化，请刷新后重试")
				return
			}
			Fail(c, 502, "滚动重启结果待确认，请刷新状态，勿重复操作")
			return
		}
	}
	result := failedPodDeleteResult{Action: "restart", PodUID: req.PodUID, State: "rolling", RestartMode: "rolling", RestartID: id, Message: "滚动重启已提交：保留旧实例，等待新实例就绪并稳定后再逐步下线；正在跟踪本轮完成状态。"}
	result.Runtime, err = s.freshWorkloadDetail(ctx, ns, "deployment", name)
	if err != nil {
		result.Warning = "请求已受理，最新运行状态暂不可读，请刷新查看"
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "按当前镜像和配置滚动重启应用"
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "workload.restart-rolling", Namespace: ns, Target: "deployment/" + name, Summary: reason + "；来源Pod=" + p.Name + "；重启标识=" + id, Result: "accepted", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, result)
}
