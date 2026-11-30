package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type applicationMigrationInput struct {
	NewName      string `json:"newName"`
	DisplayName  string `json:"displayName"`
	KeepAliases  bool   `json:"keepAliases"`
	Reason       string `json:"reason"`
	Fingerprint  string `json:"fingerprint"`
	RequestID    string `json:"requestId"`
	Confirmation string `json:"confirmation"`
}
type applicationMigrationChange struct {
	Kind   string `json:"kind"`
	Before string `json:"before"`
	After  string `json:"after"`
	Action string `json:"action"`
}
type applicationMigrationPlan struct {
	Identity     applicationIdentity          `json:"identity"`
	NewName      string                       `json:"newName"`
	DisplayName  string                       `json:"displayName"`
	KeepAliases  bool                         `json:"keepAliases"`
	Changes      []applicationMigrationChange `json:"changes"`
	Warnings     []string                     `json:"warnings"`
	Fingerprint  string                       `json:"fingerprint"`
	Reason       string                       `json:"reason"`
	old          *appsv1.Deployment
	desired      *appsv1.Deployment
	network      []appdeploy.NetworkResource
	services     []*corev1.Service
	ingresses    []*netv1.Ingress
	aliases      []*corev1.Service
	nodePorts    map[string]bool
	oldIngresses []*netv1.Ingress
	rawPipeline  string
	oldSpec      appdeploy.Spec
}

