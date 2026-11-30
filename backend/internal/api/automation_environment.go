package api

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
)

// A plan stores only ordinary values or references. Secret plaintext is never an
// MCP input; sensitive configuration must reference an existing namespaced Secret.
type automationEnvironmentChange struct {
	Container string `json:"container"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Value     string `json:"value,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Key       string `json:"key,omitempty"`
}
type automationEnvironmentInput struct {
	Target   automationTarget              `json:"target"`
	Revision string                        `json:"revision"`
	Changes  []automationEnvironmentChange `json:"changes"`
	Reason   string                        `json:"reason"`
}
type automationEnvironmentPlan struct {
	Input       environmentInput        `json:"input"`
	Differences []environmentDifference `json:"differences"`
	Warnings    []string                `json:"warnings"`
}

var automationEnvironmentActions = []string{"config.read", "applications.configure", "pods.restart"}
var automationEnvironmentSecretName = regexp.MustCompile(`(?i)password|passwd|pwd|secret|token|credential|access.?key|api.?key|private.?key|authentication|authorization|cookie`)

func (s *Server) automationEnvironmentEditable(c *gin.Context, t automationTarget) bool {
	for _, a := range automationEnvironmentActions {
		if !s.automationActionAllowed(c, t, a) {
			return false
		}
	}
	return true
}

func (s *Server) handleAutomationEnvironment(c *gin.Context) {
	t := s.autoTarget(c)
	if !s.authorizeAutomationTarget(c, t, "config.read") {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	state, code, err := s.readWorkloadEnvironment(ctx, actor(c), t.Namespace, t.Kind, t.Name)
	if err != nil {
		automationFail(c, code, "ENVIRONMENT_UNAVAILABLE", err.Error())
		return
	}
	if !s.automationEnvironmentEditable(c, t) {
		state.Editable, state.Reason = false, "当前 Token 仅允许查询；修改还需 config.read、applications.configure、pods.restart 的共同授权"
	}
	for i := range state.Containers {
		for k := range state.Containers[i].Variables {
			row := &state.Containers[i].Variables[k]
			if automationEnvironmentSecretName.MatchString(row.Name) {
				row.Masked, row.Value = true, ""
			} else {
				row.Value = redactAutomationString(row.Value)
			}
		}
	}
	if state.ActiveChange != nil {
		state.ActiveChange.CanStopWaiting = state.Editable && state.ActiveChange.CanStopWaiting
	}
	s.OK(c, gin.H{"environment": state, "target": t, "sampledAt": time.Now().UTC(), "valueBoundary": "所属工作负载的声明配置，非容器进程 printenv；Secret 只返回来源，不返回值。新增或修改会持久化到所属 Deployment/StatefulSet 并滚动更新。"})
}

func (s *Server) handleAutomationEnvironmentPlan(c *gin.Context) {
	if s.automation == nil {
		automationFail(c, 503, "AUTOMATION_UNAVAILABLE", "自动化计划存储不可用")
		return
	}
	var input automationEnvironmentInput
	if !decodeAutomation(c, &input) || !s.authorizeAutomationTarget(c, input.Target, automationEnvironmentActions...) {
		return
	}
	if len(input.Changes) == 0 || len(input.Changes) > 128 || len(strings.TrimSpace(input.Reason)) < 2 || len(input.Reason) > 1000 {
		automationFail(c, 400, "INVALID_INPUT", "填写 1–128 项变更及 2–1000 字节原因")
		return
	}
	id := "env_" + randomAutomation()[:32]
	req := environmentInput{Revision: input.Revision, Action: "save-restart", Reason: redactAutomationString(strings.TrimSpace(input.Reason)), RequestID: id}
	for _, ch := range input.Changes {
		if ch.Source != "value" && ch.Source != "configmap" && ch.Source != "secret" || ch.Source != "value" && ch.Value != "" || ch.Source == "value" && (ch.Resource != "" || ch.Key != "") {
			automationFail(c, 400, "INVALID_INPUT", "仅支持普通值、ConfigMap 或 Secret 引用；MCP 不接受保密值明文或删除操作")
			return
		}
		if ch.Source == "value" && (automationEnvironmentSecretName.MatchString(ch.Name) || redactAutomationString(ch.Value) != ch.Value) {
			automationFail(c, 400, "SECRET_REFERENCE_REQUIRED", "敏感变量请引用已有 Secret，不要向 MCP 提供凭据明文")
			return
		}
		// A new reference must obey the action's live business scope, even when
		// the user can read the target application through another role.
		if ch.Source != "value" {
			p := principal(c)
			b := s.business(input.Target.Namespace, ch.Source, ch.Resource)
			allowed := p.AllowsAction("applications.configure", input.Target.ClusterID, input.Target.Namespace, b, input.Target.Kind, input.Target.Name, s.applicationType(input.Target.Namespace, input.Target.Kind, input.Target.Name))
			if !allowed {
				// Reusing a reference already declared by this authorized workload
				// does not grant access to unrelated shared configuration resources.
				w, err := s.environmentWorkload(c.Request.Context(), input.Target.Namespace, input.Target.Kind, input.Target.Name)
				if err == nil {
					for _, container := range w.Template.Spec.Containers {
						for _, f := range container.EnvFrom {
							if ch.Source == "secret" && f.SecretRef != nil && f.SecretRef.Name == ch.Resource || ch.Source == "configmap" && f.ConfigMapRef != nil && f.ConfigMapRef.Name == ch.Resource {
								allowed = true
							}
						}
						for _, env := range container.Env {
							row := environmentRow(env, false)
							if row.Source == ch.Source && row.Resource == ch.Resource && row.Key == ch.Key {
								allowed = true
							}
						}
					}
				}
			}
			if !allowed {
				automationFail(c, 403, "REFERENCE_SCOPE_DENIED", "配置引用不在 Token 的业务和环境授权范围内")
				return
			}
		}
		req.Changes = append(req.Changes, environmentChange{Container: ch.Container, Name: ch.Name, Source: ch.Source, Value: ch.Value, Resource: ch.Resource, Key: ch.Key})
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	preview, code, err := s.planWorkloadEnvironment(ctx, actor(c), input.Target.Namespace, input.Target.Kind, input.Target.Name, req)
	if err != nil {
		automationFail(c, code, "ENVIRONMENT_PLAN_REJECTED", err.Error())
		return
	}
	req.Fingerprint = preview.Fingerprint
	for i := range preview.Differences {
		diff := &preview.Differences[i]
		if automationEnvironmentSecretName.MatchString(diff.Name) {
			diff.Before, diff.After = "[REDACTED]", "Secret/ConfigMap 引用（值隐藏）"
		} else {
			diff.Before, diff.After = redactAutomationString(diff.Before), redactAutomationString(diff.After)
		}
	}
	p := principal(c)
	now := time.Now().UTC()
	plan := automationPlan{ID: id, OwnerID: p.User.ID, TokenID: p.Token.ID, Username: p.User.Username, Target: input.Target, Action: "environment", CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute), Environment: &automationEnvironmentPlan{Input: req, Differences: preview.Differences, Warnings: preview.Warnings}}
	if err = s.recordAutomation(c, "environment.plan", "intent", input.Target.Namespace, input.Target.Kind+"/"+input.Target.Name, id); err != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "审计存储不可用，未创建计划")
		return
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.plans) >= 20000 {
		automationFail(c, 503, "PLAN_STORE_FULL", "自动化计划存储需要维护")
		return
	}
	a.plans[id] = plan
	if err = a.saveLocked(); err != nil {
		delete(a.plans, id)
		automationFail(c, 503, "PLAN_STORE_UNAVAILABLE", "计划未持久化，未修改应用")
		return
	}
	s.OK(c, gin.H{"id": id, "taskId": id, "target": plan.Target, "differences": preview.Differences, "warnings": preview.Warnings, "expiresAt": plan.ExpiresAt, "requiresRollingRestart": true, "managedPipelineUpdated": preview.Managed, "imagesPreserved": true, "replicas": preview.Replicas})
}

