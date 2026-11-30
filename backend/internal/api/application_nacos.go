package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/nacos"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type applicationNacosProfile struct {
	Business       string   `json:"business"`
	Namespace      string   `json:"namespace"`
	Instance       string   `json:"instance"`
	ServerAddr     string   `json:"serverAddr"`
	Tenant         string   `json:"tenant"`
	Group          string   `json:"group"`
	DiscoveryGroup string   `json:"discoveryGroup,omitempty"`
	MetadataGroup  string   `json:"metadataGroup,omitempty"`
	MetadataType   string   `json:"metadataType,omitempty"`
	ConfigGroups   []string `json:"configGroups"`
	Secret         string   `json:"secret"`
	UsernameKey    string   `json:"usernameKey"`
	PasswordKey    string   `json:"passwordKey"`
}

func (p applicationNacosProfile) discoveryGroup() string {
	if p.DiscoveryGroup != "" {
		return p.DiscoveryGroup
	}
	return p.Group
}

func (p applicationNacosProfile) metadataGroup() string {
	if p.MetadataGroup != "" {
		return p.MetadataGroup
	}
	return appdeploy.NacosMetadataGroup(p.Business)
}

func (p applicationNacosProfile) validateGroupPolicy() error {
	if p.MetadataType != "" && p.MetadataType != "local" {
		return fmt.Errorf("当前 Nacos 权限隔离策略仅支持 local 应用元数据模式")
	}
	if !appdeploy.ValidNacosGroup(p.Group) || !appdeploy.ValidNacosGroup(p.discoveryGroup()) {
		return fmt.Errorf("Nacos 配置或服务发现分组无效")
	}
	_, err := appdeploy.EffectiveNacosMetadataGroup(p.Business, &appdeploy.NacosTarget{DiscoveryGroup: p.DiscoveryGroup, MetadataGroup: p.MetadataGroup})
	if err != nil {
		return err
	}
	if p.metadataGroup() == p.Group || slices.Contains(p.ConfigGroups, p.metadataGroup()) {
		return fmt.Errorf("RPC 技术元数据不能使用业务配置分组")
	}
	return nil
}

func applicationNacosProfiles() map[string]applicationNacosProfile {
	out := map[string]applicationNacosProfile{}
	if json.Unmarshal([]byte(os.Getenv("K3SOPS_APPNACOS_PROFILES")), &out) != nil {
		return map[string]applicationNacosProfile{}
	}
	return out
}
func (s *Server) publicNacosProfiles(user string) []map[string]any {
	out := []map[string]any{}
	profiles := applicationNacosProfiles()
	ids := []string{}
	for id := range profiles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	grant := s.userScope(user)
	platformAllowed := grant.AllowsApplication("dev", "platform", "backend")
	for _, id := range ids {
		p := profiles[id]
		if grant.Allows(p.Namespace, p.Business) && p.validateGroupPolicy() == nil {
			defaultGroup := applicationNacosDefaultGroup(profiles, p, platformAllowed)
			configGroups := slices.Clone(p.ConfigGroups)
			if !slices.Contains(configGroups, defaultGroup) {
				configGroups = append(configGroups, defaultGroup)
			}
			out = append(out, map[string]any{"id": id, "business": p.Business, "namespace": p.Namespace, "instance": p.Instance, "serverAddr": p.ServerAddr, "tenant": p.Tenant, "group": p.Group, "discoveryGroup": p.discoveryGroup(), "metadataGroup": p.metadataGroup(), "metadataType": p.MetadataType, "configGroups": configGroups, "defaultConfigGroup": defaultGroup})
		}
	}
	return out
}
func (s *Server) nacosApplicationClient(ctx context.Context, p applicationNacosProfile) (*nacos.Instance, error) {
	inst, err := s.nacos.Get(p.Instance)
	if err != nil {
		return nil, fmt.Errorf("Nacos 实例尚未接入平台")
	}
	secret, err := s.clientset.CoreV1().Secrets(p.Namespace).Get(ctx, p.Secret, metav1.GetOptions{})
	if err != nil || secret.Type == corev1.SecretTypeServiceAccountToken {
		return nil, fmt.Errorf("Nacos 应用凭据不可用")
	}
	if len(secret.Data[p.UsernameKey]) == 0 || len(secret.Data[p.PasswordKey]) == 0 {
		return nil, fmt.Errorf("Nacos 应用凭据缺少账号或密码")
	}
	return nacos.NewInstance(inst.ID, inst.Version, inst.BaseURL, string(secret.Data[p.UsernameKey]), string(secret.Data[p.PasswordKey])), nil
}
func (s *Server) deploymentNacosTarget(ctx context.Context, spec appdeploy.Spec) (*appdeploy.NacosTarget, int, error) {
	if spec.Nacos != nil {
		if err := validateNewApplicationNacosNamespace(spec); err != nil {
			return nil, 409, err
		}
	}
	return s.resolveDeploymentNacosTarget(ctx, spec, false)
}

