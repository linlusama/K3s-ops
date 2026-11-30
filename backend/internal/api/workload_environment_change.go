package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

func environmentDisplay(row environmentVariable) string {
	if row.Source == "secret" || row.Masked {
		return "••••••"
	}
	if row.Source == "configmap" {
		return "ConfigMap " + row.Resource + "/" + row.Key + "：" + row.Value
	}
	if row.Source == "field" || row.Source == "runtime" {
		return "运行时字段 " + row.Key
	}
	return row.Value
}

func (s *Server) planWorkloadEnvironment(ctx context.Context, user, ns, kind, name string, req environmentInput) (environmentPlan, int, error) {
	var plan environmentPlan
	state, code, err := s.readWorkloadEnvironment(ctx, user, ns, kind, name)
	if err != nil {
		return plan, code, err
	}
	if !state.Editable {
		return plan, 403, fmt.Errorf("%s", state.Reason)
	}
	// The full revision moves on any workload touch (status writes, image or
	// probe edits, annotations, Jenkins config saves). Editors that carry the
	// env-scoped revision only block when the environment itself changed;
	// older clients without it keep the strict full-revision behaviour.
	if req.Revision == "" || req.Revision != state.Revision && (req.EnvironmentRevision == "" || req.EnvironmentRevision != state.EnvironmentRevision) {
		return plan, 409, fmt.Errorf("运行配置或来源资源已变化，请重新加载环境变量后核对")
	}
	if state.Job != "" && s.jenkins != nil {
		if err := s.jenkins.Idle(state.Job); err != nil {
			return plan, 409, fmt.Errorf("发布流水线正在运行、排队或暂不可核对，请完成后再修改环境变量")
		}
	}
	if req.Action == "restart" && len(req.Changes) > 0 || req.Action == "save-restart" && len(req.Changes) == 0 {
		return plan, 400, fmt.Errorf("没有待保存的环境变量，或重启请求携带了配置变更")
	}
	plan = environmentPlan{Namespace: ns, Kind: kind, Name: name, Action: req.Action, Managed: state.Managed, Job: state.Job, Replicas: state.Replicas, Differences: []environmentDifference{}, Warnings: []string{}, state: state, template: *state.workload.Template.DeepCopy()}
	if state.Strategy == "Recreate" || state.Replicas == 1 {
		plan.Warnings = append(plan.Warnings, "当前服务使用单实例或重建策略，Pod 重启期间可能短暂不可用。")
	}
	if state.Managed {
		plan.Warnings = append(plan.Warnings, "环境变量会同步到当前发布流水线，后续发布继续使用；本次不构建镜像。")
	}
	rows := map[string]environmentVariable{}
	for _, container := range state.Containers {
		for _, row := range container.Variables {
			rows[container.Name+"/"+row.Name] = row
		}
	}
	previousRefs := map[string]bool{}
	for _, c := range state.workload.Template.Spec.Containers {
		for _, f := range c.EnvFrom {
			if f.ConfigMapRef != nil {
				previousRefs["configmap/"+f.ConfigMapRef.Name+"/*"] = true
			}
			if f.SecretRef != nil {
				previousRefs["secret/"+f.SecretRef.Name+"/*"] = true
			}
		}
		for _, v := range c.Env {
			r := environmentRow(v, false)
			if r.Source == "secret" || r.Source == "configmap" {
				previousRefs[r.Source+"/"+r.Resource+"/"+r.Key] = true
			}
		}
	}
	seen := map[string]bool{}
	generatedEdited := false
	secretName := "ops-env-" + name
	if len(secretName) > 48 {
		secretName = secretName[:48]
	}
	secretName = strings.TrimRight(secretName, "-") + "-" + appdeploy.Hash([]string{state.UID, req.RequestID})[:12]
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: ns, Labels: map[string]string{"app.kubernetes.io/managed-by": "k3s-ops", "k3s-ops.io/environment-owner": state.UID}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: strings.ToUpper(kind[:1]) + kind[1:], Name: name, UID: types.UID(state.UID)}}}, Type: corev1.SecretTypeOpaque, Data: map[string][]byte{}}
	if kind == "statefulset" {
		secret.OwnerReferences[0].Kind = "StatefulSet"
	} else {
		secret.OwnerReferences[0].Kind = "Deployment"
	}
	for _, change := range req.Changes {
		identity := change.Container + "/" + change.Name
		if len(validation.IsEnvVarName(change.Name)) > 0 || len(change.Name) > 253 || seen[identity] || len(change.Value) > 8192 || !utf8.ValidString(change.Value) || strings.ContainsRune(change.Value, 0) {
			return plan, 400, fmt.Errorf("环境变量 %s 名称重复或值无效，单个值最多 8192 字节", change.Name)
		}
		seen[identity] = true
		index := -1
		for i, c := range plan.template.Spec.Containers {
			if c.Name == change.Container {
				index = i
				break
			}
		}
		if index < 0 {
			return plan, 400, fmt.Errorf("容器不存在，请重新加载")
		}
		before, exists := rows[identity]
		if before.Generated {
			if change.Delete {
				return plan, 409, fmt.Errorf("%s 是平台或运行时提供的变量，请编辑它的值或来源", change.Name)
			}
			generatedEdited = true
		}
		if change.Delete && (!exists || before.Inherited) {
			return plan, 400, fmt.Errorf("只能删除服务自身的覆盖项；共享来源请用服务级变量覆盖")
		}
		variable := corev1.EnvVar{Name: change.Name}
		if !change.Delete {
			switch change.Source {
			case "value":
				if environmentSensitiveName.MatchString(change.Name) || environmentSensitiveValue.MatchString(change.Value) {
					return plan, 400, fmt.Errorf("%s 含敏感配置，请选择保密值或 Secret 引用", change.Name)
				}
				variable.Value = change.Value
			case "sensitive":
				if change.Value == "" {
					return plan, 400, fmt.Errorf("请填写 %s 的新保密值", change.Name)
				}
				key := "v-" + appdeploy.Hash(identity)[:20]
				secret.Data[key] = []byte(change.Value)
				variable.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: secretName}, Key: key}}
			case "secret", "configmap":
				if len(validation.IsDNS1123Subdomain(change.Resource)) > 0 || len(validation.IsConfigMapKey(change.Key)) > 0 {
					return plan, 400, fmt.Errorf("%s 的引用资源或键名无效", change.Name)
				}
				old := previousRefs[change.Source+"/"+change.Resource+"/"+change.Key] || previousRefs[change.Source+"/"+change.Resource+"/*"]
				if !old && !s.environmentReferenceAllowed(user, ns, change.Source, change.Resource) {
					return plan, 403, fmt.Errorf("引用资源不在当前业务授权范围内")
				}
				if change.Source == "secret" {
					v, e := s.clientset.CoreV1().Secrets(ns).Get(ctx, change.Resource, metav1.GetOptions{})
					if e != nil || v.Type == corev1.SecretTypeServiceAccountToken {
						return plan, 409, fmt.Errorf("Secret 不可用或不允许用于应用配置")
					}
					if _, ok := v.Data[change.Key]; !ok {
						return plan, 409, fmt.Errorf("Secret 缺少指定键")
					}
					variable.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: change.Resource}, Key: change.Key}}
				} else {
					v, e := s.clientset.CoreV1().ConfigMaps(ns).Get(ctx, change.Resource, metav1.GetOptions{})
					if e != nil {
						return plan, 409, fmt.Errorf("ConfigMap 不可用")
					}
					if _, ok := v.Data[change.Key]; !ok {
						return plan, 409, fmt.Errorf("ConfigMap 缺少指定键")
					}
					variable.ValueFrom = &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: change.Resource}, Key: change.Key}}
				}
			default:
				return plan, 400, fmt.Errorf("不支持的环境变量来源")
			}
		}
		edit := appdeploy.EnvironmentEdit{Container: change.Container, Name: change.Name, Delete: change.Delete, Variable: variable}
		plan.edits = append(plan.edits, edit)
		plan.template.Spec.Containers[index].Env = appdeploy.EditEnvironment(plan.template.Spec.Containers[index].Env, []appdeploy.EnvironmentEdit{edit})
		beforeText, afterText := "未设置", "删除服务覆盖项"
		if exists {
			beforeText = environmentDisplay(before)
			if before.Inherited {
				beforeText = "继承 · " + beforeText
			}
		}
		if !change.Delete {
			afterText = environmentDisplay(environmentRow(variable, false))
		}
		plan.Differences = append(plan.Differences, environmentDifference{Container: change.Container, Name: change.Name, Before: beforeText, After: afterText})
		if change.Name == "SPRING_PROFILES_ACTIVE" {
			plan.Warnings = append(plan.Warnings, "启动 Profile 会改变加载的整套业务配置，请使用项目已提供的 Profile；它不必与 Kubernetes 环境名称相同。")
		}
	}
	if generatedEdited {
		plan.Warnings = append(plan.Warnings, "本次修改包含平台或运行时提供的变量。请核对使用同一连接的其他变量，以及相关端口和探针设置。")
	}
	if err := appdeploy.MirrorInitializationEnvironment(plan.template.Annotations, &plan.template.Spec); err != nil {
		return plan, 409, err
	}
	if req.Action == "save-restart" && reflect.DeepEqual(plan.template.Spec.Containers, state.workload.Template.Spec.Containers) {
		return plan, 400, fmt.Errorf("环境变量没有变化")
	}
	if len(secret.Data) > 0 {
		plan.secret = secret
	}
	if plan.template.Annotations == nil {
		plan.template.Annotations = map[string]string{}
	}
	plan.template.Annotations["k3s-ops.io/environment-change"] = req.RequestID
	if len(plan.edits) > 0 {
		plan.annotations, err = appdeploy.UpdateEnvironmentOverrides(state.workload.Annotations, ns, kind, name, state.UID, plan.edits)
		if err != nil {
			return plan, 409, err
		}
		plan.Warnings = append(plan.Warnings, "变更独立保存在当前名称空间的此应用中；同名应用、其他容器和共享配置保持不变。")
	}
	if state.Managed && len(plan.edits) > 0 {
		if e := s.jenkins.Idle(state.Job); e != nil {
			return plan, 409, fmt.Errorf("发布流水线正在运行或排队，请完成后再修改环境变量")
		}
		spec := appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: state.Business, RuntimeAppliedHash: state.workload.Annotations[appdeploy.RuntimeSettingsAnnotation]}
		nextManifest, e := appdeploy.UpdateManagedEnvironment(state.manifest, spec, plan.edits)
		if e != nil {
			return plan, 409, e
		}
		var manifest map[string]any
		if json.Unmarshal(nextManifest, &manifest) != nil {
			return plan, 409, fmt.Errorf("无法读取发布环境配置")
		}
		metadata, _ := manifest["metadata"].(map[string]any)
		if metadata == nil {
			return plan, 409, fmt.Errorf("发布配置缺少归属信息")
		}
		annotations, _ := metadata["annotations"].(map[string]any)
		if annotations == nil {
			annotations = map[string]any{}
			metadata["annotations"] = annotations
		}
		annotations[appdeploy.EnvironmentOverridesAnnotation] = plan.annotations[appdeploy.EnvironmentOverridesAnnotation]
		nextManifest, e = json.Marshal(manifest)
		if e != nil {
			return plan, 409, e
		}
		plan.next, e = appdeploy.ReplaceManagedManifest(state.rawPipeline, spec, nextManifest)
		if e != nil {
			return plan, 409, fmt.Errorf("无法同步发布模板，请先核对流水线归属")
		}
		plan.next, e = appdeploy.UpgradeManagedEnvironmentPersistence(plan.next, spec)
		if e != nil {
			return plan, 409, e
		}
		// Mark the runtime fully applied only when unrelated saved runtime changes
		// are also present in the live object. Pending resource changes stay pending.
		liveDoc := map[string]any{"metadata": map[string]any{"annotations": state.workload.Annotations}, "spec": map[string]any{"replicas": state.Replicas, "template": plan.template}}
		liveRaw, _ := json.Marshal(liveDoc)
		liveSettings, le := appdeploy.ReadRuntimeSettings(liveRaw)
		desiredSettings, de := appdeploy.ReadRuntimeSettings(nextManifest)
		if le == nil && de == nil && appdeploy.Hash(liveSettings) == appdeploy.Hash(desiredSettings) {
			plan.annotations[appdeploy.RuntimeSettingsAnnotation] = appdeploy.Hash(desiredSettings)
		}
	}
	plan.Fingerprint = appdeploy.Hash([]any{state.EnvironmentRevision, req.Action, req.Changes, req.Reason, req.RequestID})
	writer, err := s.environmentWriteClient(ns)
	if err != nil {
		return plan, 503, err
	}
	if plan.secret != nil {
		if _, err = writer.CoreV1().Secrets(ns).Create(ctx, plan.secret, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}}); err != nil {
			return plan, 409, fmt.Errorf("专属 Secret 写入预检未通过，请核对此环境的写入身份")
		}
	}
	if err = s.patchEnvironment(ctx, state.workload, plan.template, plan.annotations, true); err != nil {
		return plan, 409, fmt.Errorf("运行配置写入预检未通过，或服务状态已变化，请重新加载后核对")
	}
	return plan, 200, nil
}

