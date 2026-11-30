package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const schedulingJobType = "application-scheduling"

type workloadScheduling struct {
	Revision       string                     `json:"revision"`
	TargetNode     string                     `json:"targetNode"`
	Fallback       bool                       `json:"fallback"`
	FallbackReason string                     `json:"fallbackReason,omitempty"`
	Replicas       int32                      `json:"replicas"`
	Editable       bool                       `json:"editable"`
	Reason         string                     `json:"reason,omitempty"`
	AutoReason     string                     `json:"autoReason,omitempty"`
	Nodes          []schedulingNode           `json:"nodes"`
	Managed        bool                       `json:"managed"`
	Job            string                     `json:"job,omitempty"`
	ActiveChange   *environmentChangeProgress `json:"activeChange,omitempty"`
	state          workloadEnvironment
}

type schedulingInput struct {
	TargetNode  *string `json:"targetNode"` // Empty string explicitly chooses automatic.
	Fallback    bool    `json:"fallback"`   // Existing callers keep fixed-node behavior.
	Reason      string  `json:"reason"`
	Revision    string  `json:"revision"`
	RequestID   string  `json:"requestId"`
	Fingerprint string  `json:"fingerprint"`
}

func (s *Server) canChangeScheduling(user string, w *environmentWorkload, business string) bool {
	return s.auth.Can(user, "applications.configure") && s.auth.Can(user, "pods.restart") &&
		s.auth.ScopeForAccess(user, []string{"applications"}, "applications.configure", "pods.restart").
			AllowsApplication(w.Namespace, business, classifyApplication(&w.Template, w.Labels, s.cat.Lookup(w.Namespace, w.Kind, w.Name))) &&
		s.podDeletionNamespace(w.Namespace) && !s.reg.NamespaceFrozen(w.Namespace) && w.Mutable
}

func (s *Server) readWorkloadScheduling(ctx context.Context, user, ns, kind, name string) (workloadScheduling, int, error) {
	out := workloadScheduling{Nodes: []schedulingNode{}}
	w, err := s.environmentWorkload(ctx, ns, kind, name)
	if err != nil {
		return out, 404, fmt.Errorf("工作负载不存在或暂不可读取")
	}
	business := s.business(ns, kind, name)
	if !s.auth.ScopeForAccess(user, []string{"applications"}).AllowsApplication(ns, business, classifyApplication(&w.Template, w.Labels, s.cat.Lookup(ns, kind, name))) {
		return out, 403, fmt.Errorf("应用不在当前业务和命名空间授权范围内")
	}
	out.Replicas = w.Replicas
	out.TargetNode = w.Template.Spec.NodeSelector[corev1.LabelHostname]
	if out.TargetNode == "" {
		out.TargetNode = w.Template.Annotations[appdeploy.PreferredHostnameAnnotation]
		out.Fallback = out.TargetNode != ""
	}
	if w.Template.Spec.NodeName != "" {
		out.TargetNode = w.Template.Spec.NodeName
		out.Reason = "当前工作负载使用 nodeName 直接绑定，需要先调整原有绑定规则"
		return out, 200, nil
	}
	if s.jobs != nil {
		for _, task := range s.jobs.List(10000) {
			if task.Type == schedulingJobType && task.Namespace == ns && task.Target == kind+"/"+name && !task.State.Terminal() {
				out.ActiveChange = s.environmentProgress(user, task)
				break
			}
		}
	}
	if !s.canChangeScheduling(user, w, business) {
		out.Reason = "需要当前业务和命名空间的应用配置及 Pod 重启权限，且工作负载可滚动更新"
		return out, 200, nil
	}
	if _, err := s.environmentWriteClient(ns); err != nil {
		out.Reason = "此命名空间的写入身份未配置或暂不可用"
		return out, 200, nil
	}
	state := workloadEnvironment{
		Namespace: ns, Kind: kind, Name: name, UID: w.UID, Replicas: w.Replicas, Strategy: w.Strategy, Business: business, workload: w,
		Job: normalizeJobPath(s.cat.Lookup(ns, kind, name).JenkinsJob),
	}
	managed := w.Labels["app.kubernetes.io/managed-by"] == "k3s-ops" && w.Labels["k3s-ops.io/deployment-id"] != ""
	if state.Job != "" {
		if s.jenkins == nil {
			out.Reason = "暂时无法核对关联发布流水线"
			return out, 200, nil
		}
		raw, exists, err := s.jenkins.Config(state.Job)
		if err != nil || !exists {
			out.Reason = "暂时无法读取关联发布流水线，请稍后重试"
			return out, 200, nil
		}
		state.rawPipeline = raw
		state.manifest, _ = appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: business})
	}
	if managed && len(state.manifest) == 0 {
		out.Reason = "平台发布模板未关联或无法校验，暂不能保存调度"
		return out, 200, nil
	}
	state.Managed = len(state.manifest) > 0
	out.Job, out.Managed = state.Job, state.Managed
	out.state = state
	if err := s.populateSchedulingOptions(ctx, user, &out); err != nil {
		out.Reason = err.Error()
		return out, 200, nil
	}
	out.Editable = true
	out.Revision = appdeploy.Hash([]any{w.UID, w.Generation, w.Template, w.Replicas, w.Labels, w.Annotations, state.Job, state.rawPipeline})
	return out, 200, nil
}

