package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/audit"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type failedPodDeleteRequest struct {
	PodUID      string `json:"podUID"`
	WorkloadUID string `json:"workloadUID"`
	Reason      string `json:"reason"`
	Mode        string `json:"mode,omitempty"`
}
type failedPodDeleteResult struct {
	Action      string          `json:"action"`
	PodUID      string          `json:"podUID"`
	State       string          `json:"state"`
	Message     string          `json:"message"`
	Runtime     *workloadDetail `json:"runtime,omitempty"`
	Warning     string          `json:"warning,omitempty"`
	RestartMode string          `json:"restartMode,omitempty"`
	RestartID   string          `json:"restartID,omitempty"`
}

func (s *Server) podDeletionNamespace(ns string) bool {
	switch ns {
	case "kube-system", "kube-public", "kube-node-lease", "k3s-ops":
		return false
	}
	if ns == "default" {
		return true
	}
	if s.reg == nil {
		return false
	}
	env, ok := s.reg.EnvironmentByID(s.reg.ResolveNamespace(ns))
	return ok && string(env.Kind) == "business"
}

func (s *Server) ownedPod(ctx context.Context, p *corev1.Pod, kind string, uid types.UID) bool {
	if p.Annotations["kubernetes.io/config.mirror"] != "" {
		return false
	}
	if kind == "statefulset" {
		return controlledBy(p, "StatefulSet", uid)
	}
	if controlledBy(p, "Deployment", uid) {
		return true
	}
	for _, ref := range p.OwnerReferences {
		if ref.Kind != "ReplicaSet" || ref.Controller == nil || !*ref.Controller {
			continue
		}
		rs, err := s.clientset.AppsV1().ReplicaSets(p.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err == nil && rs.UID == ref.UID && controlledBy(rs, "Deployment", uid) {
			return true
		}
	}
	return false
}

func (s *Server) handleFailedPodDelete(c *gin.Context) { s.handlePodMutation(c, "delete") }
func (s *Server) handlePodRestart(c *gin.Context)      { s.handlePodMutation(c, "restart") }

func (s *Server) handlePodMutation(c *gin.Context, action string) {
	s = s.forRequest(c)
	if action == "restart" && s.deployment != nil {
		s.deployment.mu.Lock()
		defer s.deployment.mu.Unlock()
	}
	ns, kind, name, podName := c.Param("ns"), c.Param("kind"), c.Param("name"), c.Param("pod")
	if !s.podDeletionNamespace(ns) || s.reg.NamespaceFrozen(ns) {
		Fail(c, 403, "该命名空间不支持操作 Pod，或所属环境已冻结")
		return
	}
	if (kind != "deployment" && kind != "statefulset") || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(podName)) > 0 {
		Fail(c, 400, "工作负载或 Pod 标识无效")
		return
	}
	var req failedPodDeleteRequest
	if c.ShouldBindJSON(&req) != nil || req.PodUID == "" || req.WorkloadUID == "" || len(req.PodUID) > 128 || len(req.WorkloadUID) > 128 || len(req.Reason) > 1200 {
		Fail(c, 400, "需要当前 Pod 与工作负载的唯一标识，请刷新运行状态后重试")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	var uid types.UID
	var desired int32 = 1
	var terminating bool
	var rolling bool
	if kind == "deployment" {
		d, e := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			Fail(c, 409, "工作负载已变化或不可读取，请刷新运行状态")
			return
		}
		uid = d.UID
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		terminating = d.DeletionTimestamp != nil
		rolling = d.Spec.Strategy.Type == "RollingUpdate" || d.Spec.Strategy.Type == ""
	} else {
		d, e := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			Fail(c, 409, "工作负载已变化或不可读取，请刷新运行状态")
			return
		}
		uid = d.UID
		if d.Spec.Replicas != nil {
			desired = *d.Spec.Replicas
		}
		terminating = d.DeletionTimestamp != nil
	}
	if action == "restart" && (desired == 0 || terminating) {
		Fail(c, 409, "工作负载已缩容至 0 或正在删除，无法重启实例")
		return
	}
	if uid != types.UID(req.WorkloadUID) {
		Fail(c, 409, "工作负载已被替换，请刷新后重新选择 Pod")
		return
	}
	if req.Mode != "" && req.Mode != "rolling" && req.Mode != "instance" && req.Mode != "recover" {
		Fail(c, 400, "重启方式无效")
		return
	}
	if action == "restart" && req.Mode == "rolling" && (kind != "deployment" || !rolling) {
		Fail(c, 409, "该应用当前要求按单实例重建，不支持新旧实例并行；请保留实例重启方式")
		return
	}
	p, err := s.clientset.CoreV1().Pods(ns).Get(ctx, podName, metav1.GetOptions{})
	state := "deleted"
	if err != nil && !apierrors.IsNotFound(err) {
		Fail(c, 502, "读取 Pod 最新状态失败，请稍后重试")
		return
	}
	if err == nil {
		if p.UID != types.UID(req.PodUID) {
			Fail(c, 409, "同名 Pod 已重建，本次不会操作新的实例，请刷新查看")
			return
		}
		if !s.ownedPod(ctx, p, kind, uid) {
			Fail(c, 409, "此 Pod 不属于当前工作负载，未执行操作")
			return
		}
		if action == "restart" && req.Mode == "recover" {
			// The UID and eviction resourceVersion guards also protect a Pod
			// that recovers after the operator opens the recovery dialog.
			for _, condition := range p.Status.Conditions {
				if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
					Fail(c, 409, "此实例已经恢复就绪，未执行重建；请刷新运行状态")
					return
				}
			}
			if s.jobs != nil {
				for _, job := range s.jobs.List(10000) {
					if !job.State.Terminal() && job.Namespace == ns && job.Target == kind+"/"+name {
						Fail(c, 409, "此服务确有平台变更任务正在执行（%s），请先查看任务结果", job.ID)
						return
					}
				}
			}
		}
		if action == "restart" && kind == "deployment" && rolling && req.Mode != "instance" && req.Mode != "recover" {
			s.restartDeploymentRolling(c, ctx, ns, name, p, req)
			return
		}
		state = "deleting"
		if p.DeletionTimestamp == nil {
			if action == "restart" {
				if !aggregate.PodRestartable(p) {
					Fail(c, 409, "此实例已结束或正在终止，请刷新查看")
					return
				}
				current, e := s.freshWorkloadDetail(ctx, ns, kind, name)
				if e != nil {
					Fail(c, 502, "无法核对其他副本的状态，尚未重启")
					return
				}
				healthy := int32(0)
				targetReady := false
				for _, v := range current.Pods {
					if v.UID != string(p.UID) && v.Deleting {
						Fail(c, 409, "此应用已有实例正在终止，请等待恢复后再重启其他 Pod")
						return
					}
					if v.Phase == "Running" && v.Severity == aggregate.SevOK && !v.Deleting {
						healthy++
						if v.UID == string(p.UID) {
							targetReady = true
						}
					}
				}
				if targetReady && healthy < desired {
					Fail(c, 409, "其他副本尚未就绪，请先恢复异常实例，再重启正常 Pod")
					return
				}
			} else if !aggregate.FailedPodDeletable(p) {
				Fail(c, 409, "Pod 已恢复或仍在正常启动，仅支持清理失败的实例，请刷新查看")
				return
			}
			// Recheck the exact UID and resource version at the API server, so a
			// recovered or replaced instance cannot be removed by a stale click.
			podUID, version := p.UID, p.ResourceVersion
			options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &podUID, ResourceVersion: &version}}
			if action == "restart" {
				err = s.clientset.PolicyV1().Evictions(ns).Evict(ctx, &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: ns}, DeleteOptions: &options})
			} else {
				err = s.clientset.CoreV1().Pods(ns).Delete(ctx, podName, options)
			}
			if err != nil && !apierrors.IsNotFound(err) {
				if action == "restart" && apierrors.IsTooManyRequests(err) {
					s.audit.Record(audit.Entry{Actor: actor(c), Action: "pod.restart", Namespace: ns, Target: kind + "/" + name, Summary: "Pod=" + podName + "；受到可用性策略保护", Result: "blocked", SourceIP: audit.ClientIP(c.Request)})
					Fail(c, 429, "集群可用性策略暂不允许重启此 Pod，实例保持运行；请等待其他副本就绪后重试")
					return
				}
				if apierrors.IsConflict(err) {
					Fail(c, 409, "Pod 状态刚发生变化，请刷新后重试")
					return
				}
				if apierrors.IsForbidden(err) {
					if action == "restart" {
						Fail(c, 403, "集群尚未授予此命名空间的 Pod 重启权限，请联系管理员")
					} else {
						Fail(c, 403, "集群尚未授予此命名空间的 Pod 删除权限，请联系管理员")
					}
					return
				}
				Fail(c, 502, "请求结果尚未确认，请刷新运行状态后核对，勿重复操作")
				return
			}
		}
		current, e := s.clientset.CoreV1().Pods(ns).Get(ctx, podName, metav1.GetOptions{})
		if apierrors.IsNotFound(e) || e == nil && current.UID != p.UID {
			state = "deleted"
		}
	}
	result := failedPodDeleteResult{Action: action, PodUID: req.PodUID, State: state, Message: "失败 Pod 的删除请求已受理；控制器会按副本配置自动补建，运行状态按实际就绪情况更新。"}
	if state == "deleted" {
		result.Message = "失败 Pod 已删除；正在同步工作负载与新实例的运行状态。"
	}
	if action == "restart" {
		result.Message = "Pod 重启请求已受理，正在等待控制器补建新实例并确认就绪；镜像、配置与副本数保持不变。"
		if req.Mode == "recover" {
			result.RestartMode = "recover"
			result.Message = "异常实例重建已受理，正在等待控制器按原镜像和配置补建；其他副本与持久化数据保持不变。"
		}
	}
	result.Runtime, err = s.freshWorkloadDetail(ctx, ns, kind, name)
	if err != nil {
		result.Warning = "请求已受理，最新运行状态暂时无法读取，请点击刷新运行状态。"
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		if action == "restart" {
			reason = "按当前镜像与配置重启 Pod"
		} else {
			reason = "清理发布失败的 Pod"
		}
	}
	auditAction := "pod.delete-failed"
	if action == "restart" {
		auditAction = "pod.restart"
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: auditAction, Namespace: ns, Target: kind + "/" + name, Summary: fmt.Sprintf("%s；Pod=%s；UID=%s", reason, podName, req.PodUID), Result: state, SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, result)
}
