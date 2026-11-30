package api

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (s *Server) StartApplicationDeployments(ctx context.Context) {
	s.deployment = &deploymentRuntime{ctx: ctx, running: map[string]bool{}}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.syncApplicationDeployments(ctx)
			}
		}
	}()
}
func (s *Server) syncApplicationDeployments(ctx context.Context) {
	for _, j := range s.jobs.List(10000) {
		if ctx.Err() != nil {
			return
		}
		if j.Type == "application-publish-config" && !j.State.Terminal() {
			s.deployment.mu.Lock()
			current, ok := s.jobs.Get(j.ID)
			if ok && !current.State.Terminal() {
				s.jobs.SetState(j.ID, jobstore.StatePartial, "平台在保存发布配置时重启，请核对 Jenkins 和访问资源后重新预览；系统未重复执行")
			}
			s.deployment.mu.Unlock()
			continue
		}
		if (j.Type != "application-create" && j.Type != "application-config") || j.State.Terminal() {
			continue
		}
		s.deployment.mu.Lock()
		busy := s.deployment.running[j.ID]
		s.deployment.mu.Unlock()
		if busy {
			continue
		}
		if j.Params["phase"] != "tracking" {
			s.jobs.SetState(j.ID, jobstore.StatePartial, "平台重启前流水线准备步骤未完成，请核对 Jenkins 与业务台账；系统未自动重复提交")
			continue
		}
		s.syncApplicationDeployment(ctx, j)
	}
}
func (s *Server) syncApplicationDeployment(ctx context.Context, j *jobstore.Job) {
	if current, ok := s.jobs.Get(j.ID); ok {
		j = current
	}
	if j.State.Terminal() {
		return
	}
	if j.Params["cancelRequestedAt"] != nil {
		s.syncApplicationCancellation(j)
		return
	}
	job, _ := j.Params["jenkinsJob"].(string)
	queue, _ := j.Params["queueUrl"].(string)
	number := deploymentBuildNumber(j.Params["number"])
	var build *jenkins.BuildInfo
	pending := func(message string) {
		if j.Result != message {
			s.jobs.SetState(j.ID, jobstore.StateExecuting, message)
		}
	}
	if number == 0 && queue != "" {
		_, why, n, err := s.jenkins.QueueItem(queue)
		if err == nil {
			if why == "已取消" {
				s.jobs.EndStage(j.ID, "Jenkins 发布", false, jobstore.StateCancelled, "Jenkins 排队已取消")
				s.jobs.SetState(j.ID, jobstore.StateCancelled, "Jenkins 排队已取消")
				return
			}
			if n == 0 {
				pending("Jenkins 排队中：" + why)
				return
			}
			number = n
		} else if qid, e := s.jenkins.QueueID(queue); e == nil {
			build, _ = s.jenkins.BuildByQueueID(job, qid)
			if build != nil {
				number = build.Number
			}
		}
	}
	if number == 0 {
		q, b, err := s.jenkins.RecoverSubmission(job, j.ID)
		if err == nil {
			if b != nil {
				build = b
				number = b.Number
			} else if q != "" {
				queue = q
				_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error { v.Params["queueUrl"] = q; return nil })
			}
		}
	}
	if number == 0 {
		if time.Since(j.CreatedAt) > 30*time.Minute {
			s.jobs.SetState(j.ID, jobstore.StatePartial, "30 分钟内未能确定构建结果，请核对 Jenkins；不会自动重复发布")
		} else {
			pending("正在按任务编号核对 Jenkins 构建，请勿重复发布")
		}
		return
	}
	if fmt.Sprint(j.Params["number"]) != fmt.Sprint(number) {
		_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error { v.Params["number"] = number; return nil })
	}
	if build == nil {
		var err error
		build, err = s.jenkins.Build(job, number)
		if err != nil {
			pending(fmt.Sprintf("已定位 Jenkins #%d，暂时无法同步结果", number))
			return
		}
	}
	if build.Building {
		pending(fmt.Sprintf("Jenkins #%d 正在执行服务端预检与部署", number))
		return
	}
	if build.Result == "" {
		pending(fmt.Sprintf("等待 Jenkins #%d 返回最终结果", number))
		return
	}
	if build.Result != "SUCCESS" {
		state := jobstore.StateFailedExecute
		if build.Result == "ABORTED" {
			state = jobstore.StateCancelled
		}
		s.jobs.EndStage(j.ID, "Jenkins 发布", false, state, "Jenkins "+build.Result)
		s.jobs.SetState(j.ID, state, "Jenkins "+build.Result+"；部分资源可能已创建，请核对任务日志和集群状态")
		return
	}
	verificationStarted := false
	for _, stage := range j.Stages {
		verificationStarted = verificationStarted || (stage.Name == "运行验证" && stage.StartedAt != nil)
	}
	if !verificationStarted {
		s.jobs.EndStage(j.ID, "Jenkins 发布", true, "", fmt.Sprintf("Jenkins #%d 成功", number))
		s.jobs.StartStage(j.ID, "运行验证")
	}
	if !s.resolveApplicationBuild(j, number) {
		return
	}
	if j.Params["action"] == "BUILD_IMAGE_ONLY" {
		s.jobs.EndStage(j.ID, "运行验证", true, "", "本次仅构建并推送镜像，未部署集群资源")
		s.jobs.SetState(j.ID, jobstore.StateSucceeded, "镜像已构建并推送；应用仍待首次部署")
		return
	}
	ok, detail := s.verifyNewApplication(ctx, j)
	if ok {
		s.jobs.EndStage(j.ID, "运行验证", true, "", detail)
		s.jobs.SetState(j.ID, jobstore.StateSucceeded, detail)
		return
	}
	since, _ := j.Params["verifySince"].(string)
	if since == "" {
		_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
			v.Params["verifySince"] = time.Now().UTC().Format(time.RFC3339)
			return nil
		})
		s.jobs.SetState(j.ID, jobstore.StateVerifying, detail)
		return
	}
	at, err := time.Parse(time.RFC3339, since)
	if err == nil && time.Since(at) > 10*time.Minute {
		s.jobs.EndStage(j.ID, "运行验证", false, jobstore.StateFailedVerify, detail)
		s.jobs.SetState(j.ID, jobstore.StateFailedVerify, "Jenkins 已完成，运行验证未通过："+detail)
	} else {
		s.jobs.SetState(j.ID, jobstore.StateVerifying, detail)
	}
}
func (s *Server) verifyNewApplication(ctx context.Context, j *jobstore.Job) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	kind, name := splitTarget(j.Target)
	expected, _ := j.Params["image"].(string)
	count := int32(parseIntSafe(fmt.Sprint(j.Params["replicas"])))
	business, _ := j.Params["business"].(string)
	if kind == "deployment" {
		d, err := s.clientset.AppsV1().Deployments(j.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "工作负载尚未同步"
		}
		if len(d.Spec.Template.Spec.Containers) != 1 || d.Spec.Template.Spec.Containers[0].Image != expected || d.Labels["k3s-ops.io/business"] != business || d.Labels["app.kubernetes.io/managed-by"] != "k3s-ops" || d.Spec.Replicas == nil || *d.Spec.Replicas != count {
			return false, "工作负载与部署配置不一致"
		}
		if !(d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas == count && d.Status.ReadyReplicas == count && d.Status.AvailableReplicas == count && d.Status.Replicas == count) {
			return false, "等待全部副本就绪"
		}
		if j.Type == "application-config" && !configurationBindingMatches(j, d.Spec.Template.Annotations["k3s-ops.io/nacos"]) {
			return false, "等待新的 Nacos 关联应用到 Pod 模板"
		}
		if ok, detail := s.verifyApplicationNetwork(ctx, j); !ok {
			return false, detail
		}
		ok, nacosDetail := s.verifyApplicationNacos(ctx, j, metav1.FormatLabelSelector(d.Spec.Selector))
		if !ok {
			return false, nacosDetail
		}
		message := "应用及访问资源已创建，镜像和全部副本已验证就绪；"
		if j.Type == "application-config" {
			message = "应用配置已更新，镜像和全部副本已验证就绪；"
		}
		return true, strings.TrimSuffix(message+nacosDetail, "；")
	}
	d, err := s.clientset.AppsV1().StatefulSets(j.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return false, "工作负载尚未同步"
	}
	if len(d.Spec.Template.Spec.Containers) != 1 || d.Spec.Template.Spec.Containers[0].Image != expected || d.Labels["k3s-ops.io/business"] != business || d.Spec.Replicas == nil || *d.Spec.Replicas != count {
		return false, "工作负载与部署配置不一致"
	}
	if !(d.Status.ObservedGeneration >= d.Generation && d.Status.ReadyReplicas == count && d.Status.CurrentReplicas == count && d.Status.UpdatedReplicas == count && d.Status.CurrentRevision == d.Status.UpdateRevision) {
		return false, "等待 StatefulSet 全部副本就绪"
	}
	if j.Type == "application-config" && !configurationBindingMatches(j, d.Spec.Template.Annotations["k3s-ops.io/nacos"]) {
		return false, "等待新的 Nacos 关联应用到 Pod 模板"
	}
	if ok, detail := s.verifyApplicationNetwork(ctx, j); !ok {
		return false, detail
	}
	ok, nacosDetail := s.verifyApplicationNacos(ctx, j, metav1.FormatLabelSelector(d.Spec.Selector))
	if !ok {
		return false, nacosDetail
	}
	return true, strings.TrimSuffix("StatefulSet 及访问资源已创建，镜像和全部副本已验证就绪；"+nacosDetail, "；")
}

func deploymentBuildNumber(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	n, _ := strconv.ParseInt(fmt.Sprint(v), 10, 64)
	return n
}
