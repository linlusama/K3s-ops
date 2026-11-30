package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/pipelinelayout"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation"
)

type applicationConfiguration struct {
	Namespace           string               `json:"namespace"`
	Kind                string               `json:"kind"`
	Name                string               `json:"name"`
	Business            string               `json:"business"`
	Job                 string               `json:"job,omitempty"`
	Editable            bool                 `json:"editable"`
	Reason              string               `json:"reason,omitempty"`
	RuntimeExists       bool                 `json:"runtimeExists"`
	RuntimeReady        bool                 `json:"runtimeReady"`
	Pending             bool                 `json:"pending"`
	Desired             *appdeploy.NacosPlan `json:"desired,omitempty"`
	Runtime             *appdeploy.NacosPlan `json:"runtime,omitempty"`
	Profiles            []map[string]any     `json:"profiles"`
	Port                int32                `json:"port"`
	Replicas            int32                `json:"replicas"`
	Image               string               `json:"image,omitempty"`
	rawConfig           string
	manifest            []byte
	runtimeHash         string
	runtimeSettingsHash string
	runtimeAppliedHash  string
}

func configurationBindingMatches(j *jobstore.Job, raw string) bool {
	expected, exists := j.Params["nacos"]
	if !exists {
		return raw == ""
	}
	if raw == "" {
		return false
	}
	var actual, planned appdeploy.NacosPlan
	b, err := json.Marshal(expected)
	if err != nil || json.Unmarshal(b, &planned) != nil || json.Unmarshal([]byte(raw), &actual) != nil {
		return false
	}
	return appdeploy.Hash(planned) == appdeploy.Hash(actual)
}

type applicationConfigurationInput struct {
	Binding     *appdeploy.NacosBinding `json:"binding"`
	Reason      string                  `json:"reason"`
	Fingerprint string                  `json:"fingerprint"`
	RequestID   string                  `json:"requestId"`
}

type applicationConfigurationPlan struct {
	Fingerprint string               `json:"fingerprint"`
	Before      *appdeploy.NacosPlan `json:"before,omitempty"`
	After       *appdeploy.NacosPlan `json:"after,omitempty"`
	Job         string               `json:"job"`
	Publish     bool                 `json:"publish"`
	Image       string               `json:"image"`
	Replicas    int32                `json:"replicas"`
	Port        int32                `json:"port"`
	Warnings    []string             `json:"warnings"`
	state       applicationConfiguration
	nextConfig  string
}