func deploymentNacosProfile(spec appdeploy.Spec) (applicationNacosProfile, error) {
	profiles := applicationNacosProfiles()
	profile, ok := profiles[spec.Nacos.Profile]
	if !ok || profile.Business != spec.Business || profile.Namespace != spec.Namespace {
		return applicationNacosProfile{}, fmt.Errorf("Nacos 连接不属于所选业务与命名空间")
	}
	if err := profile.validateGroupPolicy(); err != nil {
		return applicationNacosProfile{}, err
	}
	_, hasDevPlatformOwner := devPlatformConfigOwner(profiles, profile)
	for _, ref := range spec.Nacos.Configs {
		if !slices.Contains(profile.ConfigGroups, ref.Group) && !(hasDevPlatformOwner && ref.Group == appdeploy.DevPlatformConfigGroup) {
			return applicationNacosProfile{}, fmt.Errorf("Nacos 配置分组不在当前业务连接的授权范围")
		}
	}
	return profile, nil
}

func checksDatabaseEnvironment(namespace string) bool {
	return namespace == "dev" || namespace == "test-b"
}

func readDeploymentNacosConfigs(ctx context.Context, profile applicationNacosProfile, getConfig func(context.Context, string, string, string) (string, error), binding appdeploy.NacosBinding) (map[string]string, []string, int, error) {
	hashes := map[string]string{}
	required := map[string]bool{}
	for _, ref := range binding.Configs {
		content, err := getConfig(ctx, profile.Tenant, ref.Group, ref.DataID)
		if ctx.Err() != nil {
			return nil, nil, 503, fmt.Errorf("Nacos 配置预检超时")
		}
		if err != nil {
			var response *nacos.HTTPError
			if errors.As(err, &response) {
				switch response.StatusCode {
				case 404:
					return nil, nil, 409, fmt.Errorf("Nacos 配置 %s / %s 不存在（命名空间 %s）", ref.Group, ref.DataID, profile.Tenant)
				case 401, 403:
					return nil, nil, 409, fmt.Errorf("应用账号无法读取 Nacos 配置 %s / %s（命名空间 %s）", ref.Group, ref.DataID, profile.Tenant)
				}
			}
			return nil, nil, 503, fmt.Errorf("无法读取 Nacos 配置 %s / %s，请检查连接后重试", ref.Group, ref.DataID)
		}
		format := appdeploy.NacosConfigFormat(ref.DataID, binding.FileExtension)
		if err := appdeploy.ValidateNacosConfigContent(content, format); err != nil {
			return nil, nil, 409, fmt.Errorf("Nacos 配置 %s / %s（命名空间 %s）：%w", ref.Group, ref.DataID, profile.Tenant, err)
		}
		hash := sha256.Sum256([]byte(content))
		hashes[ref.Group+"/"+ref.DataID] = hex.EncodeToString(hash[:])
		if checksDatabaseEnvironment(profile.Namespace) {
			for _, name := range appdeploy.RequiredDatabaseEnvironment(content, format) {
				required[name] = true
			}
		}
	}
	names := make([]string, 0, len(required))
	for name := range required {
		names = append(names, name)
	}
	sort.Strings(names)
	return hashes, names, 200, nil
}

