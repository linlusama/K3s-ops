package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

const resumeReplicasAnnotation = "k3s-ops.io/resume-replicas"
const powerRequestAnnotation = "k3s-ops.io/power-request"

type workloadPowerInput struct {
	Action           string `json:"action"`
	WorkloadUID      string `json:"workloadUID"`
	ExpectedReplicas *int32 `json:"expectedReplicas"`
	RequestID        string `json:"requestId"`
	Reason           string `json:"reason"`
}
type workloadPowerResult struct {
	Action         string          `json:"action"`
	JobID          string          `json:"jobId"`
	Desired        int32           `json:"desired"`
	ResumeReplicas int32           `json:"resumeReplicas"`
	Message        string          `json:"message"`
	Runtime        *workloadDetail `json:"runtime,omitempty"`
	Warning        string          `json:"warning,omitempty"`
}

func savedResumeReplicas(annotations map[string]string) int32 {
	n, err := strconv.ParseInt(annotations[resumeReplicasAnnotation], 10, 32)
	if err != nil || n < 1 {
		return 1
	}
	return int32(n)
}

// Stopping is an explicit, reversible scale-to-zero operation. It never deletes
// the controller, access resources, pipeline, configuration or persistent data.
func (s *Server) handleWorkloadPower(c *gin.Context) {
	s = s.forRequest(c)
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	var req workloadPowerInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if c.ShouldBindJSON(&req) != nil || (req.Action != "stop" && req.Action != "resume") || req.ExpectedReplicas == nil || *req.ExpectedReplicas < 0 || req.WorkloadUID == "" || len(req.WorkloadUID) > 128 || !requestIDRE.MatchString(req.RequestID) || len(strings.TrimSpace(req.Reason)) < 2 || len(req.Reason) > 1200 || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || (kind != "deployment" && kind != "statefulset") {
		Fail(c, 400, "操作、工作负载标识、副本数或操作说明无效")
		return
	}
	if !s.podDeletionNamespace(ns) || s.reg.NamespaceFrozen(ns) {
		Fail(c, 403, "当前名称空间禁止停止或恢复，或环境已冻结")
		return
	}
	if s.deployment == nil || s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	w, err := s.environmentWorkload(ctx, ns, kind, name)
	if err != nil {
		Fail(c, 409, "无法读取当前工作负载，请刷新后重试")
		return
	}
	if !w.Mutable {
		Fail(c, 409, "工作负载正在删除、已暂停或处于受限维护策略，暂不能操作")
		return
	}
	if w.UID != req.WorkloadUID {
		Fail(c, 409, "工作负载已被替换，请刷新后重试")
		return
	}
	hash := appdeploy.Hash([]any{actor(c), ns, kind, name, req})
	target := int32(0)
	if req.Action == "resume" {
		target = savedResumeReplicas(w.Annotations)
	}
	if old, exists := s.jobs.Get(req.RequestID); exists {
		if old.Type != "workload-power" || old.Actor != actor(c) || old.Params["requestHash"] != hash {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		if w.Annotations[powerRequestAnnotation] == hash && w.Replicas == target {
			s.workloadPowerOK(c, req, w, target)
			return
		}
		Fail(c, 409, "此操作已处理，请刷新运行状态后再操作")
		return
	}
	if w.Replicas != *req.ExpectedReplicas || (req.Action == "stop" && w.Replicas == 0) || (req.Action == "resume" && w.Replicas != 0) {
		Fail(c, 409, "副本数已变化，请刷新运行状态后重试")
		return
	}
	if s.applicationMigrationActive(ns, kind, name) {
		Fail(c, 409, "应用正在迁移，暂不能停止或恢复")
		return
	}
	for _, j := range s.jobs.List(10000) {
		if !j.State.Terminal() && j.Namespace == ns && j.Target == kind+"/"+name {
			Fail(c, 409, "此应用已有进行中的变更，请先查看任务结果")
			return
		}
	}
	job := normalizeJobPath(s.cat.Lookup(ns, kind, name).JenkinsJob)
	if job != "" {
		if s.releases != nil {
			for _, r := range s.releases.List() {
				if normalizeJobPath(r.Job) == job && releases.Active(r) {
					Fail(c, 409, "此应用仍有发布或验证任务，请先查看发布结果")
					return
				}
			}
		}
		if s.jenkins == nil || s.jenkins.Idle(job) != nil {
			Fail(c, 409, "发布流水线正在运行、排队或暂不可核对，请稍后再操作")
			return
		}
	}
	hpas, err := s.clientset.AutoscalingV2().HorizontalPodAutoscalers(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		Fail(c, 503, "无法核对自动扩缩容，请稍后再试")
		return
	}
	for _, h := range hpas.Items {
		if strings.EqualFold(h.Spec.ScaleTargetRef.Kind, kind) && h.Spec.ScaleTargetRef.Name == name {
			Fail(c, 409, "此应用由 HPA 自动扩缩容管理，请先暂停自动扩缩容")
			return
		}
	}
	if w.Annotations["argocd.argoproj.io/tracking-id"] != "" || w.Labels["kustomize.toolkit.fluxcd.io/name"] != "" || w.Labels["helm.toolkit.fluxcd.io/name"] != "" {
		Fail(c, 409, "此应用由 GitOps 持续同步，请在对应管理源中停止或恢复")
		return
	}
	if kind == "statefulset" {
		sts, e := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil || sts.DeletionTimestamp != nil {
			Fail(c, 409, "工作负载已变化，请刷新后重试")
			return
		}
		if req.Action == "stop" && sts.Spec.PersistentVolumeClaimRetentionPolicy != nil && sts.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled == appsv1.DeletePersistentVolumeClaimRetentionPolicyType {
			Fail(c, 409, "此有状态应用缩容会删除数据卷，不能使用停止按钮")
			return
		}
	}
	writer, err := s.environmentWriteClient(ns)
	if err != nil {
		Fail(c, 403, "当前环境尚未接入停止 / 恢复的写入权限")
		return
	}
	annotations := map[string]string{}
	for k, v := range w.Annotations {
		annotations[k] = v
	}
	if req.Action == "stop" {
		annotations[resumeReplicasAnnotation] = strconv.Itoa(int(w.Replicas))
	}
	annotations[powerRequestAnnotation] = hash
	patch, _ := json.Marshal([]map[string]any{{"op": "test", "path": "/metadata/uid", "value": w.UID}, {"op": "test", "path": "/metadata/resourceVersion", "value": w.Version}, {"op": "add", "path": "/metadata/annotations", "value": annotations}, {"op": "add", "path": "/spec/replicas", "value": target}})
	apply := func(dry bool) error {
		opts := metav1.PatchOptions{}
		if dry {
			opts.DryRun = []string{metav1.DryRunAll}
		}
		if kind == "deployment" {
			_, e := writer.AppsV1().Deployments(ns).Patch(ctx, name, types.JSONPatchType, patch, opts)
			return e
		}
		_, e := writer.AppsV1().StatefulSets(ns).Patch(ctx, name, types.JSONPatchType, patch, opts)
		return e
	}
	if err = apply(true); err != nil {
		Fail(c, 409, "预检未通过，可能是写入权限不足或配置已变化，请刷新后重试")
		return
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "workload-power", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: ns, Target: kind + "/" + name, Reason: strings.TrimSpace(req.Reason), Params: map[string]any{"requestHash": hash, "action": req.Action, "previousReplicas": w.Replicas, "replicas": target, "business": s.business(ns, kind, name)}, Stages: []jobstore.Stage{{Name: "提交运行状态"}}}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "无法保存操作记录，尚未修改运行状态")
		return
	}
	s.jobs.StartStage(j.ID, "提交运行状态")
	err = apply(false)
	if err != nil {
		// A transport failure after the API committed must not invite a duplicate
		// operation. Read the durable marker before reporting a rejected request.
		fresh, e := s.environmentWorkload(ctx, ns, kind, name)
		if e != nil || fresh.UID != w.UID || fresh.Annotations[powerRequestAnnotation] != hash || fresh.Replicas != target {
			s.jobs.EndStage(j.ID, "提交运行状态", false, jobstore.StateFailedExecute, "写入未确认，请刷新运行状态")
			s.jobs.SetState(j.ID, jobstore.StateFailedExecute, "停止 / 恢复未确认，请刷新运行状态后检查")
			Fail(c, 409, "写入未确认，请刷新运行状态后检查，勿重复提交")
			return
		}
	}
	s.jobs.EndStage(j.ID, "提交运行状态", true, "", fmt.Sprintf("副本 %d → %d；等待控制器完成实例变更", w.Replicas, target))
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, "运行指令已提交；实例状态以运行状态页面为准")
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "workload." + req.Action, Namespace: ns, Target: j.Target, JobID: j.ID, Summary: fmt.Sprintf("副本 %d → %d；%s", w.Replicas, target, req.Reason), Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	w.Annotations = annotations
	s.workloadPowerOK(c, req, w, target)
}

func (s *Server) workloadPowerOK(c *gin.Context, req workloadPowerInput, w *environmentWorkload, target int32) {
	message := "停止已提交，正在下线当前环境的全部实例"
	if req.Action == "resume" {
		message = fmt.Sprintf("恢复已提交，正在启动 %d 个副本", target)
	}
	r := workloadPowerResult{Action: req.Action, JobID: req.RequestID, Desired: target, ResumeReplicas: savedResumeReplicas(w.Annotations), Message: message}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	r.Runtime, _ = s.freshWorkloadDetail(ctx, w.Namespace, w.Kind, w.Name)
	if r.Runtime == nil {
		r.Warning = "操作已提交，运行状态暂未同步，请稍后刷新"
	}
	s.OK(c, r)
}