func (s *Server) readApplicationConfiguration(c *gin.Context) (applicationConfiguration, int, error) {
	out := applicationConfiguration{Namespace: c.Param("ns"), Kind: c.Param("kind"), Name: c.Param("name"), Profiles: []map[string]any{}}
	if (out.Kind != "deployment" && out.Kind != "statefulset") || len(validation.IsDNS1123Label(out.Namespace)) > 0 || len(validation.IsDNS1123Label(out.Name)) > 0 {
		return out, 400, fmt.Errorf("应用目标无效")
	}
	entry := s.cat.Lookup(out.Namespace, out.Kind, out.Name)
	out.Business = entry.BusinessGroup
	if out.Business == "" {
		return out, 404, fmt.Errorf("应用尚未登记业务关联")
	}
	spec := appdeploy.Spec{Namespace: out.Namespace, Kind: out.Kind, Name: out.Name, Business: out.Business}
	if !s.deploymentScopeForRequest(c, spec) {
		return out, 403, fmt.Errorf("该应用不在业务与命名空间授权范围内")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	var runtime []byte
	var err error
	if out.Kind == "deployment" {
		d, e := s.clientset.AppsV1().Deployments(out.Namespace).Get(ctx, out.Name, metav1.GetOptions{})
		err = e
		if e == nil {
			runtime, _ = json.Marshal(d)
			out.RuntimeReady = d.Spec.Replicas != nil && *d.Spec.Replicas > 0 && d.Status.ObservedGeneration >= d.Generation && d.Status.ReadyReplicas == *d.Spec.Replicas && d.Status.UpdatedReplicas == *d.Spec.Replicas && d.Status.AvailableReplicas == *d.Spec.Replicas
		}
	} else {
		d, e := s.clientset.AppsV1().StatefulSets(out.Namespace).Get(ctx, out.Name, metav1.GetOptions{})
		err = e
		if e == nil {
			runtime, _ = json.Marshal(d)
			out.RuntimeReady = d.Spec.Replicas != nil && *d.Spec.Replicas > 0 && d.Status.ObservedGeneration >= d.Generation && d.Status.ReadyReplicas == *d.Spec.Replicas && d.Status.UpdatedReplicas == *d.Spec.Replicas && d.Status.CurrentRevision == d.Status.UpdateRevision
		}
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return out, 503, fmt.Errorf("无法读取应用当前配置")
	}
	out.RuntimeExists = len(runtime) > 0
	if out.RuntimeExists {
		var current unstructured.Unstructured
		if json.Unmarshal(runtime, &current.Object) == nil {
			out.runtimeAppliedHash = current.GetAnnotations()[appdeploy.RuntimeSettingsAnnotation]
		}
		if saved, e := appdeploy.ReadRuntimeSettings(runtime); e == nil {
			out.runtimeSettingsHash = appdeploy.Hash(saved)
		}
		settings, e := appdeploy.ManifestSettings(runtime)
		if e != nil {
			out.Reason = e.Error()
		} else {
			out.Runtime = settings.Nacos
			out.Port = settings.Port
			out.Replicas = settings.Replicas
			out.Image = settings.Image
		}
	}
	for _, p := range s.forRequest(c).publicNacosProfiles(actor(c)) {
		if p["business"] == out.Business && p["namespace"] == out.Namespace {
			out.Profiles = append(out.Profiles, p)
		}
	}
	out.Job = normalizeJobPath(entry.JenkinsJob)
	if !s.auth.Can(actor(c), "jenkins.read") {
		out.Reason = "当前账号只能查看集群中已应用的关联"
		return out, 200, nil
	}
	if !pipelinelayout.Allowed(out.Business, out.Namespace, out.Job) {
		out.Reason = "尚未关联当前业务目录中的 Jenkins 流水线"
		return out, 200, nil
	}
	raw, exists, e := s.jenkins.Config(out.Job)
	if e != nil || !exists {
		return out, 503, fmt.Errorf("无法读取关联的 Jenkins 流水线")
	}
	manifest, e := appdeploy.ReadManagedManifest(raw, spec)
	if e != nil {
		out.Reason = "此应用使用手工流水线，暂不支持自动修改 Nacos 关联"
		return out, 200, nil
	}
	settings, e := appdeploy.ManifestSettings(manifest)
	if e != nil {
		out.Reason = e.Error()
		return out, 200, nil
	}
	out.Desired = settings.Nacos
	out.Pending = appdeploy.Hash(out.Desired) != appdeploy.Hash(out.Runtime)
	if !out.RuntimeExists {
		out.Port = settings.Port
		out.Replicas = settings.Replicas
		out.Image = settings.Image
	}
	if out.RuntimeExists {
		// Keep current runtime settings when editing a connection. Do not revert
		// an unrelated resource, environment or volume change to creation defaults.
		desiredManifest := append([]byte{}, manifest...)
		var live, base unstructured.Unstructured
		_ = kubejson.Unmarshal(runtime, &live.Object)
		_ = kubejson.Unmarshal(manifest, &base.Object)
		if live.GetLabels()["k3s-ops.io/deployment-id"] != base.GetLabels()["k3s-ops.io/deployment-id"] || live.GetLabels()["k3s-ops.io/business"] != out.Business || live.GetLabels()["app.kubernetes.io/managed-by"] != "k3s-ops" {
			out.Reason = "运行资源的托管归属已变化，请先核对"
			return out, 200, nil
		}
		out.runtimeHash = appdeploy.Hash([]any{live.GetUID(), live.Object["spec"], live.GetLabels(), live.GetAnnotations()})
		base.Object["spec"] = live.Object["spec"]
		base.SetLabels(live.GetLabels())
		annotations := live.GetAnnotations()
		delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
		base.SetAnnotations(annotations)
		manifest, _ = json.Marshal(base.Object)
		manifest, e = appdeploy.PreservePendingRuntime(desiredManifest, manifest, spec)
		if e != nil {
			return out, 409, e
		}
		if updated, e := appdeploy.ManifestSettings(manifest); e == nil {
			out.Port = updated.Port
			out.Replicas = updated.Replicas
		}
	}
	out.rawConfig = raw
	out.manifest = manifest
	out.Editable = s.auth.Can(actor(c), "applications.configure") && !s.reg.NamespaceFrozen(out.Namespace) && deploymentKubeconfig(out.Namespace) != "" && out.Reason == ""
	if !out.Editable && out.Reason == "" {
		out.Reason = "需要应用配置权限，且目标环境可发布、未冻结"
	}
	return out, 200, nil
}

func (s *Server) handleApplicationConfiguration(c *gin.Context) {
	state, status, err := s.readApplicationConfiguration(c)
	if err != nil {
		Fail(c, status, "%s", err)
		return
	}
	s.OK(c, state)
}

func (s *Server) applicationConfigurationPlan(c *gin.Context, req applicationConfigurationInput) (applicationConfigurationPlan, int, error) {
	var plan applicationConfigurationPlan
	state, status, err := s.readApplicationConfiguration(c)
	if err != nil {
		return plan, status, err
	}
	if !state.Editable {
		return plan, 403, fmt.Errorf("%s", state.Reason)
	}
	if err := s.jenkins.Idle(state.Job); err != nil {
		return plan, 409, fmt.Errorf("请等待当前 Jenkins 构建或排队任务结束后再修改关联：%w", err)
	}
	if len(strings.TrimSpace(req.Reason)) < 2 || len(req.Reason) > 1200 {
		return plan, 400, fmt.Errorf("请填写 2–1200 字符的修改说明")
	}
	if state.RuntimeExists && (state.Replicas < 1 || state.Replicas > 20) {
		return plan, 409, fmt.Errorf("当前副本数超出托管流水线范围，请先核对扩缩容设置")
	}
	spec := appdeploy.Spec{Namespace: state.Namespace, Kind: state.Kind, Name: state.Name, Business: state.Business, Port: state.Port, Nacos: req.Binding}
	var previousBinding *appdeploy.NacosBinding
	if state.Desired != nil {
		previousBinding = &state.Desired.Binding
	}
	if err := s.authorizeDevPlatformConfigs(c, spec, previousBinding); err != nil {
		return plan, 403, err
	}
	runtimeSettings, err := appdeploy.ReadRuntimeSettings(state.manifest)
	if err != nil {
		return plan, 409, err
	}
	for _, variable := range runtimeSettings.Env {
		if !appdeploy.ManagedNacosVariable(variable.Name) && variable.Name != "SERVER_PORT" {
			spec.Env = append(spec.Env, variable)
		}
	}
	// Validate the requested binding before making any Nacos calls.
	if _, err := appdeploy.UpdateNacosManifest(state.manifest, spec, &appdeploy.NacosTarget{ServerAddr: "check.local:8848", Tenant: "check", Group: "check", Secret: "check", UsernameKey: "username", PasswordKey: "password"}); err != nil {
		return plan, 400, err
	}
	existing := state.Runtime != nil && req.Binding != nil && state.Runtime.Binding.Profile == req.Binding.Profile && state.Runtime.Binding.ServiceName == req.Binding.ServiceName
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	target, status, err := s.resolveDeploymentNacosTarget(ctx, spec, existing)
	if err != nil {
		return plan, status, err
	}
	manifest, err := appdeploy.UpdateNacosManifest(state.manifest, spec, target)
	if err != nil {
		return plan, 400, err
	}
	next, err := appdeploy.ReplaceManagedManifest(state.rawConfig, spec, manifest)
	if err != nil {
		return plan, 409, err
	}
	next, err = appdeploy.UpgradeManagedMavenBuild(next, spec)
	if err != nil {
		return plan, 409, err
	}
	script, err := appdeploy.PipelineScript(next)
	if err != nil {
		return plan, 409, err
	}
	if err := s.jenkins.ValidatePipeline(script); err != nil {
		return plan, 409, fmt.Errorf("流水线校验未通过：%w", err)
	}
	plan = applicationConfigurationPlan{Before: state.Desired, After: appdeploy.NacosMetadata(spec, target), Job: state.Job, Publish: state.RuntimeExists, Image: state.Image, Replicas: state.Replicas, Port: state.Port, Warnings: []string{}, state: state, nextConfig: next}
	plan.Fingerprint = appdeploy.Hash([]any{state.rawConfig, state.runtimeHash, manifest, req.Reason})
	if state.RuntimeExists {
		plan.Warnings = append(plan.Warnings, "将保留当前镜像与副本数，通过原 Jenkins 流水线滚动应用配置；服务会重启。")
	} else {
		plan.Warnings = append(plan.Warnings, "当前尚无集群工作负载，本次仅保存流水线配置，首次发布后生效。")
	}
	if req.Binding == nil {
		plan.Warnings = append(plan.Warnings, "移除平台管理的 Nacos 环境变量后，应用将使用自身默认配置；请确认它可以独立启动。")
	}
	if state.Port > 0 && req.Binding != nil {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("应用监听端口固定为 %d，并检查端口就绪；Service 与 Ingress 保持现有关联。", state.Port))
	}
	return plan, 200, nil
}