func (s *Server) handleWorkloadEnvironmentPlan(c *gin.Context) {
	req, ok := bindEnvironmentInput(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	p, code, err := s.planWorkloadEnvironment(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"), req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, p)
}

func (s *Server) handleWorkloadEnvironmentSubmit(c *gin.Context) {
	req, ok := bindEnvironmentInput(c)
	if !ok {
		return
	}
	s.submitWorkloadEnvironment(c, req, nil)
}

func (s *Server) submitWorkloadEnvironment(c *gin.Context, req environmentInput, automation *auth.Principal) {
	if s.deployment == nil || s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	ns, kind, name, user := c.Param("ns"), c.Param("kind"), c.Param("name"), actor(c)
	hash := appdeploy.Hash([]any{ns, kind, name, req.Action, req.Changes, req.Reason, req.Revision})
	if old, exists := s.jobs.Get(req.RequestID); exists {
		if old.Type != "application-environment" || old.Actor != user || old.Params["requestHash"] != hash || automation != nil && (old.Params["tokenId"] != automation.Token.ID || old.Params["actorUserId"] != automation.User.ID) {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	for _, j := range s.jobs.List(10000) {
		if !j.State.Terminal() && j.Namespace == ns && j.Target == kind+"/"+name {
			Fail(c, 409, "此服务已有进行中的变更，请先查看任务结果")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	p, code, err := s.planWorkloadEnvironment(ctx, user, ns, kind, name, req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if req.Fingerprint == "" || req.Fingerprint != p.Fingerprint {
		Fail(c, 409, "配置或变更内容已变化，请重新核对")
		return
	}
	names := []string{}
	for _, v := range p.Differences {
		names = append(names, v.Container+"/"+v.Name)
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "application-environment", Actor: user, ClusterID: s.cfg.ClusterID, Namespace: ns, Target: kind + "/" + name, Reason: req.Reason, Params: map[string]any{"requestHash": hash, "business": p.state.Business, "action": req.Action, "variables": names, "managed": p.Managed, "jenkinsJob": p.Job}, Stages: []jobstore.Stage{{Name: "检查当前配置"}, {Name: "保存发布配置"}, {Name: "更新并重启"}, {Name: "等待实例就绪"}}}
	if automation != nil {
		j.Params["source"], j.Params["actorUserId"], j.Params["tokenId"], j.Params["planId"] = "mcp", automation.User.ID, automation.Token.ID, req.RequestID
		if err = s.recordAutomation(c, "environment.apply", "intent", ns, kind+"/"+name, req.RequestID); err != nil {
			Fail(c, 503, "审计存储不可用，尚未修改环境变量")
			return
		}
	}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "无法保存变更任务，尚未修改配置")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: user, Action: "application.environment." + req.Action, Namespace: ns, Target: j.Target, JobID: j.ID, Summary: fmt.Sprintf("业务=%s；变量变更=%d", p.state.Business, len(names)), Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go s.runWorkloadEnvironment(j, p)
	s.OK(c, gin.H{"jobId": j.ID})
}

func (s *Server) runWorkloadEnvironment(j *jobstore.Job, p environmentPlan) {
	defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, j.ID); s.deployment.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	fail := func(stage, message string, state jobstore.State) {
		s.jobs.EndStage(j.ID, stage, false, state, message)
		s.jobs.SetState(j.ID, state, message)
	}
	allowed := func() bool {
		if p.placement != nil {
			return s.business(j.Namespace, p.Kind, p.Name) == p.state.Business &&
				s.canChangeScheduling(j.Actor, p.state.workload, p.state.Business) &&
				(!p.placement.NeedsAccess || s.auth.Can(j.Actor, "node.write"))
		}
		return s.auth.Can(j.Actor, "config.read") && s.auth.Can(j.Actor, "applications.configure") && s.auth.Can(j.Actor, "pods.restart") && s.business(j.Namespace, p.Kind, p.Name) == p.state.Business && s.deploymentScope(j.Actor, appdeploy.Spec{Namespace: j.Namespace, Business: p.state.Business}, "config.read", "applications.configure", "pods.restart") && !s.reg.NamespaceFrozen(j.Namespace) && s.automationEnvironmentJobAllowed(j, p)
	}
	s.jobs.StartStage(j.ID, "检查当前配置")
	if !allowed() {
		fail("检查当前配置", "权限或环境状态已变化，尚未修改配置", jobstore.StateFailedPreflight)
		return
	}
	w, err := s.environmentWorkload(ctx, j.Namespace, p.Kind, p.Name)
	if err != nil || !sameEnvironmentConfiguration(w, p.state.workload) {
		fail("检查当前配置", "工作负载已变化，请刷新后重试", jobstore.StateFailedPreflight)
		return
	}
	if p.placement != nil {
		current, _, e := s.readWorkloadScheduling(ctx, j.Actor, j.Namespace, p.Kind, p.Name)
		option, placementErr := current.placement(p.placement.Name, p.placement.fallback)
		if e != nil || !current.Editable || placementErr != nil || !reflect.DeepEqual(option, *p.placement) ||
			!sameEnvironmentConfiguration(w, current.state.workload) || current.Job != p.Job ||
			current.state.rawPipeline != p.state.rawPipeline || s.schedulingBusy(current.state, j.ID) != nil {
			fail("检查当前配置", "工作负载、目标节点或发布配置已变化，请重新核对调度；尚未修改配置", jobstore.StateFailedPreflight)
			return
		}
	}
	if j.Params["source"] == "mcp" {
		current, _, err := s.readWorkloadEnvironment(ctx, j.Actor, j.Namespace, p.Kind, p.Name)
		if err != nil || current.Revision != p.state.Revision {
			fail("检查当前配置", "工作负载、配置引用或发布模板已变化，请重新读取并预览", jobstore.StateFailedPreflight)
			return
		}
	}
	writer, err := s.environmentWriteClient(j.Namespace)
	if err != nil {
		fail("检查当前配置", err.Error(), jobstore.StateFailedPreflight)
		return
	}
	if p.Job != "" && s.jenkins != nil {
		if e := s.jenkins.Idle(p.Job); e != nil {
			fail("检查当前配置", "发布任务正在执行或排队，尚未修改配置", jobstore.StateFailedPreflight)
			return
		}
		if p.Action == "resources" && !p.Managed && p.state.rawPipeline != "" {
			raw, exists, e := s.jenkins.Config(p.Job)
			if e != nil || !exists || raw != p.state.rawPipeline {
				fail("检查当前配置", "关联流水线已变化或暂不可核对，请重新核对资源额度；尚未修改运行资源", jobstore.StateFailedPreflight)
				return
			}
		}
	}
	if p.secret != nil {
		_, err = writer.CoreV1().Secrets(j.Namespace).Create(ctx, p.secret, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
		if err != nil {
			fail("检查当前配置", "专属 Secret 预检未通过，尚未修改配置", jobstore.StateFailedPreflight)
			return
		}
	}
	if p.Action == "resources" {
		if _, e := s.resourcePreflight(ctx, p); e != nil {
			fail("检查当前配置", e.Error(), jobstore.StateFailedPreflight)
			return
		}
	}
	if err = s.patchEnvironment(ctx, w, p.template, p.annotations, true); err != nil {
		fail("检查当前配置", "运行配置预检未通过，尚未修改配置", jobstore.StateFailedPreflight)
		return
	}
	dir := filepath.Join(s.cfg.DataDir, "application-environment-backups")
	if os.MkdirAll(dir, 0700) != nil {
		fail("检查当前配置", "无法创建配置备份，尚未修改", jobstore.StateFailedPreflight)
		return
	}
	backup, err := os.OpenFile(filepath.Join(dir, j.ID+".json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		fail("检查当前配置", "无法保存配置备份，尚未修改", jobstore.StateFailedPreflight)
		return
	}
	data, _ := json.Marshal(map[string]any{"uid": w.UID, "namespace": w.Namespace, "kind": w.Kind, "name": w.Name, "template": w.Template, "annotations": w.Annotations, "jenkinsConfig": p.state.rawPipeline})
	_, err = backup.Write(data)
	if err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err != nil || closeErr != nil {
		fail("检查当前配置", "配置备份未完成，尚未修改", jobstore.StateFailedPreflight)
		return
	}
	s.jobs.EndStage(j.ID, "检查当前配置", true, "", "配置与备份已核对")
	s.jobs.StartStage(j.ID, "保存发布配置")
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "")
	if !allowed() {
		fail("保存发布配置", "权限或环境状态已变化，尚未修改", jobstore.StateFailedPreflight)
		return
	}
	var savedPipeline string
	if p.next != "" {
		if savedPipeline, err = s.jenkins.UpdatePipelineConfigSnapshot(p.Job, p.state.rawPipeline, p.next); err != nil {
			fail("保存发布配置", "发布流水线已变化或保存失败，尚未更新运行资源", jobstore.StateFailedExecute)
			return
		}
	}
	s.jobs.EndStage(j.ID, "保存发布配置", true, "", "已保留当前镜像与副本数，未触发构建")
	s.jobs.StartStage(j.ID, "更新并重启")
	restorePipeline := func() {
		if savedPipeline != "" {
			_ = s.jenkins.UpdatePipelineConfig(p.Job, savedPipeline, p.state.rawPipeline)
		}
	}
	if !allowed() {
		restorePipeline()
		fail("更新并重启", "权限或环境状态已变化，尚未更新运行资源", jobstore.StatePartial)
		return
	}
	if p.secret != nil {
		created, createErr := writer.CoreV1().Secrets(j.Namespace).Create(ctx, p.secret, metav1.CreateOptions{})
		if createErr != nil {
			restorePipeline()
			fail("更新并重启", "无法保存专属 Secret，尚未更新运行资源", jobstore.StatePartial)
			return
		}
		p.secret.UID = created.UID
	}
	if err = s.patchEnvironment(ctx, w, p.template, p.annotations, false); err != nil {
		restorePipeline()
		// Keep the workload-owned Secret on a conflicting update. The writer has
		// no delete privilege; it will be collected with its owner when removed.
		fail("更新并重启", "运行资源已变化或更新失败；请刷新配置并核对任务与备份", jobstore.StatePartial)
		return
	}
	if p.placement != nil {
		actual, readErr := s.environmentWorkload(ctx, p.Namespace, p.Kind, p.Name)
		if readErr != nil || actual.UID != w.UID || !schedulingTemplateMatches(p.template, actual.Template) {
			fail("更新并重启", "调度更新已提交，读回的运行配置未匹配预览，请刷新核对", jobstore.StatePartial)
			return
		}
	} else if p.Action != "resources" {
		actual, readErr := s.environmentWorkload(ctx, p.Namespace, p.Kind, p.Name)
		if readErr != nil || actual.UID != p.state.UID || !reflect.DeepEqual(actual.Template.Spec.Containers, p.template.Spec.Containers) || p.annotations != nil && actual.Annotations[appdeploy.EnvironmentOverridesAnnotation] != p.annotations[appdeploy.EnvironmentOverridesAnnotation] {
			fail("更新并重启", "更新请求已发送，但重新读取的环境变量与保存内容不一致；请刷新后核对，尚未确认生效", jobstore.StatePartial)
			return
		}
	}
	appliedText, successText, completedAction := "新 Pod 将使用更新后的环境变量", "环境变量已生效，Pod 已重启并全部就绪", "application.environment.completed"
	switch p.Action {
	case "resources":
		appliedText, successText = "新 Pod 将使用更新后的 CPU / 内存额度", "资源额度已生效，Pod 已滚动更新并全部就绪"
	case "scheduling":
		appliedText, completedAction = "调度规则已保存", "application.scheduling.completed"
		successText = "调度已更新，Pod 已滚动更新并全部就绪"
		if p.Replicas == 0 {
			successText = "调度规则已保存，恢复运行时生效"
		} else if p.placement.Name != "" && !p.placement.fallback {
			successText = "所有新 Pod 已在 " + p.placement.Name + " 就绪"
		}
	}
	s.jobs.EndStage(j.ID, "更新并重启", true, "", appliedText)
	s.jobs.StartStage(j.ID, "等待实例就绪")
	s.jobs.SetState(j.ID, jobstore.StateVerifying, "正在等待新实例就绪")
	err = s.waitEnvironmentRollout(ctx, p)
	if errors.Is(err, errEnvironmentWaitStopped) {
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	if current, exists := s.jobs.Get(j.ID); !exists || current.State.Terminal() {
		return
	}
	if err != nil {
		fail("等待实例就绪", err.Error(), jobstore.StateFailedVerify)
		return
	}
	s.jobs.EndStage(j.ID, "等待实例就绪", true, "", successText)
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, successText)
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: completedAction, Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Result: "succeeded", Summary: successText})
}

func (s *Server) waitEnvironmentRollout(ctx context.Context, p environmentPlan) error {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if s.jobs != nil {
			if j, exists := s.jobs.Get(p.template.Annotations["k3s-ops.io/environment-change"]); exists && j.State == jobstore.StateCancelled {
				return errEnvironmentWaitStopped
			}
		}
		var template corev1.PodTemplateSpec
		var selector *metav1.LabelSelector
		var uid string
		var generation, observed int64
		var replicas, updated, ready, available int32
		var completed bool
		if p.Kind == "deployment" {
			d, err := s.clientset.AppsV1().Deployments(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
			if err == nil {
				template, uid, generation, observed = d.Spec.Template, string(d.UID), d.Generation, d.Status.ObservedGeneration
				selector = d.Spec.Selector
				replicas, updated, ready, available = d.Status.Replicas, d.Status.UpdatedReplicas, d.Status.ReadyReplicas, d.Status.AvailableReplicas
				completed = observed >= generation && replicas == p.Replicas && updated == p.Replicas && ready == p.Replicas && available == p.Replicas
			}
		} else {
			d, err := s.clientset.AppsV1().StatefulSets(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
			if err == nil {
				template, uid, generation, observed = d.Spec.Template, string(d.UID), d.Generation, d.Status.ObservedGeneration
				selector = d.Spec.Selector
				completed = observed >= generation && d.Status.UpdatedReplicas == p.Replicas && d.Status.ReadyReplicas == p.Replicas && d.Status.Replicas == p.Replicas && d.Status.CurrentRevision == d.Status.UpdateRevision
			}
		}
		if uid != "" {
			if uid != p.state.UID || template.Annotations["k3s-ops.io/environment-change"] != p.template.Annotations["k3s-ops.io/environment-change"] || !reflect.DeepEqual(template.Spec.Containers, p.template.Spec.Containers) || p.placement != nil && !schedulingTemplateMatches(p.template, template) {
				return fmt.Errorf("后续操作已改变服务配置，请核对当前运行状态")
			}
			if !completed && p.Replicas > 0 && observed >= generation {
				if err := s.environmentImagePullFailure(ctx, p.Namespace, selector, template.Annotations["k3s-ops.io/environment-change"]); err != nil {
					return fmt.Errorf("配置已保存，%w。可以修正后重试或重新发布", err)
				}
			}
			if completed {
				if p.placement == nil || p.placement.Name == "" || p.placement.fallback || p.Replicas == 0 {
					return nil
				}
				// Controller readiness alone cannot prove the requested placement.
				detail, err := s.freshWorkloadDetail(ctx, p.Namespace, p.Kind, p.Name)
				if err == nil && detail.UID == uid && detail.Ready == p.Replicas {
					count := int32(0)
					for _, pod := range detail.Pods {
						if !pod.Deleting && pod.Node == p.placement.Name && pod.Phase == string(corev1.PodRunning) {
							count++
						}
					}
					if count == p.Replicas {
						return nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("配置已保存，但新实例未在等待时间内全部就绪，请查看运行状态与日志；原配置已备份")
		case <-ticker.C:
		}
	}
}

func schedulingTemplateMatches(want, actual corev1.PodTemplateSpec) bool {
	return want.Annotations[appdeploy.PreferredHostnameAnnotation] == actual.Annotations[appdeploy.PreferredHostnameAnnotation] &&
		maps.Equal(want.Spec.NodeSelector, actual.Spec.NodeSelector) &&
		equality.Semantic.DeepEqual(want.Spec.Tolerations, actual.Spec.Tolerations) &&
		equality.Semantic.DeepEqual(want.Spec.Affinity, actual.Spec.Affinity)
}