func (s *Server) handleAutomationEnvironmentApply(c *gin.Context) {
	var input struct {
		PlanID    string `json:"planId"`
		RequestID string `json:"requestId"`
	}
	if !decodeAutomation(c, &input) {
		return
	}
	if s.automation == nil || s.jobs == nil || !requestIDRE.MatchString(input.RequestID) {
		automationFail(c, 400, "INVALID_INPUT", "计划或请求编号不可用")
		return
	}
	a := s.automation
	a.mu.Lock()
	defer a.mu.Unlock()
	plan, ok := a.plans[input.PlanID]
	p := principal(c)
	if !ok || plan.Environment == nil || plan.OwnerID != p.User.ID || plan.TokenID != p.Token.ID {
		automationFail(c, 404, "PLAN_NOT_FOUND", "变更计划不存在或不属于此 Token")
		return
	}
	if !s.authorizeAutomationTarget(c, plan.Target, automationEnvironmentActions...) {
		return
	}
	if plan.RequestID != "" && plan.RequestID != input.RequestID {
		automationFail(c, 409, "PLAN_ALREADY_SUBMITTED", "此计划已使用其他请求编号")
		return
	}
	if j, exists := s.jobs.Get(plan.ID); exists {
		if plan.RequestID == input.RequestID && j.Params["source"] == "mcp" && j.Params["tokenId"] == p.Token.ID && j.Params["actorUserId"] == p.User.ID {
			s.OK(c, gin.H{"jobId": j.ID, "taskId": j.ID})
			return
		}
		automationFail(c, 409, "REQUEST_CONFLICT", "任务身份不一致，请核对原任务")
		return
	}
	if !time.Now().Before(plan.ExpiresAt) {
		automationFail(c, 409, "PLAN_EXPIRED", "变更计划已过期，请重新读取环境变量并预览")
		return
	}
	for _, old := range a.plans {
		if old.ID != plan.ID && old.RequestID == input.RequestID && old.OwnerID == p.User.ID {
			automationFail(c, 409, "REQUEST_CONFLICT", "此请求编号已用于其他计划")
			return
		}
	}
	previous := plan
	now := time.Now().UTC()
	plan.RequestID, plan.SubmittedAt = input.RequestID, &now
	a.plans[plan.ID] = plan
	if err := a.saveLocked(); err != nil {
		a.plans[plan.ID] = previous
		automationFail(c, 503, "PLAN_STORE_UNAVAILABLE", "提交状态未保存，未修改应用")
		return
	}
	// Reuse the existing CAS/dry-run/backups/managed-pipeline/rollout path.
	// A deterministic internal task ID also covers a crash after job creation.
	child := automationEnvironmentContext(c, plan.Target)
	s.submitWorkloadEnvironment(child, plan.Environment.Input, &p)
}

