package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/releases"
)

type automationRuntime struct {
	mu       sync.Mutex
	path     string
	plans    map[string]automationPlan
	requests map[string][]time.Time
}
type automationPlan struct {
	ID              string                     `json:"id"`
	OwnerID         string                     `json:"ownerId"`
	TokenID         string                     `json:"tokenId"`
	Username        string                     `json:"username"`
	Target          automationTarget           `json:"target"`
	Before          automationApp              `json:"before"`
	Job             string                     `json:"job"`
	PipelineHash    string                     `json:"pipelineHash"`
	Branch          string                     `json:"branch"`
	Commit          string                     `json:"commit"`
	Image           string                     `json:"image"`
	Container       string                     `json:"container,omitempty"`
	Action          string                     `json:"action"`
	Reason          string                     `json:"reason"`
	CreatedAt       time.Time                  `json:"createdAt"`
	ExpiresAt       time.Time                  `json:"expiresAt"`
	RequestID       string                     `json:"requestId,omitempty"`
	SubmittedAt     *time.Time                 `json:"submittedAt,omitempty"`
	GateSecretHash  string                     `json:"gateSecretHash,omitempty"`
	GateGrantedAt   *time.Time                 `json:"gateGrantedAt,omitempty"`
	GateBuildNumber int64                      `json:"gateBuildNumber,omitempty"`
	Environment     *automationEnvironmentPlan `json:"environment,omitempty"`
}

