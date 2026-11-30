package api

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"k3s-ops/backend/internal/releases"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func initializationReady(spec []corev1.Container, statuses []corev1.ContainerStatus) bool {
	for _, init := range spec {
		ready := false
		for _, status := range statuses {
			if status.Name != init.Name {
				continue
			}
			if init.RestartPolicy != nil && *init.RestartPolicy == corev1.ContainerRestartPolicyAlways {
				ready = status.State.Running != nil && status.Started != nil && *status.Started && status.Ready
			} else {
				ready = status.State.Terminated != nil && status.State.Terminated.ExitCode == 0
			}
		}
		if !ready {
			return false
		}
	}
	return true
}

const legacyUnsupportedVerification = "Jenkins 成功；该工作负载类型需人工核对运行状态"

// Before the first successful deployment there is no runtime snapshot, with or
// without init containers. Recheck only the old unsupported-target result;
// immutable build evidence is still required before reporting success.
func (s *Server) resumableManagedVerification(ctx context.Context, r releases.Record) bool {
	if r.BuildOnly || r.Mode != "deploy" || r.Number < 1 || r.Status.Phase != "built" || r.Status.Detail != legacyUnsupportedVerification || len(r.Before) == 0 {
		return false
	}
	missing := false
	for _, target := range r.Before {
		if target.UID != "" {
			continue
		}
		missing = true
		if !s.managedVerificationTarget(ctx, r.Job, target) {
			return false
		}
	}
	return missing
}

func (s *Server) managedVerificationTarget(ctx context.Context, job string, target releases.Target) bool {
	entry := s.cat.Lookup(target.Namespace, "deployment", target.Name)
	if entry.Kind != "deployment" || normalizeJobPath(entry.JenkinsJob) != normalizeJobPath(job) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d, err := s.clientset.AppsV1().Deployments(target.Namespace).Get(ctx, target.Name, metav1.GetOptions{})
	return err == nil && d.Labels["app.kubernetes.io/managed-by"] == "k3s-ops" && len(d.Spec.Template.Spec.Containers) == 1
}

// A missing before-snapshot cannot prove which version this build deployed.
// Recover that evidence from this exact Jenkins build's archived immutable image,
// never from Pod health alone or by inventing a pre-deployment snapshot.
func (s *Server) verifyDeferredArtifact(ctx context.Context, r releases.Record, current releases.Target) error {
	entry := s.cat.Lookup(current.Namespace, "deployment", current.Name)
	if entry.Kind != "deployment" || normalizeJobPath(entry.JenkinsJob) != normalizeJobPath(r.Job) || normalizeJobPath(r.ExecutionJob) != normalizeJobPath(r.Job) {
		return fmt.Errorf("流水线与目标不一致")
	}
	d, err := s.clientset.AppsV1().Deployments(current.Namespace).Get(ctx, current.Name, metav1.GetOptions{})
	if err != nil || d.Labels["app.kubernetes.io/managed-by"] != "k3s-ops" || len(d.Spec.Template.Spec.Containers) != 1 {
		return fmt.Errorf("不是受影响的托管应用")
	}
	a, err := s.jenkins.ApplicationArtifact(r.ExecutionJob, r.Number)
	if err != nil {
		return err
	}
	parts := strings.Split(a.Image, "@")
	if len(parts) != 2 || !digestRE.MatchString(parts[1]) || a.Repository != parts[0] || a.Image != current.Image || current.Digest != parts[1] || a.Branch == "" || !regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`).MatchString(a.Commit) {
		return fmt.Errorf("归档镜像与当前运行摘要不一致")
	}
	if a.ReleaseID != r.ID && !regexp.MustCompile(fmt.Sprintf(`^jenkins-%d-[0-9]{10,16}$`, r.Number)).MatchString(a.ReleaseID) {
		return fmt.Errorf("归档构建编号不一致")
	}
	tag := fmt.Sprintf(`^%s:b%d-%s-[0-9]{10,16}-%s$`, regexp.QuoteMeta(a.Repository), r.Number, regexp.QuoteMeta(current.Namespace), a.Commit[:12])
	if !regexp.MustCompile(tag).MatchString(a.Tag) {
		return fmt.Errorf("归档版本与构建和环境不一致")
	}
	return nil
}
