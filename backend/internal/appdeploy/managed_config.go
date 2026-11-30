package appdeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"

	"k3s-ops/backend/internal/jenkinsxml"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "k8s.io/apimachinery/pkg/util/json"
)

type ManifestConfiguration struct {
	Image    string
	Replicas int32
	Port     int32
	Nacos    *NacosPlan
}

func ManifestSettings(raw []byte) (ManifestConfiguration, error) {
	var doc unstructured.Unstructured
	if kubejson.Unmarshal(raw, &doc.Object) != nil {
		return ManifestConfiguration{}, fmt.Errorf("应用配置不可读取")
	}
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	if len(containers) != 1 {
		return ManifestConfiguration{}, fmt.Errorf("配置编辑暂仅支持单容器托管应用")
	}
	b, _ := json.Marshal(containers[0])
	var container corev1.Container
	if json.Unmarshal(b, &container) != nil {
		return ManifestConfiguration{}, fmt.Errorf("容器配置不可读取")
	}
	replicas, found, _ := unstructured.NestedInt64(doc.Object, "spec", "replicas")
	if !found {
		replicas = 1
	}
	out := ManifestConfiguration{Image: container.Image, Replicas: int32(replicas)}
	for _, port := range container.Ports {
		if out.Port == 0 || port.Name == "http" {
			out.Port = port.ContainerPort
		}
		if port.Name == "http" {
			break
		}
	}
	annotations, _, _ := unstructured.NestedStringMap(doc.Object, "spec", "template", "metadata", "annotations")
	if raw := annotations["k3s-ops.io/nacos"]; raw != "" {
		if json.Unmarshal([]byte(raw), &out.Nacos) != nil || out.Nacos == nil {
			return out, fmt.Errorf("已有 Nacos 关联记录不可读取")
		}
	}
	return out, nil
}

// UpdateNacosManifest keeps unknown workload fields and unrelated environment
// variables intact. Only the connection, its annotation and port readiness change.
func UpdateNacosManifest(raw []byte, s Spec, target *NacosTarget) ([]byte, error) {
	if err := validateManagedManifest(raw, s); err != nil {
		return nil, err
	}
	if err := validateNacos(s); err != nil {
		return nil, err
	}
	settings, err := ManifestSettings(raw)
	if err != nil {
		return nil, err
	}
	var doc unstructured.Unstructured
	_ = kubejson.Unmarshal(raw, &doc.Object)
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	container := containers[0].(map[string]any)
	// Only replace variables emitted by the generator. Preserve extra tuning
	// variables such as a user-specified Nacos heartbeat or log level.
	managed := map[string]bool{}
	all := s
	all.Nacos = &NacosBinding{Mode: "spring-import", Config: true, Discovery: true, ServiceName: s.Name, Configs: []NacosConfigRef{{DataID: "managed.yaml", Group: "managed"}}}
	probe := &NacosTarget{ServerAddr: "check.local:8848", Tenant: "check", Group: "check", Secret: "check", UsernameKey: "username", PasswordKey: "password", MetadataType: "local"}
	generated, _ := nacosEnv(all, probe)
	for _, env := range generated {
		managed[env.Name] = true
	}
	var schemaKeys []string
	_ = json.Unmarshal(middlewareEnvironmentSchema, &schemaKeys)
	for _, name := range schemaKeys {
		if strings.HasPrefix(name, "NACOS_") {
			managed[name] = true
		}
	}
	managed["SPRING_APPLICATION_JSON"] = true
	managed["SPRING_CLOUD_BOOTSTRAP_ENABLED"] = true
	if s.Nacos == nil {
		delete(managed, "SERVER_PORT")
	}
	existing, _, _ := unstructured.NestedSlice(container, "env")
	kept := []any{}
	hadOptionalPresets := false
	for _, item := range existing {
		env, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("环境变量配置不可读取")
		}
		name, _ := env["name"].(string)
		cm, _, _ := unstructured.NestedString(env, "valueFrom", "configMapKeyRef", "name")
		hadOptionalPresets = hadOptionalPresets || cm == MiddlewareOptionalEnvironmentConfigMap
		if name == "SPRING_APPLICATION_JSON" && settings.Nacos == nil {
			return nil, fmt.Errorf("应用已有手工 SPRING_APPLICATION_JSON，请先核对，避免覆盖业务配置")
		}
		if managed[name] {
			continue
		}
		kept = append(kept, item)
	}
	envs, err := nacosEnv(s, target)
	if err != nil {
		return nil, err
	}
	for _, env := range envs {
		b, _ := json.Marshal(env)
		var item any
		_ = json.Unmarshal(b, &item)
		kept = append(kept, item)
	}
	encoded, _ := json.Marshal(kept)
	var typed corev1.Container
	if err := json.Unmarshal(encoded, &typed.Env); err != nil {
		return nil, fmt.Errorf("环境变量配置不可读取")
	}
	if hadOptionalPresets {
		configureMiddlewareEnvironment(&typed, s)
	} else {
		typed.Env = orderEnvironmentDependencies(typed.Env)
	}
	encoded, _ = json.Marshal(typed.Env)
	_ = json.Unmarshal(encoded, &kept)
	container["env"] = kept
	if s.Nacos != nil && s.Port > 0 && container["readinessProbe"] == nil {
		container["readinessProbe"] = map[string]any{"tcpSocket": map[string]any{"port": int64(s.Port)}, "initialDelaySeconds": int64(10), "periodSeconds": int64(5), "failureThreshold": int64(6)}
	}
	if err := unstructured.SetNestedSlice(doc.Object, containers, "spec", "template", "spec", "containers"); err != nil {
		return nil, err
	}
	for _, path := range [][]string{{"metadata", "annotations"}, {"spec", "template", "metadata", "annotations"}} {
		annotations, _, _ := unstructured.NestedStringMap(doc.Object, path...)
		if annotations == nil {
			annotations = map[string]string{}
		}
		delete(annotations, "k3s-ops.io/nacos")
		if plan := NacosMetadata(s, target); plan != nil {
			b, _ := json.Marshal(plan)
			annotations["k3s-ops.io/nacos"] = string(b)
		}
		if err := unstructured.SetNestedStringMap(doc.Object, annotations, path...); err != nil {
			return nil, err
		}
	}
	return json.Marshal(doc.Object)
}

