package api

import (
	"context"
	"reflect"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
)

func (s *Server) handleReleaseCancel(c *gin.Context) {
	s = s.forRequest(c)
	if s.releases == nil {
		Fail(c, 503, "发布历史尚未初始化")
		return
	}
	r, ok := s.releases.Get(c.Param("id"))
	if !ok {
		Fail(c, 404, "发布记录不存在")
		return
	}
	permission := "jenkins.trigger"
	if r.Mode == "rollback" {
		permission = "jenkins.rollback"
	}
	if !s.auth.Can(actor(c), permission) || !s.allowedRelease(r) || !s.authorizeApplicationJob(c.Request.Context(), actor(c), r.Job, permission) {
		Fail(c, 403, "当前账号无权取消此应用的发布")
		return
	}
	if r.WorkloadImage != "" {
		Fail(c, 409, "镜像变更由 Kubernetes 滚动执行，请通过应用入口查看当前发布进度")
		return
	}
	if releases.Active(r) {
		if err := s.releases.Update(r.ID, func(v *releases.Record) {
			if !releases.Active(*v) {
				return
			}
			if v.CancelRequestedAt == nil {
				now := time.Now().UTC()
				v.CancelRequestedAt = &now
				v.CancelActor = actor(c)
			}
			v.Status.Phase = "cancelling"
			v.Status.Detail = "正在停止本次 Jenkins 队列或构建；确认停止后即可重新发布"
		}); err != nil {
			Fail(c, 500, "取消请求保存失败，尚未发送停止请求")
			return
		}
		r, _ = s.releases.Get(r.ID)
		original := r
		next := s.resolveRelease(c.Request.Context(), r)
		if err := s.releases.Update(r.ID, func(v *releases.Record) {
			if reflect.DeepEqual(*v, original) {
				*v = next
			}
		}); err != nil {
			Fail(c, 500, "正在核对停止结果，请刷新任务状态")
			return
		}
		s.audit.Record(audit.Entry{Actor: actor(c), Action: "jenkins.cancel", Namespace: r.Namespace, Target: r.Job, JobID: r.ID, Result: "requested", SourceIP: audit.ClientIP(c.Request)})
	}
	r, _ = s.releases.Get(r.ID)
	s.OK(c, r)
}

func (s *Server) resolveReleaseCancellation(r releases.Record) releases.Record {
	result, err := s.jenkins.CancelExecution(r.ExecutionJob, r.QueueURL, r.Number, r.ID)
	if result.Number > 0 {
		r.Number = result.Number
		r.Status.Number = result.Number
	}
	if result.QueueURL != "" {
		r.QueueURL = result.QueueURL
	}
	r.Status.Phase = "cancelling"
	r.Status.Detail = result.Detail
	if err != nil {
		r.Status.Detail = "取消尚未确认：" + err.Error() + "；仍在核对，不会并行发布"
	}
	if result.Stopped && err == nil {
		r.Status.Phase = "aborted"
		r.Status.Detail = result.Detail + "。已部署的资源保留，可修改参数重新发布。"
		now := time.Now().UTC()
		r.FinishedAt = &now
	}
	return r
}

func (s *Server) cancelApplicationDeployment(c *gin.Context, j *jobstore.Job) {
	if !s.auth.Can(actor(c), "jenkins.trigger") || !s.allowedTask(j) {
		Fail(c, 403, "需要目标应用的发布权限")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "发布服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	current, exists := s.jobs.Get(j.ID)
	if !exists {
		s.deployment.mu.Unlock()
		Fail(c, 404, "任务不存在")
		return
	}
	if current.State.Terminal() {
		s.deployment.mu.Unlock()
		if current.State != jobstore.StateCancelled {
			Fail(c, 409, "任务已结束，无需取消")
			return
		}
		s.OK(c, gin.H{"cancelled": true, "pending": false})
		return
	}
	if s.deployment.running[j.ID] || current.Params["phase"] != "tracking" {
		s.deployment.mu.Unlock()
		Fail(c, 409, "流水线正在准备或提交，请稍后点击取消")
		return
	}
	err := s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
		if v.Params["cancelRequestedAt"] == nil {
			v.Params["cancelRequestedAt"] = time.Now().UTC().Format(time.RFC3339)
			v.Params["cancelActor"] = actor(c)
		}
		v.State = jobstore.StateCancelling
		v.Result = "正在停止 Jenkins，确认停止后即可重新发布"
		return nil
	})
	s.deployment.mu.Unlock()
	if err != nil {
		Fail(c, 500, "取消请求保存失败，请刷新任务状态")
		return
	}
	s.syncApplicationDeployment(context.Background(), current)
	next, _ := s.jobs.Get(j.ID)
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "application.cancel", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Result: "requested", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, gin.H{"cancelled": next.State == jobstore.StateCancelled, "pending": !next.State.Terminal()})
}

func (s *Server) syncApplicationCancellation(j *jobstore.Job) {
	job, _ := j.Params["jenkinsJob"].(string)
	queue, _ := j.Params["queueUrl"].(string)
	result, err := s.jenkins.CancelExecution(job, queue, deploymentBuildNumber(j.Params["number"]), j.ID)
	_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
		if v.State.Terminal() {
			return nil
		}
		if result.Number > 0 {
			v.Params["number"] = result.Number
		}
		if result.QueueURL != "" {
			v.Params["queueUrl"] = result.QueueURL
		}
		v.State = jobstore.StateCancelling
		v.Result = result.Detail
		if err != nil {
			v.Result = "取消尚未确认：" + err.Error() + "；继续核对中"
		}
		if result.Stopped && err == nil {
			v.State = jobstore.StateCancelled
			v.Result = result.Detail + "。已部署资源保留，可从应用发布入口修改参数重发。"
			now := time.Now().UTC()
			for i := range v.Stages {
				if !v.Stages[i].State.Terminal() {
					v.Stages[i].State = jobstore.StateCancelled
					v.Stages[i].EndedAt = &now
					v.Stages[i].Detail = "发布已取消"
				}
			}
		}
		return nil
	})
}