func (s *Server) populateSchedulingOptions(ctx context.Context, user string, out *workloadScheduling) error {
	w := out.state.workload
	base := w.Template.DeepCopy()
	if err := appdeploy.ApplyWorkloadScheduling(base, "", nil, false); err != nil {
		return err
	}
	volumes, err := s.schedulingVolumes(ctx, w, &base.Spec)
	if err != nil {
		return err
	}
	var pipeline *corev1.PodSpec
	var pipelineVolumes []*corev1.PersistentVolume
	fallbackError := appdeploy.ValidateFallbackScheduling(w.Kind, &base.Spec)
	if out.Managed {
		var manifest struct {
			Spec struct {
				Template corev1.PodTemplateSpec `json:"template"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(out.state.manifest, &manifest); err != nil {
			return fmt.Errorf("关联流水线中的工作负载模板不可读取")
		}
		template := &manifest.Spec.Template
		if err := appdeploy.ApplyWorkloadScheduling(template, "", nil, false); err != nil {
			return err
		}
		pipeline = &template.Spec
		if fallbackError == nil {
			if err := appdeploy.ValidateFallbackScheduling(w.Kind, pipeline); err != nil {
				fallbackError = fmt.Errorf("发布模板：%w", err)
			}
		}
		pipelineVolumes, err = s.schedulingVolumes(ctx, w, pipeline)
		if err != nil {
			return fmt.Errorf("发布模板：%w", err)
		}
	}
	var fallbackLive, fallbackPipeline *corev1.PodTemplateSpec
	if fallbackError == nil {
		fallbackLive = base.DeepCopy()
		if err := appdeploy.ApplyWorkloadScheduling(fallbackLive, "", nil, true); err != nil {
			return err
		}
		if pipeline != nil {
			fallbackPipeline = &corev1.PodTemplateSpec{Spec: *pipeline.DeepCopy()}
			if err := appdeploy.ApplyWorkloadScheduling(fallbackPipeline, "", nil, true); err != nil {
				return err
			}
		}
	}
	nodes, err := s.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("暂时无法读取工作节点，请稍后重试")
	}
	hostnames := map[string]int{}
	for _, n := range nodes.Items {
		hostnames[n.Labels[corev1.LabelHostname]]++
	}
	allowStandby := s.auth.Can(user, "node.write")
	autoLive, autoPipeline := false, pipeline == nil
	fallbackAvailable := false
	configuredHostname := out.TargetNode
	for i := range nodes.Items {
		node := &nodes.Items[i]
		hostname := node.Labels[corev1.LabelHostname]
		if configuredHostname != "" && hostname == configuredHostname && hostnames[hostname] == 1 {
			out.TargetNode = node.Name
		}
		if schedulingNodeReason(node, false) == "" {
			_, blocked := schedulingConstraints(&base.Spec, node, false, volumes)
			autoLive = autoLive || blocked == ""
			if pipeline != nil {
				_, blocked := schedulingConstraints(pipeline, node, false, pipelineVolumes)
				autoPipeline = autoPipeline || blocked == ""
			}
		}
		if !schedulingWorker(node) {
			continue
		}
		choice := schedulingNode{Name: node.Name, hostname: hostname, uid: string(node.UID)}
		for _, taint := range node.Spec.Taints {
			choice.Standby = choice.Standby || taint.Key == appdeploy.WorkloadStandbyTaint
		}
		choice.Reason = schedulingNodeReason(node, true)
		if hostname == "" || hostnames[hostname] != 1 {
			choice.PreferenceReason = "节点主机名标签缺失或重复"
			if choice.Reason == "" {
				choice.Reason = choice.PreferenceReason
			}
		}
		if fallbackLive != nil && !choice.Standby && schedulingNodeReason(node, true) == "" {
			_, liveReason := schedulingConstraints(&fallbackLive.Spec, node, false, volumes)
			pipelineReason := ""
			if fallbackPipeline != nil {
				_, pipelineReason = schedulingConstraints(&fallbackPipeline.Spec, node, false, pipelineVolumes)
			}
			fallbackAvailable = fallbackAvailable || (liveReason == "" && pipelineReason == "")
		}
		if choice.Reason == "" {
			choice.effects, choice.Reason = schedulingConstraints(&base.Spec, node, allowStandby, volumes)
		}
		if choice.Reason == "" && pipeline != nil {
			choice.pipelineEffects, choice.Reason = schedulingConstraints(pipeline, node, allowStandby, pipelineVolumes)
			if choice.Reason != "" {
				choice.Reason = "发布模板：" + choice.Reason
			}
		}
		choice.NeedsAccess = len(choice.effects)+len(choice.pipelineEffects) > 0
		out.Nodes = append(out.Nodes, choice)
	}
	if !autoLive || !autoPipeline {
		out.AutoReason = "按原有规则自动调度时，当前没有符合条件的节点"
	}
	if fallbackError != nil {
		out.FallbackReason = fallbackError.Error()
	} else if !fallbackAvailable {
		out.FallbackReason = "按当前亲和性、资源和污点规则，没有符合条件的普通工作节点"
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].Name < out.Nodes[j].Name })
	return nil
}

func (state workloadScheduling) placement(node string, fallback bool) (schedulingNode, error) {
	if node == "" {
		if state.AutoReason != "" {
			return schedulingNode{}, fmt.Errorf("%s", state.AutoReason)
		}
		return schedulingNode{}, nil
	}
	for _, option := range state.Nodes {
		if option.Name == node {
			if fallback {
				if state.FallbackReason != "" {
					return option, fmt.Errorf("%s", state.FallbackReason)
				}
				if option.PreferenceReason != "" {
					return option, fmt.Errorf("%s：%s", node, option.PreferenceReason)
				}
				return schedulingNode{Name: node, hostname: option.hostname, uid: option.uid, fallback: true}, nil
			}
			if option.Reason != "" {
				return option, fmt.Errorf("%s：%s", node, option.Reason)
			}
			return option, nil
		}
	}
	return schedulingNode{}, fmt.Errorf("目标工作节点不存在或不在可选范围内")
}

func (s *Server) schedulingBusy(state workloadEnvironment, except string) error {
	if s.applicationMigrationActive(state.Namespace, state.Kind, state.Name) {
		return fmt.Errorf("此应用正在迁移资源，暂不能调整调度")
	}
	if s.jobs != nil {
		for _, task := range s.jobs.List(10000) {
			if task.ID != except && !task.State.Terminal() && task.Namespace == state.Namespace && task.Target == state.Kind+"/"+state.Name {
				return fmt.Errorf("此应用已有进行中的变更，请先查看任务结果")
			}
		}
	}
	if state.Job != "" && except == "" {
		return s.publishConfigurationIdle(state.Job)
	}
	return nil
}

func schedulingLabel(node string, fallback bool) string {
	if node == "" {
		return "自动调度"
	}
	if fallback {
		return "优先 " + node + "（可回退）"
	}
	return "固定 " + node
}

func (s *Server) planWorkloadScheduling(ctx context.Context, user, ns, kind, name string, req schedulingInput) (environmentPlan, int, error) {
	var plan environmentPlan
	current, code, err := s.readWorkloadScheduling(ctx, user, ns, kind, name)
	if err != nil {
		return plan, code, err
	}
	if !current.Editable {
		return plan, 403, fmt.Errorf("%s", current.Reason)
	}
	if req.Revision == "" || current.Revision != req.Revision {
		return plan, 409, fmt.Errorf("工作负载或流水线已变化，请重新读取调度配置")
	}
	if err := s.schedulingBusy(current.state, ""); err != nil {
		return plan, 409, err
	}
	currentNode := *req.TargetNode
	option, err := current.placement(currentNode, req.Fallback)
	if err != nil {
		return plan, 409, err
	}
	w := current.state.workload
	template := w.Template.DeepCopy()
	if err := appdeploy.ApplyWorkloadScheduling(template, option.hostname, option.effects, option.fallback); err != nil {
		return plan, 409, err
	}
	if reflect.DeepEqual(template, &w.Template) {
		return plan, 400, fmt.Errorf("应用的调度配置没有变化")
	}
	warnings := []string{}
	switch {
	case w.Replicas == 0:
		warnings = append(warnings, "应用已停止，恢复运行时将使用新规则。")
	case w.Replicas == 1 || w.Strategy == "Recreate" || kind == "statefulset":
		warnings = append(warnings, "更新期间可能短暂中断服务。")
	}
	if option.fallback {
		warnings = append(warnings, "首选节点不可用时，Kubernetes 会使用其他符合亲和性、资源和污点规则的工作节点。")
	} else if currentNode != "" && w.Replicas > 1 {
		warnings = append(warnings, "指定节点后，此应用在当前命名空间的所有副本都会集中到该节点。")
	}
	if option.NeedsAccess {
		warnings = append(warnings, "此应用将获得目标待机节点所需的专属容忍。")
	}
	if current.Managed {
		warnings = append(warnings, "同步更新关联 Jenkins 模板，后续发布沿用该调度设置。")
	} else if current.Job != "" {
		warnings = append(warnings, "手工流水线如果覆盖 Pod 模板，需要在 Jenkins 中保持相同调度配置。")
	}
	plan = environmentPlan{
		Action: "scheduling", Namespace: ns, Kind: kind, Name: name, Replicas: w.Replicas, Managed: current.Managed, Job: current.Job,
		Differences: []environmentDifference{{Name: "调度目标", Before: schedulingLabel(current.TargetNode, current.Fallback), After: schedulingLabel(currentNode, option.fallback)}},
		Warnings:    warnings, state: current.state, template: *template, placement: &option,
	}
	if plan.Managed {
		spec := appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: current.state.Business}
		manifest, err := appdeploy.UpdateManagedWorkloadScheduling(current.state.manifest, spec, option.hostname, option.pipelineEffects, option.fallback)
		if err != nil {
			return plan, 409, err
		}
		plan.next, err = appdeploy.ReplaceManagedManifest(current.state.rawPipeline, spec, manifest)
		if err != nil {
			return plan, 409, err
		}
	}
	if plan.template.Annotations == nil {
		plan.template.Annotations = map[string]string{}
	}
	plan.template.Annotations["k3s-ops.io/environment-change"] = req.RequestID
	planIdentity := []any{current.Revision, currentNode, option.uid, option.hostname, option.effects, option.pipelineEffects, req.Reason, req.RequestID}
	if option.fallback {
		planIdentity = append(planIdentity, option.fallback)
	}
	plan.Fingerprint = appdeploy.Hash(planIdentity)
	if err := s.patchEnvironment(ctx, w, plan.template, nil, true); err != nil {
		return plan, 409, fmt.Errorf("调度更新未通过 Kubernetes 预检，请重新读取配置或检查命名空间写入权限")
	}
	return plan, 200, nil
}

func (s *Server) handleWorkloadScheduling(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	out, code, err := s.readWorkloadScheduling(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"))
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, out)
}

func bindSchedulingInput(c *gin.Context) (schedulingInput, bool) {
	var input schedulingInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8*1024)
	if c.ShouldBindJSON(&input) != nil || input.TargetNode == nil || (input.Fallback && *input.TargetNode == "") ||
		(*input.TargetNode != "" && len(validation.IsDNS1123Subdomain(*input.TargetNode)) > 0) ||
		!requestIDRE.MatchString(input.RequestID) || len(strings.TrimSpace(input.Reason)) < 2 || len(input.Reason) > 1200 {
		Fail(c, 400, "调度目标、变更原因或请求编号无效")
		return input, false
	}
	return input, true
}

func (s *Server) handleWorkloadSchedulingPlan(c *gin.Context) {
	input, ok := bindSchedulingInput(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	plan, code, err := s.planWorkloadScheduling(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"), input)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, plan)
}

func (s *Server) handleWorkloadSchedulingSubmit(c *gin.Context) {
	input, ok := bindSchedulingInput(c)
	if !ok {
		return
	}
	if s.deployment == nil || s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	ns, kind, name, user := c.Param("ns"), c.Param("kind"), c.Param("name"), actor(c)
	requestIdentity := []any{ns, kind, name, *input.TargetNode, input.Revision, input.Reason}
	if input.Fallback {
		requestIdentity = append(requestIdentity, input.Fallback)
	}
	hash := appdeploy.Hash(requestIdentity)
	if task, exists := s.jobs.Get(input.RequestID); exists {
		if task.Type != schedulingJobType || task.Actor != user || task.Params["requestHash"] != hash {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		s.OK(c, gin.H{"jobId": task.ID})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	plan, code, err := s.planWorkloadScheduling(ctx, user, ns, kind, name, input)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if input.Fingerprint == "" || input.Fingerprint != plan.Fingerprint {
		Fail(c, 409, "调度条件已变化，请重新核对")
		return
	}
	task := &jobstore.Job{
		ID: input.RequestID, Type: schedulingJobType, Actor: user, ClusterID: s.cfg.ClusterID, Namespace: ns,
		Target: kind + "/" + name, Reason: input.Reason,
		Params: map[string]any{"requestHash": hash, "business": plan.state.Business, "jenkinsJob": plan.Job, "targetNode": *input.TargetNode, "fallback": input.Fallback},
		Stages: []jobstore.Stage{{Name: "检查当前配置"}, {Name: "保存发布配置"}, {Name: "更新并重启"}, {Name: "等待实例就绪"}},
	}
	if err := s.jobs.Create(task); err != nil {
		Fail(c, 500, "无法保存调度任务，尚未修改配置")
		return
	}
	s.deployment.running[task.ID] = true
	s.audit.Record(audit.Entry{Actor: user, Action: "application.scheduling", Namespace: ns, Target: task.Target, JobID: task.ID,
		Summary: "调度目标 " + schedulingLabel(*input.TargetNode, input.Fallback), Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go s.runWorkloadEnvironment(task, plan)
	s.OK(c, gin.H{"jobId": task.ID})
}

func (s *Server) schedulingProgressTarget(c *gin.Context) (*jobstore.Job, *environmentWorkload) {
	if s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return nil, nil
	}
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	task, exists := s.jobs.Get(c.Param("changeId"))
	if !exists || task.Type != schedulingJobType || task.Namespace != ns || task.Target != kind+"/"+name {
		Fail(c, 404, "此应用没有对应的调度任务")
		return nil, nil
	}
	w, err := s.environmentWorkload(c.Request.Context(), ns, kind, name)
	if err != nil {
		Fail(c, 404, "工作负载不存在或暂不可读取")
		return nil, nil
	}
	if !s.auth.ScopeForAccess(actor(c), []string{"applications"}).AllowsApplication(ns, s.business(ns, kind, name), classifyApplication(&w.Template, w.Labels, s.cat.Lookup(ns, kind, name))) {
		Fail(c, 403, "应用不在当前业务和命名空间授权范围内")
		return nil, nil
	}
	return task, w
}

func (s *Server) handleWorkloadSchedulingProgress(c *gin.Context) {
	if task, w := s.schedulingProgressTarget(c); task != nil {
		progress := s.environmentProgress(actor(c), task)
		progress.CanStopWaiting = progress.CanStopWaiting && s.canChangeScheduling(actor(c), w, s.business(w.Namespace, w.Kind, w.Name))
		s.OK(c, progress)
	}
}

func (s *Server) handleWorkloadSchedulingStopWaiting(c *gin.Context) {
	if s.deployment == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	task, w := s.schedulingProgressTarget(c)
	if task == nil {
		return
	}
	if !s.canChangeScheduling(actor(c), w, s.business(w.Namespace, w.Kind, w.Name)) {
		Fail(c, 403, "当前账号无权停止此任务的就绪等待")
		return
	}
	s.stopEnvironmentWaiting(c, task)
}
