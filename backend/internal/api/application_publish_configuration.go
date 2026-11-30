package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type applicationPublishConfiguration struct {
	Namespace         string                    `json:"namespace"`
	Kind              string                    `json:"kind"`
	Name              string                    `json:"name"`
	Business          string                    `json:"business"`
	Job               string                    `json:"job"`
	Editable          bool                      `json:"editable"`
	Reason            string                    `json:"reason,omitempty"`
	RuntimeExists     bool                      `json:"runtimeExists"`
	Port              int32                     `json:"port"`
	Settings          appdeploy.PublishSettings `json:"settings"`
	IngressClasses    []string                  `json:"ingressClasses"`
	TLSSecrets        []string                  `json:"tlsSecrets"`
	StorageClasses    []string                  `json:"storageClasses"`
	EnvValuesReadable bool                      `json:"envValuesReadable"`
	RuntimePending    bool                      `json:"runtimePending"`
	state             applicationConfiguration
	spec              appdeploy.Spec
	tlsVersions       map[string]string
}
type applicationPublishInput struct {
	Settings    appdeploy.PublishSettings `json:"settings"`
	Reason      string                    `json:"reason"`
	Fingerprint string                    `json:"fingerprint"`
	RequestID   string                    `json:"requestId"`
}
type applicationPublishPlan struct {
	Fingerprint    string                    `json:"fingerprint"`
	Before         appdeploy.PublishSettings `json:"before"`
	After          appdeploy.PublishSettings `json:"after"`
	Job            string                    `json:"job"`
	NetworkChanged bool                      `json:"networkChanged"`
	ApplyNetwork   bool                      `json:"applyNetwork"`
	RuntimeChanged bool                      `json:"runtimeChanged"`
	Changes        []string                  `json:"changes"`
	Warnings       []string                  `json:"warnings"`
	state          applicationPublishConfiguration
	next           string
	resources      []appdeploy.NetworkResource
	network        []publishNetworkChange
}

func (s *Server) readApplicationPublishConfiguration(c *gin.Context) (applicationPublishConfiguration, int, error) {
	state, code, err := s.readApplicationConfiguration(c)
	out := applicationPublishConfiguration{Namespace: state.Namespace, Kind: state.Kind, Name: state.Name, Business: state.Business, Job: state.Job, Editable: state.Editable, Reason: state.Reason, RuntimeExists: state.RuntimeExists, Port: state.Port, state: state, IngressClasses: []string{}, TLSSecrets: []string{}, tlsVersions: map[string]string{}}
	if err != nil {
		return out, code, err
	}
	if state.rawConfig == "" {
		out.Editable = false
		return out, 200, nil
	}
	out.spec = appdeploy.Spec{Namespace: state.Namespace, Kind: state.Kind, Name: state.Name, Business: state.Business, Port: state.Port}
	out.Settings, err = appdeploy.ReadPublishSettings(state.rawConfig, out.spec)
	if err != nil {
		out.Editable = false
		out.Reason = err.Error()
		return out, 200, nil
	}
	out.spec = out.Settings.Apply(out.spec)
	out.spec.RuntimeAppliedHash = state.runtimeAppliedHash
	out.EnvValuesReadable = s.auth.Can(actor(c), "config.read")
	out.StorageClasses = []string{}
	if state.RuntimeExists {
		out.RuntimePending = state.runtimeSettingsHash != "" && state.runtimeSettingsHash != appdeploy.Hash(out.Settings.Runtime)
	}
	if !s.auth.Can(actor(c), "jenkins.trigger") {
		out.Editable = false
		out.Reason = "编辑发布配置需要 Jenkins 发布权限"
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	if out.Kind == "statefulset" {
		if classes, e := s.clientset.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); e == nil {
			for _, v := range classes.Items {
				out.StorageClasses = append(out.StorageClasses, v.Name)
			}
		}
	}
	classes, e := s.clientset.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
	if e == nil {
		for _, v := range classes.Items {
			out.IngressClasses = append(out.IngressClasses, v.Name)
		}
	}
	// List metadata only; Secret data never leaves this process.
	secrets, e := s.clientset.CoreV1().Secrets(state.Namespace).List(ctx, metav1.ListOptions{})
	view := s.forRequest(c)
	if e == nil {
		for _, v := range secrets.Items {
			if string(v.Type) == "kubernetes.io/tls" && (view.scope == nil || view.scope.allowed("secret", state.Namespace, v.Name)) {
				out.TLSSecrets = append(out.TLSSecrets, v.Name)
				out.tlsVersions[v.Name] = string(v.UID) + "/" + v.ResourceVersion
			}
		}
	}
	return out, 200, nil
}
func (s *Server) handleApplicationPublishConfiguration(c *gin.Context) {
	state, code, err := s.readApplicationPublishConfiguration(c)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if !state.EnvValuesReadable {
		state.Settings = redactPublishEnvironment(state.Settings)
	}
	s.OK(c, state)
}