func migrationMeta(v metav1.ObjectMeta, name string) metav1.ObjectMeta {
	annotations := map[string]string{}
	for k, value := range v.Annotations {
		if k != "kubectl.kubernetes.io/last-applied-configuration" {
			annotations[k] = value
		}
	}
	return metav1.ObjectMeta{Name: name, Namespace: v.Namespace, Labels: v.Labels, Annotations: annotations}
}
func (s *Server) planApplicationMigration(c *gin.Context, input applicationMigrationInput) (*applicationMigrationPlan, error) {
	if c.Param("kind") != "deployment" {
		return nil, gatewayErr(409, "资源改名采用新旧 Deployment 迁移；StatefulSet 需要单独的数据与 PVC 迁移方案")
	}
	if len(input.NewName) > 50 || len(validation.IsDNS1123Label(input.NewName)) > 0 || input.NewName == c.Param("name") {
		return nil, gatewayErr(400, "新资源名称须为 1–50 位小写字母、数字或连字符，且与原名称不同")
	}
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if err := catalog.ValidateDisplayName(input.DisplayName); err != nil {
		return nil, gatewayErr(400, err.Error())
	}
	if utf8.RuneCountInString(strings.TrimSpace(input.Reason)) < 2 || utf8.RuneCountInString(input.Reason) > 1200 {
		return nil, gatewayErr(400, "请填写 2–1200 字符的迁移原因")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
	defer cancel()
	state, err := s.applicationIdentity(ctx, c)
	if err != nil {
		return nil, err
	}
	if !state.Exists {
		return nil, gatewayErr(409, "尚未部署的应用没有运行资源可迁移")
	}
	if err = s.applicationRemovalIdle(state); err != nil {
		return nil, err
	}
	if state.JenkinsJob == "" {
		return nil, gatewayErr(409, "请先为应用关联可同步发布目标的 Jenkins 托管流水线")
	}
	if state.entry.MultiInstance == catalog.MISingleOnly {
		return nil, gatewayErr(409, "此应用登记为单实例约束，不能并行创建新旧副本迁移")
	}
	for _, job := range s.jobs.List(10000) {
		if !job.State.Terminal() && job.Namespace == state.Namespace && job.Target == "deployment/"+input.NewName {
			return nil, gatewayErr(409, "新名称已有进行中的任务，请先核对")
		}
	}
	old := state.workload.Object.(*appsv1.Deployment)
	if old.DeletionTimestamp != nil || old.Spec.Replicas == nil || *old.Spec.Replicas < 1 || old.Status.ObservedGeneration < old.Generation || old.Status.UpdatedReplicas != *old.Spec.Replicas || old.Status.ReadyReplicas != *old.Spec.Replicas || old.Status.AvailableReplicas != *old.Spec.Replicas {
		return nil, gatewayErr(409, "原应用必须完成滚动更新且全部副本就绪后，才能迁移名称")
	}
	for _, v := range old.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil || v.Ephemeral != nil || v.HostPath != nil {
			return nil, gatewayErr(409, "应用使用持久化卷或宿主机目录，请使用数据迁移方案，避免新旧副本同时写入")
		}
	}
	if len(old.OwnerReferences) > 0 || len(old.Spec.Selector.MatchExpressions) > 0 {
		return nil, gatewayErr(409, "此应用由外部控制器或自定义选择器管理，请先核对迁移方式")
	}
	for _, e := range s.cat.List() {
		if e.Namespace == state.Namespace && e.Name == input.NewName {
			return nil, gatewayErr(409, "新名称已有应用登记，不能覆盖")
		}
	}
	if _, e := s.clientset.AppsV1().Deployments(state.Namespace).Get(ctx, input.NewName, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
		return nil, gatewayErr(409, "新名称的 Deployment 已存在或无法核对")
	}
	if _, e := s.clientset.AppsV1().StatefulSets(state.Namespace).Get(ctx, input.NewName, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
		return nil, gatewayErr(409, "新名称的 StatefulSet 已存在或无法核对")
	}
	raw, exists, e := s.jenkins.Config(state.JenkinsJob)
	if e != nil || !exists {
		return nil, gatewayErr(503, "无法读取关联的 Jenkins 流水线")
	}
	if disabled, e := appdeploy.PipelineDisabled(raw); e != nil || disabled {
		return nil, gatewayErr(409, "关联流水线已暂停或不可读取，请先确认任务状态")
	}
	oldSpec := appdeploy.Spec{Namespace: state.Namespace, Kind: state.Kind, Name: state.Name, Business: state.Business}
	manifest, e := appdeploy.ReadManagedManifest(raw, oldSpec)
	if e != nil {
		return nil, gatewayErr(409, "此应用使用手工流水线，无法保证改名后不会重新创建旧资源；请先转为平台托管流水线")
	}
	var base appsv1.Deployment
	if json.Unmarshal(manifest, &base) != nil || base.Labels["k3s-ops.io/deployment-id"] != old.Labels["k3s-ops.io/deployment-id"] {
		return nil, gatewayErr(409, "运行资源与 Jenkins 托管归属不一致")
	}
	hpas, e := s.clientset.AutoscalingV2().HorizontalPodAutoscalers(state.Namespace).List(ctx, metav1.ListOptions{})
	if e != nil {
		return nil, gatewayErr(503, "无法核对 HPA 关联")
	}
	for _, h := range hpas.Items {
		if strings.EqualFold(h.Spec.ScaleTargetRef.Kind, "Deployment") && h.Spec.ScaleTargetRef.Name == state.Name {
			return nil, gatewayErr(409, "此应用关联 HPA，请先停用并在新名称下重新关联自动扩缩容")
		}
	}
	oldNetwork, e := appdeploy.ReadManagedNetwork(raw, oldSpec)
	if e != nil {
		return nil, gatewayErr(409, e.Error())
	}
	p := &applicationMigrationPlan{Identity: state, NewName: input.NewName, DisplayName: input.DisplayName, KeepAliases: input.KeepAliases, Reason: strings.TrimSpace(input.Reason), Changes: []applicationMigrationChange{}, Warnings: []string{"迁移期间新旧副本会短暂并行；新副本验证通过后才切换访问入口。", "使用当前镜像、环境变量和配置引用迁移；Git、镜像仓库与 Nacos 服务名保持独立管理。", "保留原 Jenkins 任务路径及构建历史，暂停任务后同步部署目标，迁移结束再启用。"}, old: old, oldSpec: oldSpec, rawPipeline: raw}
	afterSpec := oldSpec
	afterSpec.Name = input.NewName
	p.desired = old.DeepCopy()
	p.desired.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
	p.desired.ObjectMeta = migrationMeta(old.ObjectMeta, input.NewName)
	p.desired.Status = appsv1.DeploymentStatus{}
	p.desired.Labels = appdeploy.ResourceIdentityLabels(afterSpec, p.desired.Labels)
	p.desired.Spec.Template.Labels = appdeploy.ResourceIdentityLabels(afterSpec, p.desired.Spec.Template.Labels)
	if p.desired.Spec.Template.Labels["app"] == state.Name {
		p.desired.Spec.Template.Labels["app"] = input.NewName
	}
	p.desired.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"k3s-ops.io/deployment-id": p.desired.Labels["k3s-ops.io/deployment-id"]}}
	delete(p.desired.Spec.Template.Annotations, "kubectl.kubernetes.io/last-applied-configuration")
	p.Changes = append(p.Changes, applicationMigrationChange{"Deployment", state.Name, input.NewName, "create-verify-replace"}, applicationMigrationChange{"Pod", state.Name + "-*", input.NewName + "-*", "recreate"})
	removal := &applicationRemovalPlan{}
	if e = s.applicationRemovalNetwork(ctx, state, removal); e != nil {
		return nil, e
	}
	resources := map[string]applicationRemovalResource{}
	p.nodePorts = map[string]bool{}
	oldOwner := nodePortOwner(state.Kind, state.Name, old.UID)
	for _, r := range removal.Resources {
		resources[r.Kind+"/"+r.Name] = r
		if r.Kind == "service" {
			service := r.Object.(*corev1.Service)
			if r.Action == "retain" {
				if !labels.SelectorFromSet(service.Spec.Selector).Matches(labels.Set(p.desired.Spec.Template.Labels)) {
					return nil, gatewayErr(409, "共享 Service "+r.Name+" 依赖旧应用标签，请先拆分共享入口后迁移")
				}
				continue
			}
			_, nodePort := ownedNodePort(service, oldOwner)
			if len(service.OwnerReferences) > 0 && !nodePort {
				return nil, gatewayErr(409, "Service 存在自动回收关系，请先解除后迁移")
			}
			if nodePort {
				p.nodePorts[service.Name] = true
			}
			p.aliases = append(p.aliases, service)
		} else if r.Action == "retain" && !input.KeepAliases {
			return nil, gatewayErr(409, "共享 Ingress 仍引用旧 Service，请勾选保留兼容入口后迁移")
		}
	}
	for _, r := range oldNetwork {
		live, ok := resources[r.Kind+"/"+r.Name]
		if !ok || live.Action != "delete" {
			return nil, gatewayErr(409, "流水线关联的 "+r.Kind+"/"+r.Name+" 不存在、被共享或由其他控制器管理")
		}
		switch r.Kind {
		case "service":
			v := live.Object.(*corev1.Service)
			if v.Spec.ClusterIP == "None" || v.Spec.Type == corev1.ServiceTypeLoadBalancer || v.Spec.Type == corev1.ServiceTypeExternalName || len(v.Spec.ExternalIPs) > 0 {
				return nil, gatewayErr(409, "当前 Service 为特殊网络入口，需要单独核对地址迁移")
			}
			if _, e := s.clientset.CoreV1().Services(state.Namespace).Get(ctx, input.NewName, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
				return nil, gatewayErr(409, "新名称的 Service 已存在或无法核对")
			}
			next := v.DeepCopy()
			next.ObjectMeta = migrationMeta(v.ObjectMeta, input.NewName)
			next.Labels = appdeploy.ResourceIdentityLabels(afterSpec, next.Labels)
			next.Status = corev1.ServiceStatus{}
			next.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}
			next.Spec.ClusterIP = ""
			next.Spec.ClusterIPs = nil
			next.Spec.IPFamilies = nil
			next.Spec.IPFamilyPolicy = nil
			next.Spec.HealthCheckNodePort = 0
			for i := range next.Spec.Ports {
				next.Spec.Ports[i].NodePort = 0
			}
			next.Spec.Selector = p.desired.Spec.Selector.MatchLabels
			p.services = append(p.services, next)
			b, _ := json.Marshal(next)
			p.network = append(p.network, appdeploy.NetworkResource{Kind: r.Kind, Name: next.Name, JSON: b})
			p.Changes = append(p.Changes, applicationMigrationChange{"Service", v.Name, next.Name, "create"})
		case "ingress":
			v := live.Object.(*netv1.Ingress)
			if _, e := s.clientset.NetworkingV1().Ingresses(state.Namespace).Get(ctx, input.NewName, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
				return nil, gatewayErr(409, "新名称的 Ingress 已存在或无法核对")
			}
			next := v.DeepCopy()
			next.ObjectMeta = migrationMeta(v.ObjectMeta, input.NewName)
			next.Labels = appdeploy.ResourceIdentityLabels(afterSpec, next.Labels)
			next.Status = netv1.IngressStatus{}
			next.TypeMeta = metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"}
			if next.Spec.DefaultBackend != nil && next.Spec.DefaultBackend.Service != nil {
				next.Spec.DefaultBackend.Service.Name = input.NewName
			}
			for i := range next.Spec.Rules {
				if next.Spec.Rules[i].HTTP != nil {
					for j := range next.Spec.Rules[i].HTTP.Paths {
						next.Spec.Rules[i].HTTP.Paths[j].Backend.Service.Name = input.NewName
					}
				}
			}
			p.ingresses = append(p.ingresses, next)
			p.oldIngresses = append(p.oldIngresses, v)
			b, _ := json.Marshal(next)
			p.network = append(p.network, appdeploy.NetworkResource{Kind: r.Kind, Name: next.Name, JSON: b})
			p.Changes = append(p.Changes, applicationMigrationChange{"Ingress", v.Name, next.Name, "create-switch"})
		}
	}
	legacyAliases := len(p.aliases) - len(p.nodePorts)
	if len(p.services) == 0 && legacyAliases > 0 {
		return nil, gatewayErr(409, "当前 Service 未写入托管流水线，请先保存一致的发布配置")
	}
	for _, v := range p.aliases {
		if p.nodePorts[v.Name] {
			p.Changes = append(p.Changes, applicationMigrationChange{"NodePort", v.Name, v.Name, "compatibility-alias"})
			continue
		}
		action := "delete-after-switch"
		if input.KeepAliases {
			action = "compatibility-alias"
		}
		p.Changes = append(p.Changes, applicationMigrationChange{"Service", v.Name, input.NewName, action})
	}
	if input.KeepAliases && legacyAliases > 0 {
		p.Warnings = append(p.Warnings, "旧 Service 作为兼容入口保留并转向新 Pod，原集群内 DNS 与 NodePort 可继续使用；新 Service 会分配新的地址与端口。")
	}
	if !input.KeepAliases && legacyAliases > 0 {
		p.Warnings = append(p.Warnings, "迁移后删除旧 Service；依赖旧 DNS 或 NodePort 的调用方需切换到新地址。")
	}
	p.Changes = append(p.Changes, applicationMigrationChange{"Jenkins", state.JenkinsJob, state.JenkinsJob, "update-deployment-target"}, applicationMigrationChange{"Catalog", state.Name, input.NewName, "move"})
	wb, _ := json.Marshal(p.desired)
	next, e := appdeploy.MigratePipeline(raw, oldSpec, input.NewName, input.DisplayName, wb, p.network)
	if e != nil {
		return nil, gatewayErr(409, "流水线无法安全同步："+e.Error())
	}
	script, e := appdeploy.PipelineScript(next)
	if e != nil {
		return nil, gatewayErr(409, e.Error())
	}
	if e = s.jenkins.ValidatePipeline(script); e != nil {
		return nil, gatewayErr(409, "迁移后的 Jenkins 脚本校验未通过："+e.Error())
	}
	if e = s.dryRunApplicationMigration(ctx, p); e != nil {
		return nil, gatewayErr(409, "Kubernetes 迁移预检未通过，请核对创建、更新和删除权限："+e.Error())
	}
	fingerprints := []any{state.Revision, state.workload.Hash, input.NewName, input.DisplayName, input.KeepAliases, p.Reason, raw}
	for _, r := range removal.Resources {
		fingerprints = append(fingerprints, []any{r.Kind, r.Name, r.UID, r.Hash, r.Action})
	}
	p.Fingerprint = gatewayHash(fingerprints)
	return p, nil
}

