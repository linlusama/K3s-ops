package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// The server operator approves shared connections. A namespace resource or a
// request body cannot grant additional Secret access to newly created apps.
func applicationEnvironmentDefaults() (map[string][]appdeploy.Env, error) {
	profiles := map[string][]appdeploy.Env{}
	raw := os.Getenv("K3SOPS_APPDEPLOY_ENV_DEFAULTS")
	if raw == "" {
		return profiles, nil
	}
	if err := json.Unmarshal([]byte(raw), &profiles); err != nil {
		return nil, fmt.Errorf("应用环境默认配置的格式无效")
	}
	for namespace, fields := range profiles {
		seen := map[string]bool{}
		for _, field := range fields {
			if seen[field.Name] || !validApplicationEnvironmentDefault(field) {
				return nil, fmt.Errorf("命名空间 %s 的应用环境默认配置无效", namespace)
			}
			seen[field.Name] = true
		}
	}
	return profiles, nil
}

func validApplicationEnvironmentDefault(field appdeploy.Env) bool {
	if !appdeploy.MiddlewareEnvironmentKey(field.Name) || strings.HasPrefix(field.Name, "NACOS_") {
		return false
	}
	if strings.HasPrefix(field.Name, "DB_") && field.Name != "DB_HOST" && field.Name != "DB_PORT" {
		return false
	}
	sensitive := strings.HasSuffix(field.Name, "_PASSWORD") || strings.HasSuffix(field.Name, "_TOKEN") || strings.Contains(field.Name, "_ACCESS_KEY")
	if sensitive && field.Source != "secret" {
		return false
	}
	switch field.Source {
	case "value":
		return field.Resource == "" && field.Key == "" && strings.TrimSpace(field.Value) != "" &&
			!strings.ContainsAny(field.Value, "\r\n\x00")
	case "secret", "configmap":
		return field.Value == "" && field.Resource != appdeploy.MiddlewareOptionalEnvironmentConfigMap &&
			len(validation.IsDNS1123Subdomain(field.Resource)) == 0 && len(validation.IsConfigMapKey(field.Key)) == 0
	default:
		return false
	}
}

func defaultApplicationNacosBinding(spec appdeploy.Spec, platformAllowed bool) *appdeploy.NacosBinding {
	if spec.Nacos == nil {
		return nil
	}
	binding := *spec.Nacos
	binding.Configs = slices.Clone(binding.Configs)
	if binding.Profile == "" {
		binding.Profile = spec.Namespace + "-" + spec.Business
	}
	profiles := applicationNacosProfiles()
	profile, ok := profiles[binding.Profile]
	if ok && profile.Namespace == spec.Namespace && profile.Business == spec.Business {
		for i := range binding.Configs {
			if binding.Configs[i].Group == "" {
				binding.Configs[i].Group = applicationNacosDefaultGroup(profiles, profile, platformAllowed)
			}
		}
	}
	if binding.ServiceName == "" {
		binding.ServiceName = spec.Name
	}
	if binding.Mode == "" {
		binding.Mode = "spring-import"
	}
	return &binding
}

func validateNewApplicationNacosNamespace(spec appdeploy.Spec) error {
	profile, ok := applicationNacosProfiles()[spec.Nacos.Profile]
	if ok && profile.Namespace == spec.Namespace && profile.Tenant != spec.Namespace {
		return fmt.Errorf("新建应用需要与 Kubernetes 命名空间 %s 同名的 Nacos 命名空间", spec.Namespace)
	}
	return nil
}

func validateNewApplicationNacosChoice(spec appdeploy.Spec) error {
	if appdeploy.ApplicationType(spec) != "backend" || spec.Nacos != nil || spec.NacosDisabled {
		return nil
	}
	for _, profile := range applicationNacosProfiles() {
		if profile.Namespace == spec.Namespace && profile.Tenant == spec.Namespace &&
			profile.Business == spec.Business && profile.validateGroupPolicy() == nil {
			return fmt.Errorf("请在「配置中心与注册中心」填写 Nacos Data ID，或明确关闭 Nacos 接入。若页面未显示该选项，请刷新后重新预览")
		}
	}
	return nil
}

func explicitApplicationEnvironment(fields, defaults []appdeploy.Env) []appdeploy.Env {
	return slices.DeleteFunc(slices.Clone(fields), func(field appdeploy.Env) bool {
		blank := field.Source == "value" && strings.TrimSpace(field.Value) == ""
		return (blank || appdeploy.MiddlewareEnvironmentPresetField(field)) &&
			slices.ContainsFunc(defaults, func(def appdeploy.Env) bool { return def.Name == field.Name })
	})
}

func (s *Server) resolveApplicationEnvironmentDefaults(ctx context.Context, spec appdeploy.Spec, defaults []appdeploy.Env) ([]appdeploy.Env, error) {
	if defaults == nil {
		return nil, nil
	}
	applied := make([]appdeploy.Env, 0, len(defaults))
	secrets := map[string]*corev1.Secret{}
	configs := map[string]*corev1.ConfigMap{}
	for _, def := range defaults {
		if slices.ContainsFunc(spec.Env, func(field appdeploy.Env) bool { return field.Name == def.Name }) {
			continue
		}
		var usable bool
		switch def.Source {
		case "value":
			usable = true
		case "secret":
			if secrets[def.Resource] == nil {
				secrets[def.Resource], _ = s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, def.Resource, metav1.GetOptions{})
			}
			secret := secrets[def.Resource]
			usable = secret != nil && secret.Type == corev1.SecretTypeOpaque && strings.TrimSpace(string(secret.Data[def.Key])) != ""
		case "configmap":
			if configs[def.Resource] == nil {
				configs[def.Resource], _ = s.clientset.CoreV1().ConfigMaps(spec.Namespace).Get(ctx, def.Resource, metav1.GetOptions{})
			}
			config := configs[def.Resource]
			usable = config != nil && strings.TrimSpace(config.Data[def.Key]) != ""
		}
		if !usable {
			return nil, fmt.Errorf("命名空间 %s 的默认变量 %s 无法解析，请核对资源 %s 及其键 %s", spec.Namespace, def.Name, def.Resource, def.Key)
		}
		applied = append(applied, def)
	}
	return applied, nil
}