func (p automationPlan) public() gin.H {
	out := gin.H{"id": p.ID, "target": p.Target, "before": p.Before, "job": p.Job, "branch": p.Branch, "commit": p.Commit, "image": p.Image, "action": p.Action, "reason": p.Reason, "createdAt": p.CreatedAt, "expiresAt": p.ExpiresAt, "requestId": p.RequestID, "submittedAt": p.SubmittedAt, "deploymentGateRequired": p.Container == ""}
	if p.Container != "" {
		out["releaseMethod"] = "kubernetes-image"
		out["container"] = p.Container
	}
	return out
}
func randomAutomation() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic("系统随机数不可用")
	}
	return hex.EncodeToString(b)
}
func automationSecretHash(value string) string {
	h := sha256.Sum256([]byte(value))
	return hex.EncodeToString(h[:])
}
func (s *Server) StartAutomation() error {
	path := filepath.Join(s.cfg.DataDir, "automation", "plans.json")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	a := &automationRuntime{path: path, plans: map[string]automationPlan{}, requests: map[string][]time.Time{}}
	if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("自动化任务存储必须是普通文件")
	}
	if b, e := os.ReadFile(path); e == nil {
		if json.Unmarshal(b, &a.plans) != nil || a.plans == nil {
			return fmt.Errorf("自动化任务存储格式无效")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	s.automation = a
	return a.saveLocked()
}
func (a *automationRuntime) saveLocked() error {
	b, e := json.Marshal(a.plans)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(a.path), ".plans-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), a.path)
	}
	return e
}
func (s *Server) automationRateLimit(p auth.Principal) bool {
	if s.automation == nil {
		return true
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	times := a.requests[p.Token.ID]
	i := 0
	for i < len(times) && now.Sub(times[i]) > time.Minute {
		i++
	}
	times = times[i:]
	if len(times) >= 90 {
		a.requests[p.Token.ID] = times
		return false
	}
	a.requests[p.Token.ID] = append(times, now)
	return true
}
func (s *Server) automationPipeline(t automationTarget) (string, appdeploy.PublishSettings, string, error) {
	var settings appdeploy.PublishSettings
	if s.cat == nil || !s.jenkins.Enabled() {
		return "", settings, "", fmt.Errorf("应用台账或 Jenkins 未就绪")
	}
	if t.Kind != "deployment" {
		return "", settings, "", fmt.Errorf("首版 MCP 自动发布仅开放业务 Deployment")
	}
	entry := s.cat.Lookup(t.Namespace, t.Kind, t.Name)
	job := normalizeJobPath(entry.JenkinsJob)
	if job == "" {
		return "", settings, "", fmt.Errorf("应用未绑定发布流水线")
	}
	linked := s.linkedTargets(job)
	if len(linked) != 1 || linked[0].Namespace != t.Namespace || linked[0].Name != t.Name {
		return "", settings, "", fmt.Errorf("发布流水线没有唯一绑定此应用")
	}
	raw, exists, e := s.jenkins.Config(job)
	if e != nil || !exists {
		return "", settings, "", fmt.Errorf("无法读取应用发布配置")
	}
	spec := appdeploy.Spec{Namespace: t.Namespace, Kind: t.Kind, Name: t.Name, Business: s.business(t.Namespace, t.Kind, t.Name)}
	if !appdeploy.HasAutomationGate(raw, spec) {
		return "", settings, "", fmt.Errorf("此流水线尚未完成 MCP 固定目标与部署门禁适配，请由管理员升级")
	}
	settings, e = appdeploy.ReadPublishSettings(raw, spec)
	if e != nil {
		return "", settings, "", fmt.Errorf("无法验证托管发布配置")
	}
	script, e := appdeploy.PipelineScript(raw)
	if e != nil {
		return "", settings, "", e
	}
	return job, settings, hashJSON(script), nil
}
func (s *Server) handleAutomationReleaseOptions(c *gin.Context) {
	t := s.autoTarget(c)
	if !s.authorizeAutomationTarget(c, t) {
		return
	}
	job, settings, _, e := s.automationPipeline(t)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	useImageRelease := e != nil
	if e == nil {
		if app, err := s.readAutomationApp(ctx, t, true); err == nil {
			useImageRelease = app.Desired == 0 || len(app.Images) != 1
		}
	}
	canPublish := s.automationActionAllowed(c, t, "jenkins.trigger") && s.reg != nil && !s.reg.NamespaceFrozen(t.Namespace)
	if useImageRelease {
		image, imageErr := s.imageReleaseTarget(ctx, t)
		if imageErr != nil {
			s.OK(c, gin.H{"target": t, "supported": false, "reason": imageErr.Error()})
			return
		}
		s.OK(c, gin.H{"target": t, "supported": true, "job": image.job, "source": "image", "defaultAction": "DEPLOY_EXISTING_IMAGE",
			"releaseMethod": "kubernetes-image", "container": image.container, "imageRepository": imageRepository(image.workload.Template.Spec.Containers[image.index].Image),
			"acceptsImageTag": true, "requiresCommit": false, "canPublish": canPublish})
		return
	}
	s.OK(c, gin.H{"target": t, "supported": true, "job": job, "source": settings.Source, "branch": settings.GitBranch, "requiresCommit": settings.Source == "git", "defaultAction": settings.Action, "canPublish": canPublish, "deploymentGateRequired": true, "acceptsImageTag": s.harbor.Enabled()})
}

type automationPlanInput struct {
	Target automationTarget `json:"target"`
	Branch string           `json:"branch"`
	Commit string           `json:"commit"`
	Image  string           `json:"image"`
	Reason string           `json:"reason"`
}

var automationCommitRE = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
var automationBranchRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

func validAutomationBranch(v string) bool {
	return automationBranchRE.MatchString(v) && !strings.Contains(v, "..") && !strings.Contains(v, "//") && !strings.HasSuffix(v, "/") && !strings.HasSuffix(v, ".") && !strings.HasSuffix(v, ".lock")
}
func (s *Server) handleAutomationReleasePlan(c *gin.Context) {
	if s.automation == nil {
		automationFail(c, 503, "AUTOMATION_UNAVAILABLE", "自动化任务存储未初始化")
		return
	}
	var input automationPlanInput
	if !decodeAutomation(c, &input) || !s.authorizeAutomationTarget(c, input.Target, "jenkins.trigger") {
		return
	}
	if len(strings.TrimSpace(input.Reason)) < 2 || len(input.Reason) > 1000 {
		automationFail(c, 400, "INVALID_INPUT", "请填写 2–1000 字符的发布原因")
		return
	}
	if s.reg == nil || s.reg.NamespaceFrozen(input.Target.Namespace) {
		automationFail(c, 409, "ENVIRONMENT_FROZEN", "目标环境不可用或已冻结")
		return
	}
	u, e := url.Parse(s.cfg.MCPPublicURL)
	if e != nil || (u.Scheme != "https" && !(u.Scheme == "http" && s.cfg.MCPAllowHTTP)) || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		automationFail(c, 503, "AUTOMATION_UNAVAILABLE", "尚未配置有效的自动化入口")
		return
	}
	job, settings, fingerprint, pipelineErr := s.automationPipeline(input.Target)
	if input.Image != "" {
		if len(input.Image) >= 500 || !validAutomationImage(input.Image) && !automationTaggedImageRE.MatchString(input.Image) {
			automationFail(c, 400, "INVALID_IMAGE", "请提供包含标签或 sha256 摘要的完整 Harbor 镜像地址")
			return
		}
		// The same image repository constraint is enforced by the fixed pipeline.
		if input.Branch != "" || input.Commit != "" {
			automationFail(c, 400, "INVALID_INPUT", "已有镜像发布不接受源码分支或提交")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	before, e := s.readAutomationApp(ctx, input.Target, true)
	if e != nil {
		automationFail(c, 409, "APPLICATION_UNAVAILABLE", "无法读取目标应用当前状态")
		return
	}
	container := ""
	if pipelineErr != nil || before.Desired == 0 || len(before.Images) != 1 {
		target, err := s.imageReleaseTarget(ctx, input.Target)
		if err != nil {
			automationFail(c, 409, "PIPELINE_NOT_READY", err.Error())
			return
		}
		if input.Image == "" {
			automationFail(c, 400, "IMAGE_REQUIRED", "此应用使用固定镜像发布，请提供应用仓库中包含标签或 sha256 摘要的镜像地址")
			return
		}
		if target.workload.UID != before.UID || hashJSON(target.workload.Template) != before.TemplateHash || target.workload.Replicas != before.Desired {
			automationFail(c, 409, "PLAN_STALE", "应用已变化，请重新生成发布计划")
			return
		}
		if input.Image, err = s.resolveAutomationImage(target.repository, input.Image); err != nil {
			automationFail(c, 400, "INVALID_IMAGE", err.Error())
			return
		}
		if err = target.patch(ctx, input.Image, true); err != nil {
			automationFail(c, 409, "IMAGE_PREFLIGHT_REJECTED", "Kubernetes 镜像变更预检失败，请核对应用状态和命名空间写入权限")
			return
		}
		job, fingerprint, container = target.job, target.identity(), target.container
	} else if input.Image == "" {
		if settings.Source != "git" {
			automationFail(c, 400, "IMAGE_REQUIRED", "此应用需要提供明确的镜像版本")
			return
		}
		if !validAutomationBranch(input.Branch) || !automationCommitRE.MatchString(input.Commit) {
			automationFail(c, 400, "COMMIT_REQUIRED", "源码发布需要分支和完整提交 SHA；本机可先使用 git rev-parse 核对")
			return
		}
	} else {
		candidate := imageRepository(input.Image)
		if !slices.ContainsFunc(before.Images, func(image string) bool { return imageRepository(image) == candidate }) {
			automationFail(c, 400, "INVALID_IMAGE", "镜像仓库必须与当前应用一致")
			return
		}
		if !validAutomationImage(input.Image) {
			if !s.harbor.Enabled() {
				automationFail(c, 400, "INVALID_IMAGE", "Harbor 标签核对未配置，请提供镜像摘要")
				return
			}
			repo, _, _ := s.imageRepo(before.Images[0])
			if input.Image, e = s.resolveAutomationImage(repo, input.Image); e != nil {
				automationFail(c, 400, "INVALID_IMAGE", e.Error())
				return
			}
		}
	}
	p := principal(c)
	plan := automationPlan{ID: "plan_" + randomAutomation()[:24], OwnerID: p.User.ID, TokenID: p.Token.ID, Username: p.User.Username, Target: input.Target, Before: before, Job: job, PipelineHash: fingerprint, Branch: input.Branch, Commit: input.Commit, Image: input.Image, Container: container, Reason: strings.TrimSpace(input.Reason), CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(5 * time.Minute), Action: "BUILD_AND_DEPLOY"}
	if input.Image != "" {
		plan.Action = "DEPLOY_EXISTING_IMAGE"
	}
	if e = s.recordAutomation(c, "release.plan", "intent", plan.Target.Namespace, plan.Target.Name, plan.ID); e != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "审计存储不可用，未创建发布计划")
		return
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.plans) > 20000 {
		automationFail(c, 503, "PLAN_STORE_FULL", "自动化计划存储需要维护")
		return
	}
	a.plans[plan.ID] = plan
	if e = a.saveLocked(); e != nil {
		delete(a.plans, plan.ID)
		automationFail(c, 503, "TASK_STORE_UNAVAILABLE", "发布计划未保存")
		return
	}
	s.OK(c, plan.public())
}
func validAutomationImage(v string) bool {
	return len(v) < 500 && regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]+@sha256:[a-f0-9]{64}$`).MatchString(v)
}

func (s *Server) checkAutomationPlan(c *gin.Context, plan automationPlan) (automationApp, error) {
	p, e := s.auth.RevalidatePersonal(plan.TokenID, plan.OwnerID)
	applicationType, typeError := s.freshApplicationType(c.Request.Context(), plan.Target.Namespace, plan.Target.Kind, plan.Target.Name)
	if e != nil || typeError != nil || !p.AllowsAction("jenkins.trigger", plan.Target.ClusterID, plan.Target.Namespace, s.business(plan.Target.Namespace, plan.Target.Kind, plan.Target.Name), plan.Target.Kind, plan.Target.Name, applicationType) {
		return automationApp{}, fmt.Errorf("发布权限、账号或 Token 已失效")
	}
	if s.reg == nil || s.reg.NamespaceFrozen(plan.Target.Namespace) {
		return automationApp{}, fmt.Errorf("环境已冻结")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	current, e := s.readAutomationApp(ctx, plan.Target, true)
	if e != nil {
		return current, fmt.Errorf("目标应用不可读")
	}
	if current.UID != plan.Before.UID || current.TemplateHash != plan.Before.TemplateHash || current.Desired != plan.Before.Desired {
		return current, fmt.Errorf("应用身份、配置或副本数已变化，请重新生成计划")
	}
	if plan.Container != "" {
		target, err := s.imageReleaseTarget(ctx, plan.Target)
		if err != nil || !target.matches(plan) {
			return current, fmt.Errorf("应用主容器、镜像仓库或发布关联已变化")
		}
		if _, err := s.resolveAutomationImage(target.repository, plan.Image); err != nil {
			return current, err
		}
		return current, nil
	}
	job, _, fingerprint, e := s.automationPipeline(plan.Target)
	if e != nil || job != plan.Job || fingerprint != plan.PipelineHash {
		return current, fmt.Errorf("发布流水线已变化或不再满足固定目标约束")
	}
	return current, nil
}
func (s *Server) handleAutomationReleaseExecute(c *gin.Context) {
	if s.automation == nil || s.releases == nil {
		automationFail(c, 503, "AUTOMATION_UNAVAILABLE", "自动化发布未初始化")
		return
	}
	var input struct {
		PlanID    string `json:"planId"`
		RequestID string `json:"requestId"`
	}
	if !decodeAutomation(c, &input) {
		return
	}
	if !requestIDRE.MatchString(input.RequestID) {
		automationFail(c, 400, "INVALID_INPUT", "请求编号必须为 12–100 位字母、数字、横线或下划线")
		return
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	plan, ok := a.plans[input.PlanID]
	p := principal(c)
	if !ok || plan.Environment != nil || plan.OwnerID != p.User.ID || plan.TokenID != p.Token.ID {
		automationFail(c, 404, "PLAN_NOT_FOUND", "发布计划不存在或不属于当前 Token")
		return
	}
	if !s.authorizeAutomationTarget(c, plan.Target, "jenkins.trigger") {
		return
	}
	if plan.RequestID != "" {
		if plan.RequestID != input.RequestID {
			automationFail(c, 409, "PLAN_ALREADY_SUBMITTED", "该计划已使用其他请求编号提交")
			return
		}
		if record, exists := s.releases.Get(plan.RequestID); exists {
			s.OK(c, record)
			return
		}
		automationFail(c, 409, "REQUEST_RECONCILIATION_REQUIRED", "请求状态待核对，请勿重复发布")
		return
	}
	if !time.Now().Before(plan.ExpiresAt) {
		automationFail(c, 409, "PLAN_EXPIRED", "发布计划已过期，请重新生成")
		return
	}
	if current, exists := s.releases.Get(input.RequestID); exists {
		automationFail(c, 409, "REQUEST_CONFLICT", "请求编号已被使用："+current.ID)
		return
	}
	if _, e := s.checkAutomationPlan(c, plan); e != nil {
		automationFail(c, 409, "PLAN_STALE", e.Error())
		return
	}
	if e := s.jenkins.Idle(plan.Job); e != nil {
		automationFail(c, 409, "APPLICATION_BUSY", "当前流水线有其他发布，请等待完成")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	before, err := s.deploymentContainerSnapshot(ctx, plan.Target.Namespace, plan.Target.Name, true, plan.Container)
	cancel()
	if err != nil || before.UID != plan.Before.UID || before.Replicas != plan.Before.Desired {
		automationFail(c, 409, "PLAN_STALE", "无法保存应用运行版本，请重新生成计划")
		return
	}
	permit := ""
	if plan.Container == "" {
		permit = randomAutomation()
		plan.GateSecretHash = automationSecretHash(permit)
	}
	plan.RequestID = input.RequestID
	now := time.Now().UTC()
	plan.SubmittedAt = &now
	if e := s.recordAutomation(c, "release.execute", "intent", plan.Target.Namespace, plan.Target.Name, plan.ID); e != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "审计不可用，未提交发布")
		return
	}
	previous := a.plans[plan.ID]
	a.plans[plan.ID] = plan
	if e := a.saveLocked(); e != nil {
		a.plans[plan.ID] = previous
		automationFail(c, 503, "TASK_STORE_UNAVAILABLE", "任务未持久化，未触发 Jenkins")
		return
	}
	r := releases.Record{ID: input.RequestID, Fingerprint: hashJSON(plan.public()), App: plan.Target.Name, Job: plan.Job, ExecutionJob: plan.Job, Namespace: plan.Target.Namespace, Mode: "deploy", Actor: p.User.Username, ActorUserID: p.User.ID, TokenID: p.Token.ID, Source: "mcp", PlanID: plan.ID, Commit: plan.Commit, Reason: plan.Reason, CreatedAt: now, Before: []releases.Target{before}, After: []releases.Target{}, Status: releases.Status{Job: plan.Job, Phase: "queued", Detail: "MCP 发布已提交，部署前会再次复查个人权限"}}
	if plan.Container != "" {
		r.ExecutionJob = ""
		r.WorkloadImage = plan.Image
		_, r.TargetDigest, _ = strings.Cut(plan.Image, "@")
		r.Status.Phase = "verifying"
		r.Status.Detail = "正在提交目标镜像并核对副本就绪状态"
	}
	_, created, e := s.releases.Begin(r)
	if e != nil || !created {
		a.plans[plan.ID] = previous
		if saveErr := a.saveLocked(); saveErr != nil {
			a.plans[plan.ID] = plan
		}
		automationFail(c, 409, "REQUEST_NOT_DISPATCHED", "任务未提交，请核对现有应用任务")
		return
	}
	if plan.Container != "" {
		s.submitAutomationImageRelease(c, plan, r)
		return
	}
	params := map[string]string{"ACTION": plan.Action, "RELEASE_ID": r.ID, "CREATE_ONLY": "false", "CHECK_ONLY": "false", "REPLICAS": fmt.Sprint(plan.Before.Desired), "IMAGE_REFERENCE": plan.Image, "GIT_BRANCH": plan.Branch, "EXPECTED_COMMIT_SHA": plan.Commit, "OPS_MCP_PLAN_ID": plan.ID, "OPS_MCP_GATE_TOKEN": permit, "OPS_MCP_GATE_URL": strings.TrimRight(s.cfg.MCPPublicURL, "/") + "/api/v1/automation/deployment-gate"}
	// The user PAT never crosses this boundary. Only a single task-bound
	// random deployment permit is passed as a Jenkins password parameter.
	s.dispatchRelease(c, r, params)
}
func (s *Server) handleAutomationTask(c *gin.Context) {
	if s.handleAutomationEnvironmentTask(c) {
		return
	}
	if s.releases == nil {
		automationFail(c, 503, "TASK_STORE_UNAVAILABLE", "发布历史不可用")
		return
	}
	r, ok := s.releases.Get(c.Param("id"))
	p := principal(c)
	if !ok || r.Source != "mcp" || r.ActorUserID != p.User.ID && !p.User.HasRole(auth.RoleAdmin) {
		automationFail(c, 404, "TASK_NOT_FOUND", "任务不存在或未授权")
		return
	}
	t := automationTarget{s.cfg.ClusterID, r.Namespace, "deployment", r.App}
	if !s.authorizeAutomationTarget(c, t, "jenkins.read") {
		return
	}
	if !p.Can("jenkins.read") {
		automationFail(c, 403, "INSUFFICIENT_SCOPE", "发布记录读取未授权")
		return
	}
	s.OK(c, r)
}
func (s *Server) handleAutomationDeploymentGate(c *gin.Context) {
	if s.automation == nil {
		automationFail(c, 503, "AUTOMATION_UNAVAILABLE", "自动化门禁不可用")
		return
	}
	var input struct {
		PlanID      string `json:"planId"`
		Permit      string `json:"permit"`
		BuildNumber int64  `json:"buildNumber"`
		Commit      string `json:"commit"`
		Image       string `json:"image"`
	}
	if !decodeAutomation(c, &input) {
		return
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	plan, ok := a.plans[input.PlanID]
	if !ok || plan.Environment != nil || plan.Container != "" || plan.RequestID == "" || len(input.Permit) != 64 || subtle.ConstantTimeCompare([]byte(plan.GateSecretHash), []byte(automationSecretHash(input.Permit))) != 1 || plan.SubmittedAt == nil || time.Since(*plan.SubmittedAt) > 90*time.Minute || input.BuildNumber <= 0 {
		automationFail(c, 403, "DEPLOYMENT_PERMIT_INVALID", "本次部署许可无效或已过期")
		return
	}
	if plan.Commit != input.Commit {
		automationFail(c, 409, "COMMIT_MISMATCH", "构建提交与已授权计划不一致")
		return
	}
	if plan.Image != "" && plan.Image != input.Image {
		automationFail(c, 409, "IMAGE_MISMATCH", "部署镜像与已授权计划不一致")
		return
	}
	if plan.GateGrantedAt != nil && (plan.GateBuildNumber != input.BuildNumber || time.Since(*plan.GateGrantedAt) > 30*time.Second) {
		automationFail(c, 409, "DEPLOYMENT_PERMIT_CONSUMED", "本次许可已使用，不能重复部署")
		return
	}
	if _, e := s.checkAutomationPlan(c, plan); e != nil {
		automationFail(c, 403, "EXECUTION_AUTHORIZATION_WITHDRAWN", e.Error())
		return
	}
	if s.audit == nil || s.audit.RecordRequired(audit.Entry{Actor: plan.Username, ActorUserID: plan.OwnerID, TokenID: plan.TokenID, Source: "mcp", Action: "release.deploy-gate", Target: plan.Target.Name, Namespace: plan.Target.Namespace, PlanID: plan.ID, JobID: plan.RequestID, Result: "allowed"}) != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "授权审计无法持久化，停止部署")
		return
	}
	if plan.GateGrantedAt == nil {
		now := time.Now().UTC()
		plan.GateGrantedAt = &now
		plan.GateBuildNumber = input.BuildNumber
		old := a.plans[plan.ID]
		a.plans[plan.ID] = plan
		if e := a.saveLocked(); e != nil {
			a.plans[plan.ID] = old
			automationFail(c, 503, "TASK_STORE_UNAVAILABLE", "部署许可未保存")
			return
		}
	}
	c.Header("Cache-Control", "no-store")
	s.OK(c, gin.H{"allowed": true, "requestId": plan.RequestID, "validForSeconds": 30})
}
