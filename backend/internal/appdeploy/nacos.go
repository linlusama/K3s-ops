package appdeploy

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const DevPlatformConfigGroup = "PLATFORM_GROUP"

type NacosConfigRef struct {
	DataID string `json:"dataId"`
	Group  string `json:"group"`
}
type NacosBinding struct {
	Profile       string           `json:"profile"`
	Mode          string           `json:"mode"`
	FileExtension string           `json:"fileExtension,omitempty"`
	Config        bool             `json:"config"`
	Discovery     bool             `json:"discovery"`
	ServiceName   string           `json:"serviceName"`
	Configs       []NacosConfigRef `json:"configs"`
}
type NacosTarget struct {
	Instance       string            `json:"instance"`
	ServerAddr     string            `json:"serverAddr"`
	Tenant         string            `json:"tenant"`
	Group          string            `json:"group"`
	DiscoveryGroup string            `json:"discoveryGroup,omitempty"`
	Secret         string            `json:"secret"`
	UsernameKey    string            `json:"usernameKey"`
	PasswordKey    string            `json:"passwordKey"`
	ConfigHashes   map[string]string `json:"configHashes"`
	RequiredEnv    []string          `json:"requiredEnv,omitempty"`
	MetadataGroup  string            `json:"metadataGroup,omitempty"`
	MetadataType   string            `json:"metadataType,omitempty"`
}

func NacosMetadataGroup(business string) string { return "K3SOPS_RPC_" + strings.ToUpper(business) }

// Empty discoveryGroup is the historical binding format. Its recorded group
// stays authoritative, so deploying platform changes does not move old Pods.
func NacosDiscoveryGroup(target *NacosTarget) string {
	if target == nil {
		return ""
	}
	if target.DiscoveryGroup != "" {
		return target.DiscoveryGroup
	}
	return target.Group
}

func ValidNacosGroup(group string) bool { return nacosNameRE.MatchString(group) }

// Explicit server policies may share RPC technical metadata, never business
// configuration groups. Legacy targets keep their dedicated business group.
func EffectiveNacosMetadataGroup(business string, target *NacosTarget) (string, error) {
	group := NacosMetadataGroup(business)
	if target == nil || target.MetadataGroup == "" {
		return group, nil
	}
	if target.MetadataGroup == group {
		return group, nil
	}
	if target.DiscoveryGroup == "" || !ValidNacosGroup(target.MetadataGroup) || !strings.HasPrefix(target.MetadataGroup, "K3SOPS_RPC_") {
		return "", fmt.Errorf("RPC 元数据分组与当前连接策略不一致")
	}
	return target.MetadataGroup, nil
}

type NacosPlan struct {
	Binding NacosBinding `json:"binding"`
	Target  NacosTarget  `json:"target"`
}

var nacosNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,199}$`)

func validateNacos(s Spec) error {
	n := s.Nacos
	if n == nil {
		return nil
	}
	if s.NacosDisabled {
		return fmt.Errorf("Nacos 接入与关闭设置冲突")
	}
	if !nacosNameRE.MatchString(n.Profile) || (!n.Config && !n.Discovery) || (n.Mode != "spring-import" && n.Mode != "spring-bootstrap") || !nacosNameRE.MatchString(n.ServiceName) {
		return fmt.Errorf("请选择有效的 Nacos 连接、接入模式和服务名")
	}
	if n.Discovery && s.Port < 1 {
		return fmt.Errorf("服务注册需要有效的容器端口")
	}
	if err := ValidateNacosConfigRefs(*n); err != nil {
		return err
	}
	for _, e := range s.Env {
		if ManagedNacosVariable(e.Name) || e.Name == "SERVER_PORT" {
			return fmt.Errorf("环境变量 %s 与 Nacos 绑定冲突，请通过接入区域配置", e.Name)
		}
	}
	return nil
}

// ValidateNacosConfigRefs also supports inspecting a draft before it is ready for deployment.
func ValidateNacosConfigRefs(n NacosBinding) error {
	if n.FileExtension != "" && n.FileExtension != "yaml" && n.FileExtension != "properties" {
		return fmt.Errorf("无后缀 Data ID 的格式请选择 YAML 或 Properties")
	}
	if n.Config && (len(n.Configs) == 0 || len(n.Configs) > 20) {
		return fmt.Errorf("Nacos 配置中心需要选择 1–20 个 Data ID")
	}
	if !n.Config && len(n.Configs) > 0 {
		return fmt.Errorf("关闭配置中心后请移除 Data ID")
	}
	seen := map[string]bool{}
	for _, c := range n.Configs {
		if strings.TrimSpace(c.DataID) == "" {
			return fmt.Errorf("请填写 Nacos 配置的 Data ID")
		}
		key := c.Group + "/" + c.DataID
		if !nacosNameRE.MatchString(c.DataID) || !nacosNameRE.MatchString(c.Group) || seen[key] {
			return fmt.Errorf("Nacos Data ID / Group 无效或重复")
		}
		seen[key] = true
	}
	return nil
}
func nacosEnv(s Spec, t *NacosTarget) ([]corev1.EnvVar, error) {
	if s.Nacos == nil {
		return nil, nil
	}
	if t == nil {
		return nil, fmt.Errorf("Nacos 连接尚未解析")
	}
	if t.MetadataType != "" && t.MetadataType != "local" {
		return nil, fmt.Errorf("当前 Nacos 权限隔离策略仅支持 local 应用元数据模式")
	}
	discoveryGroup := NacosDiscoveryGroup(t)
	if !ValidNacosGroup(discoveryGroup) {
		return nil, fmt.Errorf("服务发现分组无效")
	}
	metadataGroup, policyErr := EffectiveNacosMetadataGroup(s.Business, t)
	if policyErr != nil {
		return nil, policyErr
	}
	host, port, err := net.SplitHostPort(t.ServerAddr)
	if err != nil || host == "" || len(validation.IsDNS1123Subdomain(host)) > 0 || port != "8848" || !nacosNameRE.MatchString(t.Tenant) || !nacosNameRE.MatchString(t.Group) || len(validation.IsDNS1123Subdomain(t.Secret)) > 0 || t.Secret == "" || len(validation.IsConfigMapKey(t.UsernameKey)) > 0 || len(validation.IsConfigMapKey(t.PasswordKey)) > 0 || t.UsernameKey == "" || t.PasswordKey == "" {
		return nil, fmt.Errorf("服务器 Nacos 连接配置无效")
	}
	n := s.Nacos
	out := []corev1.EnvVar{}
	value := func(name, v string) { out = append(out, corev1.EnvVar{Name: name, Value: v}) }
	credential := func(name, key string) {
		out = append(out, corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: t.Secret}, Key: key}}})
	}
	value("SPRING_APPLICATION_NAME", n.ServiceName)
	value("SPRING_PROFILES_ACTIVE", s.Namespace)
	if s.Port > 0 {
		value("SERVER_PORT", strconv.Itoa(int(s.Port)))
	}
	// Canonical Spring relaxed-binding names plus the aliases used by our existing
	// application profiles. Every password remains a Secret reference.
	for _, name := range []string{"NACOS_SERVER", "NACOS_ADDRESS", "NACOS_SERVER_ADDR"} {
		value(name, t.ServerAddr)
	}
	value("NACOS_NAMESPACE", t.Tenant)
	value("NACOS_CONFIG_NAMESPACE", t.Tenant)
	value("NACOS_DISCOVERY_NAMESPACE", t.Tenant)
	value("NACOS_CONFIG_SERVER_ADDR", t.ServerAddr)
	value("NACOS_DISCOVERY_SERVER_ADDR", t.ServerAddr)
	credential("NACOS_USERNAME", t.UsernameKey)
	credential("NACOS_PASSWORD", t.PasswordKey)
	for _, channel := range []string{"CONFIG", "DISCOVERY"} {
		credential("NACOS_"+channel+"_USERNAME", t.UsernameKey)
		credential("NACOS_"+channel+"_PASSWORD", t.PasswordKey)
	}
	// Dubbo has its own connection properties. Spring Cloud's credentials do not
	// override hard-coded Dubbo addresses or application-specific credential aliases.
	// Keep passwords out of URLs and manifests; Kubernetes resolves Secret references.
	addressFor := func(group string) string {
		return "nacos://" + t.ServerAddr + "?namespace=" + url.QueryEscape(t.Tenant) + "&group=" + url.QueryEscape(group)
	}
	// Dubbo's legacy property resolver does not consistently apply relaxed
	// environment binding to config-center credentials. Explicit Spring property
	// keys also cover applications using private aliases such as trade.nacos.*.
	// These are placeholders, never credential values; Spring resolves them from
	// the Secret-backed NACOS_USERNAME / NACOS_PASSWORD at runtime.
	connection := func(group string) map[string]any {
		return map[string]any{"address": addressFor(group), "group": group, "username": "${NACOS_USERNAME}", "password": "${NACOS_PASSWORD}", "parameters": map[string]any{"namespace": t.Tenant, "username": "${NACOS_USERNAME}", "password": "${NACOS_PASSWORD}"}}
	}
	center := connection(t.Group)
	center["namespace"] = t.Tenant
	metadata := connection(metadataGroup)
	properties := map[string]any{"dubbo": map[string]any{"registry": connection(discoveryGroup), "config-center": center, "metadata-report": metadata}}
	if t.MetadataType != "" {
		// Dubbo 3.3.x remote app metadata uses a revision as its Nacos Group,
		// independently of metadata-report.group. Local introspection matches the
		// existing fleet and avoids wildcard grants over business configuration.
		properties["dubbo"].(map[string]any)["application"] = map[string]any{"metadata-type": t.MetadataType}
		value("DUBBO_APPLICATION_METADATA_TYPE", t.MetadataType)
		value("DUBBO_APPLICATION_METADATATYPE", t.MetadataType)
	}
	for _, item := range []struct{ prefix, group string }{{"DUBBO_REGISTRY_", discoveryGroup}, {"DUBBO_CONFIG_CENTER_", t.Group}, {"DUBBO_CONFIGCENTER_", t.Group}, {"DUBBO_METADATA_REPORT_", metadataGroup}, {"DUBBO_METADATAREPORT_", metadataGroup}} {
		prefix := item.prefix
		value(prefix+"ADDRESS", addressFor(item.group))
		value(prefix+"GROUP", item.group)
		value(prefix+"PARAMETERS_NAMESPACE", t.Tenant)
		credential(prefix+"USERNAME", t.UsernameKey)
		credential(prefix+"PASSWORD", t.PasswordKey)
	}
	value("DUBBO_CONFIG_CENTER_NAMESPACE", t.Tenant)
	value("DUBBO_CONFIGCENTER_NAMESPACE", t.Tenant)
	value("NACOS_CONFIG_ENABLED", strconv.FormatBool(n.Config))
	value("NACOS_DISCOVERY_ENABLED", strconv.FormatBool(n.Discovery))
	configGroup := t.Group
	if s.Namespace == "dev" && n.Config && len(n.Configs) > 0 && n.Configs[0].Group == DevPlatformConfigGroup {
		configGroup = DevPlatformConfigGroup
	}
	value("NACOS_CONFIG_GROUP", configGroup)
	value("NACOS_DISCOVERY_GROUP", discoveryGroup)
	for _, prefix := range []string{"SPRING_CLOUD_NACOS_", "SPRING_CLOUD_NACOS_CONFIG_", "SPRING_CLOUD_NACOS_DISCOVERY_"} {
		value(prefix+"SERVER_ADDR", t.ServerAddr)
		value(prefix+"SERVERADDR", t.ServerAddr)
		credential(prefix+"USERNAME", t.UsernameKey)
		credential(prefix+"PASSWORD", t.PasswordKey)
	}
	value("SPRING_CLOUD_NACOS_CONFIG_NAMESPACE", t.Tenant)
	value("SPRING_CLOUD_NACOS_DISCOVERY_NAMESPACE", t.Tenant)
	value("SPRING_CLOUD_NACOS_CONFIG_GROUP", configGroup)
	extension := n.FileExtension
	if extension == "" {
		extension = "yaml"
	}
	value("SPRING_CLOUD_NACOS_CONFIG_FILE_EXTENSION", extension)
	value("SPRING_CLOUD_NACOS_CONFIG_FILEEXTENSION", extension)
	value("NACOS_CONFIG_FILE_EXTENSION", extension)
	value("SPRING_CLOUD_NACOS_DISCOVERY_GROUP", discoveryGroup)
	value("SPRING_CLOUD_NACOS_CONFIG_ENABLED", strconv.FormatBool(n.Config))
	value("SPRING_CLOUD_NACOS_DISCOVERY_ENABLED", strconv.FormatBool(n.Discovery))
	value("SPRING_CLOUD_NACOS_DISCOVERY_REGISTER_ENABLED", strconv.FormatBool(n.Discovery))
	value("SPRING_CLOUD_NACOS_DISCOVERY_REGISTERENABLED", strconv.FormatBool(n.Discovery))
	if n.Discovery {
		value("SPRING_CLOUD_NACOS_DISCOVERY_SERVICE", n.ServiceName)
		value("SPRING_CLOUD_NACOS_DISCOVERY_PORT", strconv.Itoa(int(s.Port)))
		out = append(out, corev1.EnvVar{Name: "SPRING_CLOUD_NACOS_DISCOVERY_IP", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"}}})
	}
	if n.Config && len(n.Configs) > 0 {
		value("NACOS_CONFIG_DATA_ID", n.Configs[0].DataID)
		value("NACOS_DATA_ID", n.Configs[0].DataID)
	}
	if n.Config && n.Mode == "spring-import" {
		imports := []string{}
		for _, c := range n.Configs {
			imports = append(imports, "nacos:"+c.DataID+"?group="+url.QueryEscape(c.Group)+"&refreshEnabled=true")
		}
		value("SPRING_CONFIG_IMPORT", strings.Join(imports, ","))
		value("NACOS_CONFIG_IMPORT", strings.Join(imports, ","))
	}
	if n.Config && n.Mode == "spring-bootstrap" {
		value("SPRING_CLOUD_BOOTSTRAP_ENABLED", "true")
		configs := []map[string]any{}
		for _, c := range n.Configs {
			configs = append(configs, map[string]any{"data-id": c.DataID, "group": c.Group, "refresh": true})
		}
		properties["spring"] = map[string]any{"cloud": map[string]any{"nacos": map[string]any{"config": map[string]any{"extension-configs": configs}}}}
	}
	raw, _ := json.Marshal(properties)
	value("SPRING_APPLICATION_JSON", string(raw))
	return out, nil
}

func ManagedNacosVariable(name string) bool {
	if name == "DUBBO_APPLICATION_METADATA_TYPE" || name == "DUBBO_APPLICATION_METADATATYPE" {
		return true
	}
	for _, prefix := range []string{"DUBBO_REGISTRY_", "DUBBO_CONFIG_CENTER_", "DUBBO_CONFIGCENTER_", "DUBBO_METADATA_REPORT_", "DUBBO_METADATAREPORT_"} {
		for _, suffix := range []string{"ADDRESS", "GROUP", "PARAMETERS_NAMESPACE", "USERNAME", "PASSWORD", "NAMESPACE"} {
			if name == prefix+suffix {
				return true
			}
		}
	}
	return strings.HasPrefix(name, "SPRING_CLOUD_NACOS_") || strings.HasPrefix(name, "NACOS_") || name == "SPRING_APPLICATION_NAME" || name == "SPRING_PROFILES_ACTIVE" || name == "SPRING_CONFIG_IMPORT" || name == "SPRING_APPLICATION_JSON" || name == "SPRING_CLOUD_BOOTSTRAP_ENABLED"
}

func NacosEnvironment(s Spec, t *NacosTarget) ([]corev1.EnvVar, error) { return nacosEnv(s, t) }
func NacosMetadata(s Spec, t *NacosTarget) *NacosPlan {
	if s.Nacos == nil || t == nil {
		return nil
	}
	return &NacosPlan{Binding: *s.Nacos, Target: *t}
}
func nacosAnnotations(s Spec, t *NacosTarget) map[string]string {
	if p := NacosMetadata(s, t); p != nil {
		raw, _ := json.Marshal(p)
		return map[string]string{"k3s-ops.io/nacos": string(raw)}
	}
	return nil
}

// PodReadyIPs excludes old or unready instances from registration verification.
func PodReadyIPs(pods []corev1.Pod) []string {
	ips := []string{}
	for _, p := range pods {
		if p.DeletionTimestamp != nil || p.Status.PodIP == "" {
			continue
		}
		for _, condition := range p.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				ips = append(ips, p.Status.PodIP)
				break
			}
		}
	}
	return ips
}
