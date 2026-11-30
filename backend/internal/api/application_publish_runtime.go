package api

import (
	"context"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func (s *Server) validatePublishRuntimeReferences(c *gin.Context, state applicationPublishConfiguration, settings appdeploy.PublishSettings) (int, error) {
	r := settings.Runtime
	if r == nil {
		return 200, nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	entry := s.cat.Lookup(state.Namespace, state.Kind, state.Name)
	if entry.MaxReplicas > 0 && (int(r.Replicas) > entry.MaxReplicas || int(r.Replicas) < entry.MinReplicas) {
		return 409, fmt.Errorf("业务台账允许的副本范围为 %d–%d", entry.MinReplicas, entry.MaxReplicas)
	}
	if entry.MultiInstance == "single-only" && r.Replicas > 1 {
		return 409, fmt.Errorf("此应用在台账中设置为单实例，不能发布多个副本")
	}
	view := s.forRequest(c)
	previous := map[string]bool{}
	if state.Settings.Runtime != nil {
		for _, e := range state.Settings.Runtime.Env {
			previous[e.Source+"/"+e.Resource+"/"+e.Key] = true
		}
	}
	for _, e := range r.Env {
		if e.Source == "value" {
			continue
		}
		if (state.Namespace == "dev" || state.Namespace == "test-b") && appdeploy.MiddlewareEnvironmentPresetField(e) {
			continue // Reserved empty presets intentionally have no key to resolve.
		}
		kind := "configmap"
		if e.Source == "secret" {
			kind = "secret"
		}
		if view.scope != nil && !previous[e.Source+"/"+e.Resource+"/"+e.Key] && !view.scope.allowed(kind, state.Namespace, e.Resource) {
			return 403, fmt.Errorf("环境变量 %s 引用的资源不在当前业务授权范围内", e.Name)
		}
		if e.Source == "configmap" {
			v, err := s.clientset.CoreV1().ConfigMaps(state.Namespace).Get(ctx, e.Resource, metav1.GetOptions{})
			if err != nil {
				return 409, fmt.Errorf("ConfigMap %s 不可用", e.Resource)
			}
			if _, ok := v.Data[e.Key]; !ok {
				return 409, fmt.Errorf("ConfigMap %s 缺少键 %s", e.Resource, e.Key)
			}
		} else {
			v, err := s.clientset.CoreV1().Secrets(state.Namespace).Get(ctx, e.Resource, metav1.GetOptions{})
			if err != nil {
				return 409, fmt.Errorf("Secret %s 不可用", e.Resource)
			}
			if v.Type == corev1.SecretTypeServiceAccountToken {
				return 403, fmt.Errorf("不能使用集群服务账号令牌作为应用环境变量")
			}
			if _, ok := v.Data[e.Key]; !ok {
				return 409, fmt.Errorf("Secret %s 缺少指定键", e.Resource)
			}
		}
	}
	oldPulls := map[string]bool{}
	if state.Settings.Runtime != nil {
		for _, name := range state.Settings.Runtime.ImagePullSecrets {
			oldPulls[name] = true
		}
	}
	profile := applicationBuildProfiles()[state.Business]
	for _, name := range r.ImagePullSecrets {
		if view.scope != nil && !oldPulls[name] && name != profile.ImagePullSecret && !view.scope.allowed("secret", state.Namespace, name) {
			return 403, fmt.Errorf("镜像拉取 Secret 不在当前业务授权范围内")
		}
		v, err := s.clientset.CoreV1().Secrets(state.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || v.Type != corev1.SecretTypeDockerConfigJson && v.Type != corev1.SecretTypeDockercfg {
			return 409, fmt.Errorf("镜像拉取 Secret 不存在或类型不正确")
		}
	}
	if r.StorageClass != "" && (!state.RuntimeExists || r.StorageClass != state.Settings.Runtime.StorageClass) {
		if _, err := s.clientset.StorageV1().StorageClasses().Get(ctx, r.StorageClass, metav1.GetOptions{}); err != nil {
			return 409, fmt.Errorf("StorageClass 不可用")
		}
	}
	return 200, nil
}