func automationEnvironmentContext(c *gin.Context, t automationTarget) *gin.Context {
	child := c.Copy()
	child.Writer = c.Writer
	child.Params = gin.Params{{Key: "ns", Value: t.Namespace}, {Key: "kind", Value: t.Kind}, {Key: "name", Value: t.Name}}
	return child
}

func (s *Server) automationEnvironmentJobAllowed(j *jobstore.Job, plan environmentPlan) bool {
	if j.Params["source"] != "mcp" {
		return true
	}
	token, _ := j.Params["tokenId"].(string)
	owner, _ := j.Params["actorUserId"].(string)
	p, err := s.auth.RevalidatePersonal(token, owner)
	if err != nil {
		return false
	}
	for _, action := range automationEnvironmentActions {
		if !p.AllowsAction(action, s.cfg.ClusterID, plan.Namespace, s.business(plan.Namespace, plan.Kind, plan.Name), plan.Kind, plan.Name, s.applicationType(plan.Namespace, plan.Kind, plan.Name)) {
			return false
		}
	}
	return true
}

func (s *Server) automationEnvironmentTask(c *gin.Context) (*jobstore.Job, automationTarget, bool) {
	var t automationTarget
	if s.jobs == nil {
		return nil, t, false
	}
	j, exists := s.jobs.Get(c.Param("id"))
	if !exists || j.Type != "application-environment" || j.Params["source"] != "mcp" {
		return nil, t, false
	}
	p := principal(c)
	kind, name, ok := strings.Cut(j.Target, "/")
	if !ok || j.Params["actorUserId"] != p.User.ID && !p.User.HasRole(auth.RoleAdmin) {
		automationFail(c, 404, "TASK_NOT_FOUND", "变更任务不存在或未授权")
		return j, t, false
	}
	t = automationTarget{s.cfg.ClusterID, j.Namespace, kind, name}
	return j, t, s.authorizeAutomationTarget(c, t, "config.read")
}

func (s *Server) handleAutomationEnvironmentTask(c *gin.Context) bool {
	j, t, ok := s.automationEnvironmentTask(c)
	if j == nil {
		return false
	}
	if ok {
		progress := s.environmentProgress(actor(c), j)
		progress.CanStopWaiting = progress.CanStopWaiting && s.automationEnvironmentEditable(c, t)
		s.OK(c, gin.H{"type": "application-environment", "target": t, "source": "mcp", "progress": progress, "taskId": j.ID})
	}
	return true
}

func (s *Server) handleAutomationEnvironmentStop(c *gin.Context) {
	j, t, ok := s.automationEnvironmentTask(c)
	if !ok {
		if j == nil {
			automationFail(c, 404, "TASK_NOT_FOUND", "环境变量任务不存在或未授权")
		}
		return
	}
	if !s.authorizeAutomationTarget(c, t, automationEnvironmentActions...) {
		return
	}
	if err := s.recordAutomation(c, "environment.stop-waiting", "intent", t.Namespace, t.Kind+"/"+t.Name, j.ID); err != nil {
		automationFail(c, 503, "AUDIT_UNAVAILABLE", "审计不可用，未停止等待")
		return
	}
	if s.deployment == nil {
		automationFail(c, 503, "TASK_STORE_UNAVAILABLE", "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	j, exists := s.jobs.Get(j.ID)
	if !exists {
		automationFail(c, 404, "TASK_NOT_FOUND", "变更任务不存在")
		return
	}
	s.stopEnvironmentWaiting(c, j)
}
