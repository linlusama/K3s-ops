package api

import (
	"errors"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
)

var errEnvironmentWaitStopped = errors.New("environment readiness wait stopped")

// Application-scoped progress never exposes saved values, reasons or logs.
type environmentChangeProgress struct {
	ID                   string           `json:"id"`
	State                jobstore.State   `json:"state"`
	Stages               []jobstore.Stage `json:"stages"`
	Result               string           `json:"result"`
	CanStopWaiting       bool             `json:"canStopWaiting"`
	ConfigurationApplied bool             `json:"configurationApplied"`
	InstancesReady       bool             `json:"instancesReady"`
}

func environmentWaiting(j *jobstore.Job) bool {
	if (j.Type != "application-environment" && j.Type != schedulingJobType) || j.State != jobstore.StateVerifying {
		return false
	}
	applied, waiting := false, false
	for _, stage := range j.Stages {
		if stage.Name == "更新并重启" && stage.State == jobstore.StateSucceeded {
			applied = true
		}
		if stage.Name == "等待实例就绪" && stage.State == jobstore.StateExecuting {
			waiting = true
		}
	}
	return applied && waiting
}

func (s *Server) environmentProgress(user string, j *jobstore.Job) *environmentChangeProgress {
	applied := false
	for _, stage := range j.Stages {
		if stage.Name == "更新并重启" && stage.State == jobstore.StateSucceeded {
			applied = true
		}
	}
	canStop := s.auth.Can(user, "applications.configure") && s.auth.Can(user, "pods.restart")
	if j.Type == "application-environment" {
		canStop = canStop && s.auth.Can(user, "config.read")
	}
	return &environmentChangeProgress{ID: j.ID, State: j.State, Stages: j.Stages, Result: j.Result,
		ConfigurationApplied: applied, InstancesReady: j.State == jobstore.StateSucceeded,
		CanStopWaiting: environmentWaiting(j) && canStop}
}

func (s *Server) environmentProgressTarget(c *gin.Context) (*jobstore.Job, bool) {
	if s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return nil, false
	}
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	if _, err := s.environmentWorkload(c.Request.Context(), ns, kind, name); err != nil {
		Fail(c, 404, "工作负载不存在或暂不可读取")
		return nil, false
	}
	if !s.auth.Can(actor(c), "config.read") || !s.deploymentScopeForRequest(c, appdeploy.Spec{Namespace: ns, Business: s.business(ns, kind, name)}) {
		Fail(c, 403, "工作负载不在当前业务和环境授权范围内")
		return nil, false
	}
	j, exists := s.jobs.Get(c.Param("changeId"))
	if !exists || j.Type != "application-environment" || j.Namespace != ns || j.Target != kind+"/"+name {
		Fail(c, 404, "此服务没有对应的环境变量变更任务")
		return nil, false
	}
	return j, true
}

func (s *Server) handleWorkloadEnvironmentProgress(c *gin.Context) {
	if j, ok := s.environmentProgressTarget(c); ok {
		s.OK(c, s.environmentProgress(actor(c), j))
	}
}

func (s *Server) handleWorkloadEnvironmentStopWaiting(c *gin.Context) {
	if s.deployment == nil || !s.auth.Can(actor(c), "applications.configure") || !s.auth.Can(actor(c), "pods.restart") {
		Fail(c, 403, "需要应用配置和 Pod 重启权限")
		return
	}
	// Serialize with new changes and final verification. Never stop mid-write.
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	j, ok := s.environmentProgressTarget(c)
	if !ok {
		return
	}
	s.stopEnvironmentWaiting(c, j)
}

// Caller holds deployment.mu and has checked the route's own identity/scope.
func (s *Server) stopEnvironmentWaiting(c *gin.Context, j *jobstore.Job) {
	if j.State == jobstore.StateCancelled {
		s.OK(c, s.environmentProgress(actor(c), j))
		return
	}
	message := "已停止等待；当前配置和 Pod 保持原状，可以重新修改环境变量并保存重启"
	action := "application.environment.stop-waiting"
	summary := "停止就绪等待，未回滚或重启服务"
	if j.Type == schedulingJobType {
		message = "已停止等待，调度规则已保存。可重新选择节点并提交。"
		action = "application.scheduling.stop-waiting"
		summary = "停止等待应用调度，保留已保存规则"
	}
	err := s.jobs.Mutate(j.ID, func(current *jobstore.Job) error {
		if !environmentWaiting(current) {
			return fmt.Errorf("仅能停止配置已保存后的就绪等待；请刷新任务状态")
		}
		now := time.Now()
		current.State, current.Result = jobstore.StateCancelled, message
		for i := range current.Stages {
			if current.Stages[i].Name == "等待实例就绪" {
				current.Stages[i].State, current.Stages[i].EndedAt, current.Stages[i].Detail = jobstore.StateCancelled, &now, message
			}
		}
		return nil
	})
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: action, Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Result: "cancelled", Summary: summary, SourceIP: audit.ClientIP(c.Request)})
	j, _ = s.jobs.Get(j.ID)
	s.OK(c, s.environmentProgress(actor(c), j))
}
