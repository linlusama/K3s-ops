package api

import (
	"context"
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jenkinsxml"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/pipelinelayout"
	"k3s-ops/backend/internal/releases"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (s *Server) retryApplicationDeployment(c *gin.Context, previous *jobstore.Job) {
	if !s.auth.Can(actor(c), "applications.create") || !s.auth.Can(actor(c), "page.applications") || !s.auth.Can(actor(c), "jenkins.trigger") {
		Fail(c, 403, "需要新建应用与发布权限")
		return
	}
	if previous.State != jobstore.StateFailedExecute && previous.State != jobstore.StateFailedPreflight && previous.State != jobstore.StateFailedVerify && previous.State != jobstore.StateCancelled {
		Fail(c, 409, "仅能重试失败或已取消的新建应用任务；结果不明确时请先核对集群状态")
		return
	}
	var req struct {
		RequestID string `json:"requestId"`
	}
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) {
		Fail(c, 400, "需要有效的请求编号")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "发布服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Actor != actor(c) || old.Params["retryOf"] != previous.ID {
			Fail(c, 409, "请求编号已用于其他任务")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	for _, active := range s.jobs.List(10000) {
		if (active.Type == "application-create" || active.Type == "application-config" || active.Type == "application-delete" || active.Type == "application-migrate" || active.Type == "application-environment" || active.Type == "application-resources" || active.Type == schedulingJobType) && active.Namespace == previous.Namespace && active.Target == previous.Target && !active.State.Terminal() {
			if active.Actor == actor(c) && active.Params["retryOf"] == previous.ID {
				s.OK(c, gin.H{"jobId": active.ID})
				return
			}
			Fail(c, 409, "同一应用的发布仍在进行中")
			return
		}
	}
	kind, name := splitTarget(previous.Target)
	business, _ := previous.Params["business"].(string)
	if !s.deploymentScopeForRequest(c, appdeploy.Spec{Business: business, Namespace: previous.Namespace}) || s.reg.NamespaceFrozen(previous.Namespace) {
		Fail(c, 403, "目标不在授权范围或环境已冻结")
		return
	}
	entry := s.cat.Lookup(previous.Namespace, kind, name)
	job := normalizeJobPath(entry.JenkinsJob)
	if entry.BusinessGroup != business || !pipelinelayout.Allowed(business, previous.Namespace, job) {
		Fail(c, 409, "请先核对该应用的业务目录与 Jenkins 关联")
		return
	}
	if err := s.jenkins.Idle(job); err != nil {
		Fail(c, 409, "请先确认上次构建已停止：%s", err)
		return
	}
	if s.releases != nil {
		for _, r := range s.releases.List() {
			if releases.Active(r) && normalizeJobPath(r.Job) == job {
				Fail(c, 409, "此应用仍有发布或取消任务正在核对")
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	_, e := s.clientset.AppsV1().Deployments(previous.Namespace).Get(ctx, name, metav1.GetOptions{})
	if !apierrors.IsNotFound(e) {
		Fail(c, 409, "工作负载已存在或状态不可读取，请使用业务应用的发布入口")
		return
	}
	_, e = s.clientset.AppsV1().StatefulSets(previous.Namespace).Get(ctx, name, metav1.GetOptions{})
	if !apierrors.IsNotFound(e) {
		Fail(c, 409, "工作负载已存在或状态不可读取，请先核对集群状态")
		return
	}
	raw, exists, e := s.jenkins.Config(job)
	var definition struct {
		Description string `xml:"description"`
		Definition  struct {
			Sandbox bool   `xml:"sandbox"`
			Script  string `xml:"script"`
		} `xml:"definition"`
	}
	marker := appdeploy.Hash([]string{previous.Namespace, kind, name, business})[:24]
	if e != nil || !exists || xml.Unmarshal(jenkinsxml.Compatible(raw), &definition) != nil || !definition.Definition.Sandbox || !strings.HasPrefix(definition.Description, "由 K3s Ops 部署向导生成 · "+business+" / "+previous.Namespace+" / "+name+" ·") || !strings.Contains(definition.Definition.Script, marker) {
		Fail(c, 409, "当前流水线无法确认属于此应用，未触发重试")
		return
	}
	params := map[string]any{}
	for _, key := range []string{"business", "source", "imageRepository", "gitUrl", "gitBranch", "image", "replicas", "network", "nacos", "port"} {
		if v, ok := previous.Params[key]; ok {
			params[key] = v
		}
	}
	// A connection can be corrected while the first build has not yet produced
	// a workload. Follow the current pipeline rather than its failed task's binding.
	manifest, manifestErr := appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: previous.Namespace, Kind: kind, Name: name, Business: business})
	if manifestErr != nil {
		Fail(c, 409, "托管应用配置不可读取，未提交重试")
		return
	}
	settings, manifestErr := appdeploy.ManifestSettings(manifest)
	if manifestErr != nil {
		Fail(c, 409, "托管应用配置不完整，未提交重试")
		return
	}
	delete(params, "nacos")
	delete(params, "port")
	if settings.Nacos != nil {
		params["nacos"] = settings.Nacos
		params["port"] = settings.Port
	}
	params["jenkinsJob"] = job
	// Follow the current saved build, action and access settings after an edit.
	targetSpec := appdeploy.Spec{Namespace: previous.Namespace, Kind: kind, Name: name, Business: business, Port: settings.Port}
	publishSettings, settingsErr := appdeploy.ReadPublishSettings(raw, targetSpec)
	if settingsErr != nil {
		Fail(c, 409, "发布配置不可读取，请先核对 Jenkins：%s", settingsErr)
		return
	}
	params["source"] = publishSettings.Source
	params["gitUrl"] = publishSettings.GitURL
	params["gitBranch"] = publishSettings.GitBranch
	params["image"] = publishSettings.Image
	if publishSettings.Source == "git" && publishSettings.Action != "DEPLOY_EXISTING_IMAGE" {
		params["image"] = ""
	}
	if repository, e := appdeploy.PublishImageRepository(raw, targetSpec); e == nil {
		params["imageRepository"] = repository
	}
	params["replicas"] = settings.Replicas
	params["port"] = settings.Port
	params["network"] = appdeploy.NetworkPlan(publishSettings.Apply(targetSpec))
	params["action"] = publishSettings.Action
	params["jenkinsUrl"] = s.jenkins.JobURL(job)
	params["publish"] = publishSettings.Action != "BUILD_IMAGE_ONLY"
	params["phase"] = "tracking"
	params["retryOf"] = previous.ID
	j := &jobstore.Job{ID: req.RequestID, Type: "application-create", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: previous.Namespace, Target: previous.Target, Reason: "按原配置重试新应用发布：" + previous.ID, Params: params, Stages: []jobstore.Stage{{Name: "生成流水线", State: jobstore.StateSucceeded, Detail: "复用已关联的托管流水线"}, {Name: "登记业务关联", State: jobstore.StateSucceeded, Detail: business + " / " + previous.Namespace}, {Name: "Jenkins 发布"}, {Name: "运行验证"}}}
	if e = s.jobs.Create(j); e != nil {
		Fail(c, 500, "重试任务保存失败，尚未提交 Jenkins")
		return
	}
	s.deployment.running[j.ID] = true
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "准备按原配置重新发布")
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "application.retry", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Summary: "原任务=" + previous.ID + "；流水线=" + job, Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go func() {
		defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, j.ID); s.deployment.mu.Unlock() }()
		fail := func(message string) {
			s.jobs.EndStage(j.ID, "Jenkins 发布", false, jobstore.StateFailedExecute, message)
			s.jobs.SetState(j.ID, jobstore.StateFailedExecute, message)
		}
		if !s.auth.Can(j.Actor, "applications.create") || !s.deploymentScope(j.Actor, appdeploy.Spec{Business: business, Namespace: j.Namespace}, "applications.create") || s.reg.NamespaceFrozen(j.Namespace) {
			fail("权限已变化或环境被冻结，尚未提交 Jenkins")
			return
		}
		fields := map[string]string{"IMAGE_REFERENCE": fmt.Sprint(params["image"]), "REPLICAS": fmt.Sprint(params["replicas"]), "CREATE_ONLY": "true", "CHECK_ONLY": "false", "RELEASE_ID": j.ID}
		if params["source"] == "git" {
			fields["ACTION"] = publishSettings.Action
			fields["GIT_BRANCH"] = fmt.Sprint(params["gitBranch"])
		}
		s.jobs.StartStage(j.ID, "Jenkins 发布")
		queue, e := s.jenkins.TriggerWithParams(job, fields)
		if e != nil && jenkins.Rejected(e) {
			fail(e.Error())
			return
		}
		s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
			v.Params["queueUrl"] = queue
			v.Result = "已提交 Jenkins，正在同步执行结果"
			if e != nil {
				v.Result = "提交结果待核对，请勿重复发布"
			}
			return nil
		})
	}()
	s.OK(c, gin.H{"jobId": j.ID})
}

// Keep historical outcomes intact while following a moved application's current Jenkins location.
func (s *Server) resolveApplicationJobLocation(j *jobstore.Job) {
	if j.Type != "application-create" || !j.State.Terminal() {
		return
	}
	old, _ := j.Params["jenkinsJob"].(string)
	if !strings.HasPrefix(old, "K3S-PLATFORM/") {
		return
	}
	kind, name := splitTarget(j.Target)
	entry := s.cat.Lookup(j.Namespace, kind, name)
	business, _ := j.Params["business"].(string)
	if entry.BusinessGroup == business && pipelinelayout.Allowed(business, j.Namespace, entry.JenkinsJob) {
		j.Params["originalJenkinsJob"] = old
		j.Params["jenkinsJob"] = entry.JenkinsJob
		j.Params["jenkinsUrl"] = s.jenkins.JobURL(entry.JenkinsJob)
	}
}
