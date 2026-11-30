package api

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/releases"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

type automationImageTarget struct {
	job, business, container, repository string
	index                                int
	workload                             *environmentWorkload
	writer                               kubernetes.Interface
}

func (t automationImageTarget) identity() string {
	return hashJSON([]string{t.job, t.business, t.container, t.repository})
}

func (s *Server) imageReleaseTarget(ctx context.Context, t automationTarget) (automationImageTarget, error) {
	var target automationImageTarget
	if t.Kind != "deployment" || s.cat == nil || !s.harbor.Enabled() || s.clientset == nil {
		return target, fmt.Errorf("此工作负载尚未接入应用镜像发布")
	}
	entry := s.cat.Lookup(t.Namespace, t.Kind, t.Name)
	target.job = normalizeJobPath(entry.JenkinsJob)
	if target.job == "" {
		return target, fmt.Errorf("应用尚未关联发布流水线")
	}
	w, err := s.environmentWorkload(ctx, t.Namespace, t.Kind, t.Name)
	if err != nil || !w.Mutable || w.UID == "" {
		return target, fmt.Errorf("应用当前不可更新")
	}
	target.workload = w
	target.business = s.business(t.Namespace, t.Kind, t.Name)
	target.writer, err = s.environmentWriteClient(t.Namespace)
	if err != nil {
		return target, fmt.Errorf("此命名空间尚未接入应用镜像写入身份")
	}
	containers := w.Template.Spec.Containers
	configuredRepo := strings.TrimSpace(entry.ImageRepository)
	if repo, _, e := s.imageRepo(configuredRepo); e == nil {
		configuredRepo = repo
	}
	for i, c := range containers {
		repo, _, err := s.imageRepo(c.Image)
		if err != nil || len(containers) > 1 && (configuredRepo != "" && repo != configuredRepo ||
			configuredRepo == "" && c.Name != t.Name && path.Base(repo) != t.Name) {
			continue
		}
		if target.container != "" {
			return target, fmt.Errorf("应用主容器存在多个候选，请核对台账里的应用镜像仓库")
		}
		target.container, target.repository, target.index = c.Name, repo, i
	}
	if target.container == "" {
		return target, fmt.Errorf("无法确定应用主容器与关联的 Harbor 仓库")
	}
	return target, nil
}

var automationTaggedImageRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]+:[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)

func (s *Server) resolveAutomationImage(repository, image string) (string, error) {
	if !s.harbor.Enabled() {
		return "", fmt.Errorf("Harbor 镜像核对未配置")
	}
	repo, reference, err := s.imageRepo(image)
	if err != nil || repo != repository {
		return "", fmt.Errorf("请提供当前应用 Harbor 仓库中的完整镜像地址")
	}
	artifact, err := s.harbor.ArtifactAt(repo, reference)
	if err != nil || !digestRE.MatchString(artifact.Digest) || digestRE.MatchString(reference) && artifact.Digest != reference {
		return "", fmt.Errorf("无法在应用的 Harbor 仓库中核对目标镜像版本")
	}
	return imageRepository(image) + "@" + artifact.Digest, nil
}

func (t automationImageTarget) matches(plan automationPlan) bool {
	w := t.workload
	return t.identity() == plan.PipelineHash && t.job == plan.Job && t.container == plan.Container &&
		w.UID == plan.Before.UID && w.Replicas == plan.Before.Desired && hashJSON(w.Template) == plan.Before.TemplateHash
}

func (t automationImageTarget) patch(ctx context.Context, image string, dryRun bool) error {
	w := t.workload
	root := fmt.Sprintf("/spec/template/spec/containers/%d/", t.index)
	patch, _ := json.Marshal([]map[string]string{
		{"op": "test", "path": "/metadata/uid", "value": w.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": w.Version},
		{"op": "test", "path": root + "name", "value": t.container},
		{"op": "test", "path": root + "image", "value": w.Template.Spec.Containers[t.index].Image},
		{"op": "replace", "path": root + "image", "value": image},
	})
	opts := metav1.PatchOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	updated, err := t.writer.AppsV1().Deployments(w.Namespace).Patch(ctx, w.Name, types.JSONPatchType, patch, opts)
	if err == nil && dryRun {
		expected := w.Template.DeepCopy()
		expected.Spec.Containers[t.index].Image = image
		if hashJSON(*expected) != hashJSON(updated.Spec.Template) || updated.Spec.Paused || updated.Spec.Replicas == nil || *updated.Spec.Replicas != w.Replicas {
			return fmt.Errorf("镜像预检返回了额外的工作负载变更")
		}
	}
	return err
}

func (s *Server) submitAutomationImageRelease(c *gin.Context, plan automationPlan, r releases.Record) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	target, err := s.imageReleaseTarget(ctx, plan.Target)
	if err != nil || !target.matches(plan) {
		_ = s.releases.Update(r.ID, func(row *releases.Record) {
			finishAutomationImageRelease(row, "failure", "提交前应用配置或发布关联已变化，请重新生成计划")
		})
	} else if err := target.patch(ctx, plan.Image, false); err != nil {
		_ = s.releases.Update(r.ID, func(row *releases.Record) {
			if apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsNotFound(err) {
				finishAutomationImageRelease(row, "failure", "Kubernetes 拒绝镜像变更，请核对目标状态后重新生成计划")
			} else {
				row.Status.Detail = "正在核对镜像提交结果与副本状态"
			}
		})
	}
	row, _ := s.releases.Get(r.ID)
	s.OK(c, row)
}

func finishAutomationImageRelease(r *releases.Record, phase, detail string) {
	r.Status.Phase, r.Status.Detail = phase, detail
	now := time.Now().UTC()
	r.FinishedAt = &now
}

func (s *Server) resolveAutomationImageRelease(ctx context.Context, r releases.Record) releases.Record {
	if len(r.Before) != 1 {
		finishAutomationImageRelease(&r, "failure", "镜像发布记录缺少目标应用")
		return r
	}
	t := r.Before[0]
	read, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	a, err := s.deploymentContainerSnapshot(read, t.Namespace, t.Name, true, t.Container)
	if err == nil {
		r.After = []releases.Target{a}
		if a.UID != t.UID || a.ConfigHash != t.ConfigHash || a.Replicas != t.Replicas {
			finishAutomationImageRelease(&r, "failure", "应用身份、运行配置或副本已变化，停止核对本次镜像")
			return r
		}
		if a.Image == r.WorkloadImage && !a.Ready && a.ImagePullError != "" {
			finishAutomationImageRelease(&r, "failure", a.ImagePullError)
			return r
		}
		if a.Image == r.WorkloadImage && a.Ready {
			if a.Replicas == 0 {
				finishAutomationImageRelease(&r, "success", "目标镜像已保存，当前配置为 0 副本")
				return r
			}
			// A multi-architecture digest may resolve to a child manifest digest
			// in pod status. Verify the immutable pull spec and completed rollout.
			if ok, _ := s.verifyReleaseNacos(read, t.Namespace, t.Name); ok {
				finishAutomationImageRelease(&r, "success", "目标镜像和全部副本已验证就绪")
				return r
			}
		}
	}
	if time.Since(r.CreatedAt) > 15*time.Minute {
		finishAutomationImageRelease(&r, "failure", "镜像或副本未在等待时间内通过运行验证")
	}
	return r
}