func (s *Server) handleApplicationConfigurationPlan(c *gin.Context) {
	var req applicationConfigurationInput
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "配置格式无效")
		return
	}
	plan, status, err := s.applicationConfigurationPlan(c, req)
	if err != nil {
		Fail(c, status, "%s", err)
		return
	}
	s.OK(c, plan)
}

func (s *Server) handleApplicationConfigurationSubmit(c *gin.Context) {
	var req applicationConfigurationInput
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) {
		Fail(c, 400, "配置或请求编号无效")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "发布服务尚未就绪")
		return
	}
	entry := s.cat.Lookup(c.Param("ns"), c.Param("kind"), c.Param("name"))
	if entry.BusinessGroup == "" || !s.deploymentScopeForRequest(c, appdeploy.Spec{Namespace: c.Param("ns"), Business: entry.BusinessGroup}) {
		Fail(c, 403, "该应用不在业务与命名空间授权范围内")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	requestHash := appdeploy.Hash([]any{c.Param("ns"), c.Param("kind"), c.Param("name"), req.Binding, req.Reason})
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Type != "application-config" || old.Actor != actor(c) || old.Params["requestHash"] != requestHash {
			Fail(c, 409, "请求编号已用于其他配置变更")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	for _, job := range s.jobs.List(10000) {
		if (job.Type == "application-create" || job.Type == "application-config" || job.Type == "application-delete" || job.Type == "application-migrate" || job.Type == "application-environment" || job.Type == "application-resources" || job.Type == schedulingJobType) && !job.State.Terminal() && job.Namespace == c.Param("ns") && job.Target == c.Param("kind")+"/"+c.Param("name") {
			Fail(c, 409, "该应用已有进行中的任务，请先查看变更任务")
			return
		}
	}
	plan, status, err := s.applicationConfigurationPlan(c, req)
	if err != nil {
		Fail(c, status, "%s", err)
		return
	}
	if req.Fingerprint == "" || req.Fingerprint != plan.Fingerprint {
		Fail(c, 409, "流水线、运行配置或 Nacos 配置已变化，请重新核对")
		return
	}
	state := plan.state
	j := &jobstore.Job{ID: req.RequestID, Type: "application-config", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: state.Namespace, Target: state.Kind + "/" + state.Name, Reason: req.Reason, Params: map[string]any{"requestHash": requestHash, "business": state.Business, "jenkinsJob": state.Job, "jenkinsUrl": s.jenkins.JobURL(state.Job), "phase": "preparing", "publish": plan.Publish, "source": "image", "image": state.Image, "replicas": state.Replicas, "port": state.Port}, Stages: []jobstore.Stage{{Name: "同步流水线"}, {Name: "Jenkins 发布"}, {Name: "运行验证"}}}
	if plan.After != nil {
		j.Params["nacos"] = plan.After
	}
	if err := s.jobs.Create(j); err != nil {
		Fail(c, 500, "配置任务保存失败，尚未修改流水线")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.configure", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Summary: "业务=" + state.Business + "；流水线=" + state.Job, Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go s.runApplicationConfiguration(j, plan)
	s.OK(c, gin.H{"jobId": j.ID})
}

func (s *Server) runApplicationConfiguration(j *jobstore.Job, plan applicationConfigurationPlan) {
	defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, j.ID); s.deployment.mu.Unlock() }()
	fail := func(stage, message string) {
		s.jobs.EndStage(j.ID, stage, false, jobstore.StateFailedExecute, message)
		s.jobs.SetState(j.ID, jobstore.StateFailedExecute, message)
	}
	state := plan.state
	allowed := func() bool {
		return s.auth.Can(j.Actor, "applications.configure") && s.deploymentScope(j.Actor, appdeploy.Spec{Namespace: j.Namespace, Business: state.Business}, "applications.configure") && !s.reg.NamespaceFrozen(j.Namespace)
	}
	if !allowed() {
		fail("同步流水线", "权限已变化或环境已冻结，尚未修改")
		return
	}
	if err := s.jenkins.Idle(state.Job); err != nil {
		fail("同步流水线", "流水线有正在执行或排队的任务，尚未修改配置")
		return
	}
	s.jobs.StartStage(j.ID, "同步流水线")
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "正在备份并同步 Jenkins 配置")
	dir := filepath.Join(s.cfg.DataDir, "application-config-backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		fail("同步流水线", "原流水线备份目录不可用，尚未修改")
		return
	}
	file, err := os.OpenFile(filepath.Join(dir, j.ID+".xml"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fail("同步流水线", "原流水线备份失败，尚未修改")
		return
	}
	_, err = file.WriteString(state.rawConfig)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		fail("同步流水线", "原流水线备份未完成，尚未修改")
		return
	}
	if err := s.jenkins.UpdatePipelineConfig(state.Job, state.rawConfig, plan.nextConfig); err != nil {
		fail("同步流水线", err.Error())
		return
	}
	s.jobs.EndStage(j.ID, "同步流水线", true, "", "Nacos 关联已保存，后续发布将使用此配置")
	if !plan.Publish {
		s.jobs.EndStage(j.ID, "Jenkins 发布", true, "", "仅保存配置，未触发构建")
		s.jobs.EndStage(j.ID, "运行验证", true, "", "首次发布后生效")
		s.jobs.SetState(j.ID, jobstore.StateSucceeded, "Nacos 关联已保存，首次发布后生效")
		return
	}
	if !allowed() {
		fail("Jenkins 发布", "流水线已保存，但权限已变化或环境已冻结，未提交发布")
		return
	}
	if err := s.jobs.Mutate(j.ID, func(v *jobstore.Job) error { v.Params["phase"] = "tracking"; return nil }); err != nil {
		fail("Jenkins 发布", "配置已保存，但提交状态落盘失败，未触发发布")
		return
	}
	s.jobs.StartStage(j.ID, "Jenkins 发布")
	fields := map[string]string{"ACTION": "DEPLOY_EXISTING_IMAGE", "IMAGE_REFERENCE": state.Image, "REPLICAS": fmt.Sprint(state.Replicas), "CREATE_ONLY": "false", "CHECK_ONLY": "false", "RELEASE_ID": j.ID}
	queue, err := s.jenkins.TriggerWithParams(state.Job, fields)
	if err != nil && jenkins.Rejected(err) {
		fail("Jenkins 发布", "配置已保存，但 Jenkins 拒绝发布："+err.Error())
		return
	}
	_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
		v.Params["queueUrl"] = queue
		v.Result = "配置已保存，Jenkins 正在使用当前镜像应用变更"
		if err != nil {
			v.Result = "配置已保存，提交结果待核对；请勿重复发布"
		}
		return nil
	})
}
