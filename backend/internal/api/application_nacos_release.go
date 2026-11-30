package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Refresh managed jobs at the publish entry too, so old jobs receive the same
// artifact checks and connection baseline as newly generated pipelines.
func (s *Server) prepareManagedRelease(ctx context.Context, e catalog.Entry, job string, buildOnly bool) error {
	if e.Kind != "deployment" {
		return nil
	}
	workload, err := s.clientset.AppsV1().Deployments(e.Namespace).Get(ctx, e.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("无法读取发布目标")
	}
	if workload.Labels["app.kubernetes.io/managed-by"] != "k3s-ops" {
		return nil
	}
	if workload.Labels["k3s-ops.io/business"] != e.BusinessGroup {
		return fmt.Errorf("发布目标的业务归属不一致")
	}
	raw, exists, err := s.jenkins.Config(job)
	if err != nil || !exists {
		return fmt.Errorf("无法读取托管流水线")
	}
	spec := appdeploy.Spec{Namespace: e.Namespace, Kind: e.Kind, Name: e.Name, Business: e.BusinessGroup}
	manifest, err := appdeploy.ReadManagedManifest(raw, spec)
	if err != nil {
		return fmt.Errorf("无法核对托管发布配置: %w", err)
	}
	settings, err := appdeploy.ManifestSettings(manifest)
	if err != nil {
		return err
	}
	spec.Port = settings.Port
	runtimeSettings, err := appdeploy.ReadRuntimeSettings(manifest)
	if err != nil {
		return err
	}
	for _, variable := range runtimeSettings.Env {
		if !appdeploy.ManagedNacosVariable(variable.Name) && variable.Name != "SERVER_PORT" {
			spec.Env = append(spec.Env, variable)
		}
	}
	if settings.Nacos != nil {
		spec.Nacos = &settings.Nacos.Binding
		if !buildOnly {
			var runtime appdeploy.NacosPlan
			if annotation := workload.Spec.Template.Annotations["k3s-ops.io/nacos"]; annotation != "" {
				if json.Unmarshal([]byte(annotation), &runtime) != nil {
					return fmt.Errorf("当前 Nacos 绑定不可读取")
				}
			}
			existing := runtime.Binding.Profile == spec.Nacos.Profile && runtime.Binding.ServiceName == spec.Nacos.ServiceName
			target, _, err := s.resolveDeploymentNacosTarget(ctx, spec, existing)
			if err != nil {
				return err
			}
			manifest, err = appdeploy.UpdateNacosManifest(manifest, spec, target)
			if err != nil {
				return err
			}
		}
	}
	next, err := appdeploy.ReplaceManagedManifest(raw, spec, manifest)
	if err != nil {
		return err
	}
	next, err = appdeploy.UpgradeManagedMavenBuild(next, spec)
	if err != nil {
		return err
	}
	next, err = appdeploy.UpgradeManagedEnvironmentPersistence(next, spec)
	if err != nil {
		return err
	}
	next, err = appdeploy.UpgradeManagedFrontendNodeVersion(next, spec)
	if err != nil {
		return err
	}
	if next == raw {
		return nil
	}
	script, err := appdeploy.PipelineScript(next)
	if err != nil {
		return err
	}
	if err = s.jenkins.ValidatePipeline(script); err != nil {
		return fmt.Errorf("发布配置校验失败")
	}
	if err = s.jenkins.Idle(job); err != nil {
		return fmt.Errorf("流水线已有运行或排队任务，请完成后再发布")
	}
	backup := filepath.Join(s.cfg.DataDir, "nacos-pipeline-upgrades", hashJSON([]any{job, raw}))
	if err = os.MkdirAll(backup, 0700); err != nil {
		return fmt.Errorf("无法备份原发布配置")
	}
	if err = os.WriteFile(filepath.Join(backup, "config.xml"), []byte(raw), 0600); err != nil {
		return fmt.Errorf("无法备份原发布配置")
	}
	if err = s.jenkins.UpdatePipelineConfig(job, raw, next); err != nil {
		return fmt.Errorf("发布配置同步失败: %w", err)
	}
	if s.audit != nil {
		s.audit.Record(audit.Entry{Actor: "system", Action: "jenkins.release.refresh", Target: job, Namespace: e.Namespace, Summary: "同步 Maven 产物检查与当前业务 Nacos 发布配置", Result: "ok"})
	}
	return nil
}