func (s *Server) dryRunApplicationMigration(ctx context.Context, p *applicationMigrationPlan) error {
	ns := p.Identity.Namespace
	opt := metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}
	if _, err := s.clientset.AppsV1().Deployments(ns).Create(ctx, p.desired, opt); err != nil {
		return err
	}
	for _, v := range p.services {
		if _, err := s.clientset.CoreV1().Services(ns).Create(ctx, v, opt); err != nil {
			return err
		}
	}
	for _, v := range p.ingresses {
		if _, err := s.clientset.NetworkingV1().Ingresses(ns).Create(ctx, v, opt); err != nil {
			return err
		}
	}
	for _, v := range p.aliases {
		next := v.DeepCopy()
		next.Spec.Selector = p.desired.Spec.Selector.MatchLabels
		if _, err := s.clientset.CoreV1().Services(ns).Update(ctx, next, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}}); err != nil {
			return err
		}
	}
	if err := s.removeApplicationResource(ctx, ns, *p.Identity.workload, true); err != nil {
		return err
	}
	for _, v := range p.oldIngresses {
		if err := s.removeApplicationResource(ctx, ns, removalResource("ingress", v, v.Spec, v), true); err != nil {
			return err
		}
	}
	if !p.KeepAliases {
		for _, v := range p.aliases {
			if p.nodePorts[v.Name] {
				continue
			}
			if err := s.removeApplicationResource(ctx, ns, removalResource("service", v, v.Spec, v), true); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Server) handleApplicationMigrationPlan(c *gin.Context) {
	var req applicationMigrationInput
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "迁移配置无效")
		return
	}
	p, err := s.planApplicationMigration(c, req)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, p)
}
func (s *Server) handleApplicationMigration(c *gin.Context) {
	var req applicationMigrationInput
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) || req.Fingerprint == "" {
		Fail(c, 400, "需要迁移计划与有效请求编号")
		return
	}
	if req.Confirmation != c.Param("ns")+"/"+c.Param("name")+" -> "+req.NewName {
		Fail(c, 400, "请准确输入迁移确认内容")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	hash := gatewayHash([]any{c.Param("ns"), c.Param("kind"), c.Param("name"), req.NewName, req.DisplayName, req.KeepAliases, strings.TrimSpace(req.Reason), req.Fingerprint})
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Type != "application-migrate" || old.Actor != actor(c) || old.Params["requestHash"] != hash || !s.forRequest(c).allowedTask(old) {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	p, err := s.planApplicationMigration(c, req)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if p.Fingerprint != req.Fingerprint {
		Fail(c, 409, "应用、关联入口或流水线已变化，请重新预览")
		return
	}
	dir := filepath.Join(s.cfg.DataDir, "application-migrations", req.RequestID)
	if err = os.MkdirAll(dir, 0700); err != nil {
		Fail(c, 500, "无法保存迁移备份，尚未修改资源")
		return
	}
	b, _ := json.MarshalIndent(map[string]any{"catalog": p.Identity.entry, "deployment": p.old, "services": p.aliases, "ingresses": p.oldIngresses, "pipeline": p.rawPipeline}, "", "  ")
	if err = os.WriteFile(filepath.Join(dir, "before.json"), b, 0600); err != nil {
		Fail(c, 500, "迁移备份保存失败，尚未修改资源")
		return
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "application-migrate", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: p.Identity.Namespace, Target: p.Identity.Kind + "/" + p.Identity.Name, Reason: p.Reason, Params: map[string]any{"requestHash": hash, "business": p.Identity.Business, "jenkinsJob": p.Identity.JenkinsJob, "newName": p.NewName, "displayName": p.DisplayName, "keepAliases": p.KeepAliases, "changes": p.Changes}, Stages: []jobstore.Stage{{Name: "暂停发布与创建新资源"}, {Name: "验证新 Pod"}, {Name: "切换入口与发布目标"}, {Name: "清理旧资源"}}}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "迁移任务保存失败，尚未修改资源")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.migrate", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Summary: p.NewName + " · " + p.Reason, Result: "accepted", SourceIP: audit.ClientIP(c.Request)})
	go s.runApplicationMigration(j, p)
	s.OK(c, gin.H{"jobId": j.ID})
}