func PipelineScript(raw string) (string, error) {
	script, _, _, err := pipelineScript(raw)
	return script, err
}

var managedWorkloadFile = regexp.MustCompile(`writeFile file:'workload\.b64', text:'([A-Za-z0-9+/=]+)'`)

func pipelineScript(raw string) (string, string, bool, error) {
	var doc struct {
		XMLName     xml.Name
		Description string `xml:"description"`
		Definition  struct {
			Script  string `xml:"script"`
			Sandbox bool   `xml:"sandbox"`
		} `xml:"definition"`
	}
	err := xml.Unmarshal(jenkinsxml.Compatible(raw), &doc)
	if err != nil || doc.XMLName.Local != "flow-definition" {
		return "", "", false, fmt.Errorf("流水线配置格式无效")
	}
	return doc.Definition.Script, doc.Description, doc.Definition.Sandbox, nil
}

func validateManagedManifest(raw []byte, s Spec) error {
	var doc struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace string            `json:"namespace"`
			Name      string            `json:"name"`
			Labels    map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &doc) != nil || strings.ToLower(doc.Kind) != s.Kind || doc.Metadata.Namespace != s.Namespace || doc.Metadata.Name != s.Name || doc.Metadata.Labels["k3s-ops.io/business"] != s.Business || doc.Metadata.Labels["k3s-ops.io/deployment-id"] != managedID(s) || doc.Metadata.Labels["app.kubernetes.io/managed-by"] != "k3s-ops" {
		return fmt.Errorf("流水线中的应用归属与业务、命名空间不匹配")
	}
	return nil
}

// ReadManagedManifest only accepts a single fixed resource owned by this app.
func ReadManagedManifest(raw string, s Spec) ([]byte, error) {
	script, description, sandbox, err := pipelineScript(raw)
	if err != nil || !sandbox || !strings.HasPrefix(description, "由 K3s Ops 部署向导生成 · "+s.Business+" / "+s.Namespace+" / "+s.Name+" ·") {
		return nil, fmt.Errorf("该流水线不是此应用的托管流水线，不能修改")
	}
	hits := managedWorkloadFile.FindAllStringSubmatch(script, -1)
	if len(hits) != 1 {
		return nil, fmt.Errorf("流水线缺少唯一的托管应用配置")
	}
	manifest, err := base64.StdEncoding.DecodeString(hits[0][1])
	if err != nil {
		return nil, fmt.Errorf("流水线的应用配置不可读取")
	}
	if err := validateManagedManifest(manifest, s); err != nil {
		return nil, err
	}
	return manifest, nil
}

// ReplaceManagedManifest preserves every other job setting and script statement.
func ReplaceManagedManifest(raw string, s Spec, manifest []byte) (string, error) {
	if _, err := ReadManagedManifest(raw, s); err != nil {
		return "", err
	}
	if err := validateManagedManifest(manifest, s); err != nil {
		return "", err
	}
	script, _, _, _ := pipelineScript(raw)
	updated := managedWorkloadFile.ReplaceAllString(script, "writeFile file:'workload.b64', text:'"+base64.StdEncoding.EncodeToString(manifest)+"'")
	return replacePipelineScript(raw, updated)
}

func replacePipelineScript(raw, updated string) (string, error) {
	compatible := jenkinsxml.Compatible(raw)
	d := xml.NewDecoder(bytes.NewReader(compatible))
	stack := []string{}
	start, end := int64(-1), int64(-1)
	for {
		before := d.InputOffset()
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("流水线 XML 不可读取")
		}
		switch v := token.(type) {
		case xml.StartElement:
			stack = append(stack, v.Name.Local)
			if strings.Join(stack, "/") == "flow-definition/definition/script" {
				start = d.InputOffset()
			}
		case xml.EndElement:
			if strings.Join(stack, "/") == "flow-definition/definition/script" {
				end = before
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if start < 0 || end < start {
		return "", fmt.Errorf("流水线脚本位置无效")
	}
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(updated)); err != nil {
		return "", err
	}
	return string(compatible[:start]) + escaped.String() + string(compatible[end:]), nil
}