func redactPublishEnvironment(p appdeploy.PublishSettings) appdeploy.PublishSettings {
	if p.Runtime == nil {
		return p
	}
	r := *p.Runtime
	r.Env = append([]appdeploy.Env{}, r.Env...)
	for i := range r.Env {
		if r.Env[i].Source == "value" {
			r.Env[i].Value = ""
		}
	}
	p.Runtime = &r
	return p
}

func (s *Server) publishConfigurationIdle(job string) error {
	if s.jobs != nil {
		for _, active := range s.jobs.List(10000) {
			if !active.State.Terminal() && active.Params["jenkinsJob"] == job {
				return fmt.Errorf("应用已有进行中的配置或发布任务，请等待完成")
			}
		}
	}
	if s.releases != nil {
		for _, active := range s.releases.List() {
			if active.Job == job && releases.Active(active) {
				return fmt.Errorf("应用有尚未完成的发布验证，请等待完成")
			}
		}
	}
	if err := s.jenkins.Idle(job); err != nil {
		return fmt.Errorf("请等待 Jenkins 构建或排队任务结束后再编辑")
	}
	return nil
}
func (s *Server) applicationPublishPlan(c *gin.Context, req applicationPublishInput) (applicationPublishPlan, int, error) {
	var p applicationPublishPlan
	state, code, err := s.readApplicationPublishConfiguration(c)
	if err != nil {
		return p, code, err
	}
	if !state.Editable {
		return p, 403, fmt.Errorf("%s", state.Reason)
	}
	if req.Settings.Runtime == nil {
		req.Settings.Runtime = state.Settings.Runtime
	}
	if !state.EnvValuesReadable && req.Settings.Runtime != nil {
		if appdeploy.Hash(req.Settings.Runtime.Env) != appdeploy.Hash(redactPublishEnvironment(state.Settings).Runtime.Env) {
			return p, 403, fmt.Errorf("修改环境变量需要配置读取权限")
		}
		req.Settings.Runtime.Env = append([]appdeploy.Env{}, state.Settings.Runtime.Env...)
	}
	if r := req.Settings.Runtime; r != nil {
		for _, ptr := range []*string{&r.CPURequest, &r.CPULimit, &r.MemoryRequest, &r.MemoryLimit, &r.StorageSize} {
			if *ptr != "" {
				q, e := resource.ParseQuantity(*ptr)
				if e == nil {
					*ptr = q.String()
				}
			}
		}
	}
	if r := req.Settings.Runtime; r != nil {
		if r.ReadinessMode != "http" {
			r.ReadinessPath = ""
		}
		if r.Env == nil {
			r.Env = []appdeploy.Env{}
		}
		if r.ImagePullSecrets == nil {
			r.ImagePullSecrets = []string{}
		}
		for i := range r.Env {
			if r.Env[i].Source == "value" {
				r.Env[i].Resource = ""
				r.Env[i].Key = ""
			} else {
				r.Env[i].Value = ""
			}
		}
	}
	if len(strings.TrimSpace(req.Reason)) < 2 || len(req.Reason) > 1200 {
		return p, 400, fmt.Errorf("请填写 2–1200 字符的修改说明")
	}
	if err = s.publishConfigurationIdle(state.Job); err != nil {
		return p, 409, err
	}
	if err = appdeploy.ValidatePublishSettings(req.Settings, state.spec); err != nil {
		return p, 400, err
	}
	if req.Settings.TLSSecret != "" && state.tlsVersions[req.Settings.TLSSecret] == "" {
		return p, 403, fmt.Errorf("TLS 证书不在当前业务授权范围或不可用")
	}
	if req.Settings.Source != state.Settings.Source {
		return p, 400, fmt.Errorf("应用来源保持不变，Git 流水线可选择发布已有镜像")
	}
	if req.Settings.Source == "git" {
		target, e := deploymentBuildTarget(req.Settings.Apply(state.spec))
		if e != nil {
			return p, 409, e
		}
		fixedRepo, e := appdeploy.PublishImageRepository(state.state.rawConfig, state.spec)
		if preserved := s.cat.Lookup(state.Namespace, state.Kind, state.Name).ImageRepository; preserved != "" && preserved == fixedRepo && strings.HasPrefix(preserved, strings.TrimRight(applicationBuildProfiles()[state.Business].RegistryPrefix, "/")+"/") {
			target.Repository = preserved
		}
		if e != nil || fixedRepo != target.Repository {
			return p, 409, fmt.Errorf("业务构建仓库与已有流水线不一致，请先核对连接")
		}
		if req.Settings.Image != "" && !publishImageInRepository(req.Settings.Image, target.Repository) {
			return p, 400, fmt.Errorf("默认镜像必须属于此业务应用的固定仓库")
		}
	} else {
		if !publishImageInRepository(req.Settings.Image, imageRepository(state.Settings.Image)) {
			return p, 400, fmt.Errorf("默认镜像必须属于当前应用仓库")
		}
	}
	next, resources, err := appdeploy.ReplacePublishSettings(state.state.rawConfig, state.spec, req.Settings)
	if err != nil {
		return p, 409, err
	}
	// A Java build-template change may add missing runtime defaults. Include the
	// effective settings in preview, reference validation and semantic readback.
	effective, err := appdeploy.ReadPublishSettings(next, state.spec)
	if err != nil {
		return p, 409, err
	}
	req.Settings.Runtime = effective.Runtime
	runtimeChanged := appdeploy.Hash(state.Settings.Runtime) != appdeploy.Hash(req.Settings.Runtime)
	if runtimeChanged {
		if state.RuntimeExists && (req.Settings.Runtime.StorageSize != state.Settings.Runtime.StorageSize || req.Settings.Runtime.StorageClass != state.Settings.Runtime.StorageClass) {
			return p, 409, fmt.Errorf("已创建的持久卷不能直接修改存储类型或容量模板，请从存储管理执行扩容或迁移")
		}
		if code, e := s.validatePublishRuntimeReferences(c, state, req.Settings); e != nil {
			return p, code, e
		}
	}
	script, err := appdeploy.PipelineScript(next)
	if err != nil {
		return p, 409, err
	}
	if err = s.jenkins.ValidatePipeline(script); err != nil {
		return p, 409, fmt.Errorf("流水线校验未通过：%w", err)
	}
	changed := appdeploy.Hash(appdeploy.NetworkPlan(req.Settings.Apply(state.spec))) != appdeploy.Hash(appdeploy.NetworkPlan(state.Settings.Apply(state.spec))) || req.Settings.Service != state.Settings.Service
	p = applicationPublishPlan{Before: state.Settings, After: req.Settings, Job: state.Job, NetworkChanged: changed, ApplyNetwork: changed && state.RuntimeExists && !runtimeChanged, RuntimeChanged: runtimeChanged, Changes: []string{}, Warnings: []string{"构建配置与默认作业方式在下次发布时使用；保存不会触发 Jenkins 构建。"}, state: state, next: next, resources: resources}
	if runtimeChanged {
		p.Warnings = append(p.Warnings, "副本、端口、环境变量、资源额度与健康检查将在下一次发布应用时生效。关联的访问资源也随发布一起更新，保存阶段不重启现有 Pod。")
	}
	if appdeploy.Hash(state.Settings) == appdeploy.Hash(req.Settings) {
		return p, 400, fmt.Errorf("尚未修改发布配置")
	}
	if changed {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		p.network, err = s.planPublishNetwork(ctx, state, req.Settings, resources)
		if err != nil {
			return p, 409, err
		}
		for _, change := range p.network {
			p.Changes = append(p.Changes, change.Action+" "+change.Kind+"/"+change.Name)
		}
		if p.ApplyNetwork {
			p.Warnings = append(p.Warnings, "将同步当前 Service 与 Ingress；访问方式变化可能使原节点端口或域名停止使用，Pod 和 Nacos 配置保留。")
		}
		if !state.RuntimeExists {
			p.Warnings = append(p.Warnings, "应用尚未部署，访问配置仅保存到流水线，首次发布时创建。")
		}
	}
	if req.Settings.Action == "BUILD_IMAGE_ONLY" {
		p.Warnings = append(p.Warnings, "默认作业方式为仅构建镜像；后续发布不会部署 Pod，除非改选构建并发布。")
	}
	p.Fingerprint = appdeploy.Hash([]any{state.state.rawConfig, state.state.runtimeHash, req.Settings, req.Reason, p.network, state.tlsVersions})
	return p, 200, nil
}
func imageRepository(image string) string {
	if i := strings.Index(image, "@"); i >= 0 {
		return image[:i]
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i]
	}
	return image
}
func publishImageInRepository(image, repo string) bool {
	return repo != "" && (strings.HasPrefix(image, repo+":") || strings.HasPrefix(image, repo+"@sha256:")) && imageRepository(image) == repo
}
func (s *Server) handleApplicationPublishPlan(c *gin.Context) {
	var req applicationPublishInput
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "发布配置格式无效")
		return
	}
	p, code, err := s.applicationPublishPlan(c, req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if !s.auth.Can(actor(c), "config.read") {
		p.Before = redactPublishEnvironment(p.Before)
		p.After = redactPublishEnvironment(p.After)
	}
	s.OK(c, p)
}
func (s *Server) handleApplicationPublishSubmit(c *gin.Context) {
	var req applicationPublishInput
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) {
		Fail(c, 400, "发布配置或请求编号无效")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "发布服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	requestHash := appdeploy.Hash([]any{c.Param("ns"), c.Param("kind"), c.Param("name"), req.Settings, req.Reason})
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Type != "application-publish-config" || old.Actor != actor(c) || old.Params["requestHash"] != requestHash || !s.forRequest(c).allowedTask(old) {
			Fail(c, 409, "请求编号已用于其他变更")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	p, code, err := s.applicationPublishPlan(c, req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if req.Fingerprint == "" || req.Fingerprint != p.Fingerprint {
		Fail(c, 409, "发布配置或集群资源已变化，请重新预览")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if p.ApplyNetwork {
		if err = s.dryRunPublishNetwork(ctx, p.network); err != nil {
			Fail(c, 409, "访问资源预检未通过：%s", err)
			return
		}
	}
	state := p.state
	j := &jobstore.Job{ID: req.RequestID, Type: "application-publish-config", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: state.Namespace, Target: state.Kind + "/" + state.Name, Reason: req.Reason, Params: map[string]any{"requestHash": requestHash, "business": state.Business, "jenkinsJob": state.Job, "networkChanged": p.NetworkChanged, "runtimeChanged": p.RuntimeChanged, "settings": redactPublishEnvironment(p.After)}, Stages: []jobstore.Stage{{Name: "保存发布配置"}, {Name: "同步访问资源"}, {Name: "读回核对"}}}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "任务保存失败，尚未修改配置")
		return
	}
	fail := func(stage, message string, state jobstore.State) {
		s.jobs.EndStage(j.ID, stage, false, state, message)
		s.jobs.SetState(j.ID, state, message)
		s.OK(c, gin.H{"jobId": j.ID})
	}
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "")
	s.jobs.StartStage(j.ID, "保存发布配置")
	if err = s.backupGatewayPipeline(j.ID, &gatewayPipelineChange{previous: state.state.rawConfig}); err != nil {
		fail("保存发布配置", "原配置备份失败，尚未修改", jobstore.StateFailedExecute)
		return
	}
	if err = s.jenkins.Idle(state.Job); err != nil {
		fail("保存发布配置", "Jenkins 已有新的构建或排队任务，尚未修改", jobstore.StateFailedPreflight)
		return
	}
	actual, err := s.jenkins.UpdatePipelineConfigSnapshot(state.Job, state.state.rawConfig, p.next)
	if err != nil {
		fail("保存发布配置", "流水线同步结果待核对，未提交访问资源变更："+err.Error(), jobstore.StatePartial)
		return
	}
	if !appdeploy.PublishParametersMatch(actual, p.After) {
		fail("保存发布配置", "流水线已提交，但 Jenkins 参数读回不一致，请核对任务与备份", jobstore.StatePartial)
		return
	}
	readback, e := appdeploy.ReadPublishSettings(actual, state.spec)
	if e != nil || appdeploy.Hash(readback.Runtime) != appdeploy.Hash(p.After.Runtime) {
		fail("保存发布配置", "流水线已提交，但运行参数读回不一致，请核对任务与备份", jobstore.StatePartial)
		return
	}
	s.jobs.EndStage(j.ID, "保存发布配置", true, "", "已保存到原 Jenkins 任务，未触发构建")
	s.jobs.StartStage(j.ID, "同步访问资源")
	if p.ApplyNetwork {
		if err = s.applyPublishNetwork(ctx, p.network); err != nil {
			fail("同步访问资源", "发布配置已保存，访问资源同步未完成，请刷新后重新核对："+err.Error(), jobstore.StatePartial)
			return
		}
	}
	s.jobs.EndStage(j.ID, "同步访问资源", true, "", map[bool]string{true: "当前访问资源已同步", false: "当前访问资源保持不变"}[p.ApplyNetwork])
	s.jobs.StartStage(j.ID, "读回核对")
	if p.ApplyNetwork {
		if err = s.verifyPublishNetwork(ctx, p.network); err != nil {
			fail("读回核对", "配置已保存，访问资源读回未通过，请核对："+err.Error(), jobstore.StatePartial)
			return
		}
	}
	s.jobs.EndStage(j.ID, "读回核对", true, "", "配置读回一致")
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, "发布配置已保存；可按当前配置重新发起发布")
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.publish-config", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Summary: "业务=" + state.Business + "；流水线=" + state.Job, Result: "saved", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, gin.H{"jobId": j.ID})
}