func (s *Server) runApplicationMigration(j *jobstore.Job, p *applicationMigrationPlan) {
	defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, j.ID); s.deployment.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(s.deployment.ctx, 7*time.Minute)
	defer cancel()
	ns := j.Namespace
	pipelineSnapshot := ""
	pipelineTargetChanged := false
	cutover := false
	stage := "暂停发布与创建新资源"
	created := []applicationRemovalResource{}
	updatedAliases := []*corev1.Service{}
	newDeploymentUID := types.UID("")
	uncertain := false
	restore := func() []string {
		issues := []string{}
		if uncertain {
			issues = append(issues, "外部写入结果待核对，保留新旧资源与流水线暂停状态")
		}
		cleanupCtx, stop := context.WithTimeout(context.Background(), 45*time.Second)
		defer stop()
		for i := len(updatedAliases) - 1; i >= 0; i-- {
			applied := updatedAliases[i]
			var original *corev1.Service
			for _, v := range p.aliases {
				if v.Name == applied.Name {
					original = v
					break
				}
			}
			live, e := s.clientset.CoreV1().Services(ns).Get(cleanupCtx, applied.Name, metav1.GetOptions{})
			if original == nil || e != nil || live.UID != applied.UID || removalResource("service", live, live.Spec, live).Hash != removalResource("service", applied, applied.Spec, applied).Hash {
				issues = append(issues, "入口 "+applied.Name+" 需人工核对")
				continue
			}
			live.Spec = original.Spec
			live.Labels = original.Labels
			live.Annotations = original.Annotations
			live.OwnerReferences = original.OwnerReferences
			if _, e = s.clientset.CoreV1().Services(ns).Update(cleanupCtx, live, metav1.UpdateOptions{}); e != nil {
				issues = append(issues, "旧入口恢复未确认")
			}
		}
		// Restore the original pipeline only while its exact disabled snapshot is still present.
		if pipelineSnapshot != "" && !uncertain {
			if _, e := s.jenkins.UpdatePipelineConfigSnapshot(p.Identity.JenkinsJob, pipelineSnapshot, p.rawPipeline); e != nil {
				issues = append(issues, "Jenkins 恢复未确认，保留暂停状态并核对备份")
			}
		}
		// Do not delete new resources if traffic or publication restoration is uncertain.
		if len(issues) == 0 {
			for i := len(created) - 1; i >= 0; i-- {
				if e := s.removeApplicationResource(cleanupCtx, ns, created[i], false); e != nil && !apierrors.IsNotFound(e) {
					issues = append(issues, "新资源 "+created[i].Kind+"/"+created[i].Name+" 待清理")
				}
			}
		}
		return issues
	}
	fail := func(message string) {
		s.jobs.EndStage(j.ID, stage, false, jobstore.StateFailedExecute, message)
		state := jobstore.StatePartial
		if !cutover {
			issues := restore()
			if len(issues) == 0 {
				state = jobstore.StateFailedExecute
				message += "；已恢复原发布配置与入口，旧 Deployment 保留"
			} else {
				message += "；" + strings.Join(issues, "；")
			}
		}
		if cutover && pipelineTargetChanged && pipelineSnapshot != "" {
			if next, e := appdeploy.SetPipelineDisabled(pipelineSnapshot, false); e == nil {
				if _, e = s.jenkins.UpdatePipelineConfigSnapshot(p.Identity.JenkinsJob, pipelineSnapshot, next); e != nil {
					message += "；新流水线仍暂停，请核对后启用"
				}
			}
		}
		s.jobs.SetState(j.ID, state, message)
		s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.migrate.result", Namespace: ns, Target: j.Target, JobID: j.ID, Result: message})
	}
	if !s.auth.Can(j.Actor, "applications.migrate") || !s.auth.ScopeFor(j.Actor, "applications.migrate").Allows(ns, p.Identity.Business) || s.reg.NamespaceFrozen(ns) {
		fail("迁移权限已变化或环境被冻结")
		return
	}
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "")
	s.jobs.StartStage(j.ID, stage)
	paused, err := appdeploy.SetPipelineDisabled(p.rawPipeline, true)
	if err != nil {
		fail(err.Error())
		return
	}
	pipelineSnapshot, err = s.jenkins.UpdatePipelineConfigSnapshot(p.Identity.JenkinsJob, p.rawPipeline, paused)
	if err != nil {
		uncertain = true
		fail("暂停流水线未确认，尚未创建新资源：" + err.Error())
		return
	}
	if err = s.jenkins.Idle(p.Identity.JenkinsJob); err != nil {
		fail("检测到并发 Jenkins 构建，停止迁移")
		return
	}
	d, err := s.clientset.AppsV1().Deployments(ns).Create(ctx, p.desired, metav1.CreateOptions{})
	if err != nil {
		fail("创建新 Deployment 未确认，请核对资源与备份：" + err.Error())
		return
	}
	newDeploymentUID = d.UID
	p.desired.Spec = d.Spec
	created = append(created, removalResource("deployment", d, d.Spec, d))
	for i, v := range p.services {
		actual, e := s.clientset.CoreV1().Services(ns).Create(ctx, v, metav1.CreateOptions{})
		if e != nil {
			fail("创建新 Service 未确认：" + e.Error())
			return
		}
		p.services[i] = actual
		created = append(created, removalResource("service", actual, actual.Spec, actual))
	}
	s.jobs.EndStage(j.ID, stage, true, "", "新 Deployment 与 Service 已创建，原应用继续服务")
	stage = "验证新 Pod"
	s.jobs.StartStage(j.ID, stage)
	s.jobs.SetState(j.ID, jobstore.StateVerifying, "")
	waitCtx, stop := context.WithTimeout(ctx, 4*time.Minute)
	for {
		actual, e := s.clientset.AppsV1().Deployments(ns).Get(waitCtx, p.NewName, metav1.GetOptions{})
		if e != nil || actual.UID != newDeploymentUID || gatewayHash(actual.Spec) != gatewayHash(p.desired.Spec) {
			stop()
			fail("新 Deployment 已变化或无法读取，停止切换入口")
			return
		}
		r := *p.desired.Spec.Replicas
		if actual.Status.ObservedGeneration >= actual.Generation && actual.Status.ReadyReplicas == r && actual.Status.UpdatedReplicas == r && actual.Status.AvailableReplicas == r {
			break
		}
		select {
		case <-waitCtx.Done():
			stop()
			fail("新 Pod 在等待时间内未全部就绪，已停止切换入口")
			return
		case <-time.After(time.Second):
		}
	}
	stop()
	s.jobs.EndStage(j.ID, stage, true, "", "新 Deployment 已完成滚动更新并全部就绪")
	if !s.auth.Can(j.Actor, "applications.migrate") || !s.auth.ScopeFor(j.Actor, "applications.migrate").Allows(ns, p.Identity.Business) || s.reg.NamespaceFrozen(ns) {
		fail("切换前权限已变化或环境被冻结，停止迁移")
		return
	}
	stage = "切换入口与发布目标"
	s.jobs.StartStage(j.ID, stage)
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "")
	// Switch traffic before Ingress names change. Owned NodePorts keep their
	// allocation and transfer ownership before deleting the old Deployment.
	for _, v := range p.aliases {
		live, e := s.clientset.CoreV1().Services(ns).Get(ctx, v.Name, metav1.GetOptions{})
		if e != nil || live.UID != v.UID || removalResource("service", live, live.Spec, live).Hash != removalResource("service", v, v.Spec, v).Hash {
			fail("原 Service 关联已变化，停止切换")
			return
		}
		live.Spec.Selector = p.desired.Spec.Selector.MatchLabels
		if p.nodePorts[v.Name] {
			live.OwnerReferences = []metav1.OwnerReference{nodePortOwner("deployment", p.NewName, newDeploymentUID)}
		} else {
			if live.Annotations == nil {
				live.Annotations = map[string]string{}
			}
			live.Annotations["k3s-ops.io/migration-alias"] = p.NewName
		}
		actual, e := s.clientset.CoreV1().Services(ns).Update(ctx, live, metav1.UpdateOptions{})
		if e != nil {
			uncertain = true
			fail("切换原 Service 未确认，请核对入口：" + e.Error())
			return
		}
		updatedAliases = append(updatedAliases, actual)
	}
	for _, v := range p.ingresses {
		actual, e := s.clientset.NetworkingV1().Ingresses(ns).Create(ctx, v, metav1.CreateOptions{})
		if e != nil {
			fail("新 Ingress 创建未确认：" + e.Error())
			return
		}
		created = append(created, removalResource("ingress", actual, actual.Spec, actual))
	}
	// Rebuild the fixed managed network with the allocated Service addresses/ports.
	for i, r := range p.network {
		if r.Kind == "service" {
			for _, v := range p.services {
				if v.Name == r.Name {
					snapshot := v.DeepCopy()
					snapshot.ObjectMeta = migrationMeta(v.ObjectMeta, v.Name)
					snapshot.Status = corev1.ServiceStatus{}
					snapshot.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}
					b, _ := json.Marshal(snapshot)
					p.network[i].JSON = b
				}
			}
		}
	}
	wb, _ := json.Marshal(p.desired)
	next, e := appdeploy.MigratePipeline(p.rawPipeline, p.oldSpec, p.NewName, p.DisplayName, wb, p.network)
	if e != nil {
		fail("生成新发布目标失败：" + e.Error())
		return
	}
	updatedPipeline, updateErr := s.jenkins.UpdatePipelineConfigSnapshot(p.Identity.JenkinsJob, pipelineSnapshot, next)
	if updateErr != nil {
		uncertain = true
		fail("Jenkins 新部署目标同步未确认，保留原 Deployment：" + updateErr.Error())
		return
	}
	pipelineSnapshot = updatedPipeline
	pipelineTargetChanged = true
	newEntry := p.Identity.entry
	newEntry.Name = p.NewName
	newEntry.DisplayName = p.DisplayName
	if repository, e := appdeploy.PublishImageRepository(p.rawPipeline, p.oldSpec); e == nil {
		newEntry.ImageRepository = repository
	}
	applicationManagement.Lock()
	err = s.cat.Move(p.Identity.entry, newEntry)
	applicationManagement.Unlock()
	if err != nil {
		fail("业务台账迁移未完成：" + err.Error())
		return
	}
	cutover = true
	_ = s.jobs.Mutate(j.ID, func(stored *jobstore.Job) error { stored.Params["cutover"] = true; return nil })
	s.jobs.EndStage(j.ID, stage, true, "", "入口已切换，Jenkins 原任务已关联新资源名称")
	stage = "清理旧资源"
	s.jobs.StartStage(j.ID, stage)
	for _, v := range p.oldIngresses {
		if err = s.removeApplicationResource(ctx, ns, removalResource("ingress", v, v.Spec, v), false); err != nil && !apierrors.IsNotFound(err) {
			fail("新应用已接管，旧 Ingress 待清理")
			return
		}
	}
	if !p.KeepAliases {
		for _, v := range updatedAliases {
			if p.nodePorts[v.Name] {
				continue
			}
			if err = s.removeApplicationResource(ctx, ns, removalResource("service", v, v.Spec, v), false); err != nil && !apierrors.IsNotFound(err) {
				fail("新应用已接管，旧 Service 待清理")
				return
			}
		}
	}
	if err = s.removeApplicationResource(ctx, ns, *p.Identity.workload, false); err != nil && !apierrors.IsNotFound(err) {
		fail("新应用已接管，旧 Deployment 内容变化或清理未确认")
		return
	}
	for {
		_, e := s.clientset.AppsV1().Deployments(ns).Get(ctx, p.old.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(e) {
			break
		}
		if e != nil {
			fail("新应用已接管，暂时无法核对旧资源回收结果")
			return
		}
		select {
		case <-ctx.Done():
			fail("新应用已接管，旧资源仍在终止，请核对 Finalizer")
			return
		case <-time.After(time.Second):
		}
	}
	enabled, e := appdeploy.SetPipelineDisabled(pipelineSnapshot, false)
	if e != nil {
		fail("新应用已接管，流水线启用配置不可读取")
		return
	}
	if _, e = s.jenkins.UpdatePipelineConfigSnapshot(p.Identity.JenkinsJob, pipelineSnapshot, enabled); e != nil {
		fail("资源已迁移，流水线启用状态待核对")
		return
	}
	s.jobs.EndStage(j.ID, stage, true, "", "旧 Deployment 与专属 Ingress 已回收，Jenkins 已恢复发布")
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, "资源名称已迁移："+p.old.Name+" → "+p.NewName+"；新 Pod 使用新名称前缀，数据、配置、镜像与构建历史保留")
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.migrate.result", Namespace: ns, Target: j.Target, JobID: j.ID, Summary: p.NewName, Result: "succeeded"})
}

func (s *Server) applicationMigrationActive(ns, kind, name string) bool {
	if s.jobs == nil {
		return false
	}
	for _, j := range s.jobs.List(10000) {
		if j.Type == "application-migrate" && !j.State.Terminal() && j.Namespace == ns && (j.Target == kind+"/"+name || j.Params["newName"] == name) {
			return true
		}
	}
	return false
}