func (s *Server) handleDeploymentEnvironmentRequirements(c *gin.Context) {
	var spec appdeploy.Spec
	if err := c.ShouldBindJSON(&spec); err != nil || spec.Nacos == nil {
		Fail(c, 400, "请选择 Nacos 配置")
		return
	}
	if !s.deploymentScopeForRequest(c, spec) {
		Fail(c, 403, "业务或命名空间不在当前角色授权范围内")
		return
	}
	spec.Nacos = defaultApplicationNacosBinding(spec, s.accessScope(c).AllowsApplication("dev", "platform", "backend"))
	if err := s.authorizeDevPlatformConfigs(c, spec, nil); err != nil {
		Fail(c, 403, "%s", err)
		return
	}
	if err := validateNewApplicationNacosNamespace(spec); err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	if err := appdeploy.ValidateNacosConfigRefs(*spec.Nacos); err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	profile, err := deploymentNacosProfile(spec)
	if err != nil {
		Fail(c, 403, "%s", err)
		return
	}
	if !spec.Nacos.Config || !checksDatabaseEnvironment(spec.Namespace) {
		s.OK(c, gin.H{"required": []string{}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	client, err := s.nacosApplicationClient(ctx, profile)
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	getConfig := client.GetConfigContext
	if !slices.Contains(profile.ConfigGroups, appdeploy.DevPlatformConfigGroup) &&
		slices.ContainsFunc(spec.Nacos.Configs, func(r appdeploy.NacosConfigRef) bool { return r.Group == appdeploy.DevPlatformConfigGroup }) {
		owner, _ := devPlatformConfigOwner(applicationNacosProfiles(), profile)
		ownerClient, err := s.nacosApplicationClient(ctx, owner)
		if err != nil {
			Fail(c, 409, "%s", err)
			return
		}
		getConfig = func(ctx context.Context, tenant, group, id string) (string, error) {
			if group == appdeploy.DevPlatformConfigGroup {
				return ownerClient.GetConfigContext(ctx, tenant, group, id)
			}
			return client.GetConfigContext(ctx, tenant, group, id)
		}
	}
	_, names, status, err := readDeploymentNacosConfigs(ctx, profile, getConfig, *spec.Nacos)
	if err != nil {
		Fail(c, status, "%s", err)
		return
	}
	s.OK(c, gin.H{"required": names, "databasePreset": s.deploymentDatabasePreset(c, ctx, spec.Namespace, names)})
}

func (s *Server) resolveDeploymentNacosTarget(ctx context.Context, spec appdeploy.Spec, existingBinding bool) (*appdeploy.NacosTarget, int, error) {
	if spec.Nacos == nil {
		return nil, 200, nil
	}
	p, err := deploymentNacosProfile(spec)
	if err != nil {
		return nil, 403, err
	}
	client, err := s.nacosApplicationClient(ctx, p)
	if err != nil {
		return nil, 409, err
	}
	inst, _ := s.nacos.Get(p.Instance)
	spaces, err := inst.Namespaces()
	if err != nil {
		return nil, 503, fmt.Errorf("无法连接 Nacos 或读取命名空间")
	}
	found := false
	for _, space := range spaces {
		found = found || space.NamespaceID == p.Tenant
	}
	if !found {
		return nil, 409, fmt.Errorf("Nacos 命名空间未创建或已被删除")
	}
	if err := s.prepareApplicationNacosAccess(ctx, p, client, spec.Nacos.ServiceName, spec.Nacos.Configs...); err != nil {
		return nil, 409, err
	}
	hashes, requiredNames, status, err := readDeploymentNacosConfigs(ctx, p, client.GetConfigContext, *spec.Nacos)
	if err != nil {
		return nil, status, err
	}
	if err := s.validateRequiredDatabaseEnvironment(ctx, spec, requiredNames); err != nil {
		return nil, 409, err
	}
	if spec.Nacos.Discovery {
		hosts, err := client.NamingInstances(p.Tenant, p.discoveryGroup(), spec.Nacos.ServiceName)
		if err != nil {
			return nil, 409, fmt.Errorf("Nacos 注册分组连接或应用权限检查失败")
		}
		if len(hosts) > 0 && !existingBinding {
			return nil, 409, fmt.Errorf("Nacos 中已有同名注册服务，请更换服务名，避免合并到其他应用")
		}
	}
	return &appdeploy.NacosTarget{Instance: p.Instance, ServerAddr: p.ServerAddr, Tenant: p.Tenant, Group: p.Group, DiscoveryGroup: p.DiscoveryGroup, Secret: p.Secret, UsernameKey: p.UsernameKey, PasswordKey: p.PasswordKey, ConfigHashes: hashes, MetadataGroup: p.metadataGroup(), MetadataType: p.MetadataType, RequiredEnv: requiredNames}, 200, nil
}
func (s *Server) verifyApplicationNacos(ctx context.Context, j *jobstore.Job, selector string) (bool, string) {
	raw, exists := j.Params["nacos"]
	if !exists {
		return true, ""
	}
	b, err := json.Marshal(raw)
	var plan appdeploy.NacosPlan
	if err != nil || json.Unmarshal(b, &plan) != nil {
		return false, "Nacos 发布记录无效"
	}
	p, ok := applicationNacosProfiles()[plan.Binding.Profile]
	business, _ := j.Params["business"].(string)
	if !ok || p.Namespace != j.Namespace || p.Business != business || p.Instance != plan.Target.Instance || p.Tenant != plan.Target.Tenant || p.Group != plan.Target.Group || p.ServerAddr != plan.Target.ServerAddr || p.Secret != plan.Target.Secret {
		return false, "Nacos 连接发生变化，请核对绑定"
	}
	if err := p.validateGroupPolicy(); err != nil {
		return false, "Nacos 连接分组策略无效"
	}
	if _, err := appdeploy.EffectiveNacosMetadataGroup(business, &plan.Target); err != nil {
		return false, err.Error()
	}
	// Old persisted plans continue checking their actual recorded registration
	// group. Only an explicitly updated/new binding opts into shared discovery.
	if plan.Target.DiscoveryGroup != "" && (plan.Target.DiscoveryGroup != p.discoveryGroup() || plan.Target.MetadataGroup != p.metadataGroup()) {
		return false, "Nacos 服务发现策略发生变化，请重新核对绑定"
	}
	if plan.Target.MetadataType != "" && plan.Target.MetadataType != p.MetadataType {
		return false, "Nacos 应用元数据模式与当前连接策略不一致"
	}
	client, err := s.nacosApplicationClient(ctx, p)
	if err != nil {
		return false, err.Error()
	}
	for _, ref := range plan.Binding.Configs {
		if ctx.Err() != nil {
			return false, "Nacos 配置核对超时"
		}
		if _, err := client.GetConfig(p.Tenant, ref.Group, ref.DataID); err != nil {
			return false, "Nacos 配置已不可读取：" + ref.Group + " / " + ref.DataID
		}
	}
	parts := []string{}
	if plan.Binding.Config {
		parts = append(parts, "Nacos 配置可读取")
	}
	if plan.Binding.Discovery {
		pods, err := s.clientset.CoreV1().Pods(j.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return false, "等待 Pod 地址同步"
		}
		ips := appdeploy.PodReadyIPs(pods.Items)
		expected := parseIntSafe(fmt.Sprint(j.Params["replicas"]))
		if len(ips) != expected {
			return false, "等待全部当前 Pod 就绪后核对 Nacos 注册"
		}
		hosts, err := client.NamingInstances(p.Tenant, appdeploy.NacosDiscoveryGroup(&plan.Target), plan.Binding.ServiceName)
		if err != nil {
			return false, "无法查询 Nacos 注册状态"
		}
		port := parseIntSafe(fmt.Sprint(j.Params["port"]))
		registered := 0
		for _, ip := range ips {
			for _, host := range hosts {
				if host.IP == ip && host.Port == port && host.Healthy && host.Enabled {
					registered++
					break
				}
			}
		}
		if registered != expected {
			return false, fmt.Sprintf("等待 Nacos 健康注册：%d / %d 个当前 Pod", registered, expected)
		}
		parts = append(parts, fmt.Sprintf("Nacos 健康注册 %d / %d", registered, expected))
	}
	return true, strings.Join(parts, "；")
}

// Subsequent Jenkins releases of a managed Deployment use its recorded binding.
func (s *Server) verifyReleaseNacos(ctx context.Context, namespace, name string) (bool, string) {
	d, err := s.clientset.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return false, "无法读取 Nacos 运行绑定"
	}
	raw := d.Spec.Template.Annotations["k3s-ops.io/nacos"]
	if raw == "" {
		return true, ""
	}
	if d.Spec.Replicas == nil || len(d.Spec.Template.Spec.Containers) != 1 {
		return false, "Nacos 应用运行配置不完整"
	}
	port := int32(0)
	for _, p := range d.Spec.Template.Spec.Containers[0].Ports {
		if p.Name == "http" {
			port = p.ContainerPort
			break
		}
	}
	j := &jobstore.Job{Namespace: namespace, Params: map[string]any{"business": d.Labels["k3s-ops.io/business"], "replicas": *d.Spec.Replicas, "port": port, "nacos": json.RawMessage(raw)}}
	return s.verifyApplicationNacos(ctx, j, metav1.FormatLabelSelector(d.Spec.Selector))
}
