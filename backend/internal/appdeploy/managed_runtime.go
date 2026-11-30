package appdeploy

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation"
)

const RuntimeSettingsAnnotation = "k3s-ops.io/publish-runtime-settings"
const runtimeFieldsAnnotation = "k3s-ops.io/publish-runtime-fields"
const runtimeEnvNamesAnnotation = "k3s-ops.io/publish-runtime-env-names"

type RuntimeSettings struct {
	Replicas         int32    `json:"replicas"`
	Port             int32    `json:"port"`
	CPURequest       string   `json:"cpuRequest"`
	CPULimit         string   `json:"cpuLimit"`
	MemoryRequest    string   `json:"memoryRequest"`
	MemoryLimit      string   `json:"memoryLimit"`
	Env              []Env    `json:"env"`
	ImagePullSecrets []string `json:"imagePullSecrets"`
	ReadinessMode    string   `json:"readinessMode"`
	ReadinessPath    string   `json:"readinessPath"`
	StorageSize      string   `json:"storageSize"`
	StorageClass     string   `json:"storageClass"`
}

func protectedRuntimeEnv(e corev1.EnvVar, nacos bool) bool {
	if strings.HasPrefix(e.Name, "SW_") {
		return true
	}
	if e.ValueFrom != nil && e.ValueFrom.FieldRef != nil || e.ValueFrom != nil && e.ValueFrom.ResourceFieldRef != nil {
		return true
	}
	if nacos && (ManagedNacosVariable(e.Name) || e.Name == "SERVER_PORT") {
		return true
	}
	return false
}
func readRuntimeDoc(raw []byte) (*unstructured.Unstructured, corev1.PodSpec, error) {
	var doc unstructured.Unstructured
	var pod corev1.PodSpec
	if kubejson.Unmarshal(raw, &doc.Object) != nil {
		return nil, pod, fmt.Errorf("工作负载模板无效")
	}
	v, _, _ := unstructured.NestedMap(doc.Object, "spec", "template", "spec")
	b, _ := json.Marshal(v)
	if json.Unmarshal(b, &pod) != nil || len(pod.Containers) != 1 {
		return nil, pod, fmt.Errorf("运行配置编辑仅支持单业务容器托管应用")
	}
	return &doc, pod, nil
}
func ReadRuntimeSettings(raw []byte) (*RuntimeSettings, error) {
	doc, pod, err := readRuntimeDoc(raw)
	if err != nil {
		return nil, err
	}
	m, err := ManifestSettings(raw)
	if err != nil {
		return nil, err
	}
	c := pod.Containers[0]
	quantity := func(list corev1.ResourceList, name corev1.ResourceName) string {
		v, ok := list[name]
		if !ok {
			return ""
		}
		return v.String()
	}
	r := &RuntimeSettings{Replicas: m.Replicas, Port: m.Port, CPURequest: quantity(c.Resources.Requests, corev1.ResourceCPU), CPULimit: quantity(c.Resources.Limits, corev1.ResourceCPU), MemoryRequest: quantity(c.Resources.Requests, corev1.ResourceMemory), MemoryLimit: quantity(c.Resources.Limits, corev1.ResourceMemory), Env: []Env{}, ImagePullSecrets: []string{}, ReadinessMode: "none"}
	for _, e := range c.Env {
		if protectedRuntimeEnv(e, m.Nacos != nil) {
			continue
		}
		v := Env{Name: e.Name, Source: "value", Value: e.Value}
		if e.ValueFrom != nil {
			v.Value = ""
			switch {
			case e.ValueFrom.ConfigMapKeyRef != nil:
				v.Source = "configmap"
				v.Resource = e.ValueFrom.ConfigMapKeyRef.Name
				v.Key = e.ValueFrom.ConfigMapKeyRef.Key
			case e.ValueFrom.SecretKeyRef != nil:
				v.Source = "secret"
				v.Resource = e.ValueFrom.SecretKeyRef.Name
				v.Key = e.ValueFrom.SecretKeyRef.Key
			default:
				continue
			}
		}
		r.Env = append(r.Env, v)
	}
	for _, v := range pod.ImagePullSecrets {
		r.ImagePullSecrets = append(r.ImagePullSecrets, v.Name)
	}
	if p := c.ReadinessProbe; p != nil {
		switch {
		case p.HTTPGet != nil:
			r.ReadinessMode = "http"
			r.ReadinessPath = p.HTTPGet.Path
		case p.TCPSocket != nil:
			r.ReadinessMode = "tcp"
		case p.Exec != nil:
			r.ReadinessMode = "exec"
		case p.GRPC != nil:
			r.ReadinessMode = "grpc"
		}
	}
	claims, _, _ := unstructured.NestedSlice(doc.Object, "spec", "volumeClaimTemplates")
	for _, v := range claims {
		claim := v.(map[string]any)
		name, _, _ := unstructured.NestedString(claim, "metadata", "name")
		if name != "data" {
			continue
		}
		r.StorageSize, _, _ = unstructured.NestedString(claim, "spec", "resources", "requests", "storage")
		r.StorageClass, _, _ = unstructured.NestedString(claim, "spec", "storageClassName")
	}
	return r, nil
}
func ValidateRuntimeSettings(r RuntimeSettings, kind string) error {
	if r.Replicas < 1 || r.Replicas > 20 {
		return fmt.Errorf("发布副本数量须为 1–20")
	}
	if r.Port < 0 || r.Port > 65535 || r.ReadinessMode != "none" && r.Port < 1 {
		return fmt.Errorf("容器端口为 0–65535，启用探测时须大于零")
	}
	for _, pair := range [][2]string{{r.CPURequest, r.CPULimit}, {r.MemoryRequest, r.MemoryLimit}} {
		var a, b resource.Quantity
		var err error
		if pair[0] != "" {
			a, err = resource.ParseQuantity(pair[0])
			if err != nil || a.Sign() <= 0 {
				return fmt.Errorf("资源申请须为空或有效正数")
			}
		}
		if pair[1] != "" {
			b, err = resource.ParseQuantity(pair[1])
			if err != nil || b.Sign() <= 0 {
				return fmt.Errorf("资源上限须为空或有效正数")
			}
		}
		if pair[0] != "" && pair[1] != "" && a.Cmp(b) > 0 {
			return fmt.Errorf("资源上限不能小于申请")
		}
	}
	for _, pair := range [][2]string{{r.CPULimit, "32"}, {r.MemoryLimit, "64Gi"}} {
		if pair[0] != "" {
			q, _ := resource.ParseQuantity(pair[0])
			if q.Cmp(resource.MustParse(pair[1])) > 0 {
				return fmt.Errorf("单副本上限不超过 32 核和 64 Gi")
			}
		}
	}
	if configuredEnvironmentCount(r.Env) > 100 || len(r.ImagePullSecrets) > 20 {
		return fmt.Errorf("自定义或已配置的环境变量最多 100 项（预置空字段不计入），镜像拉取凭据最多 20 项")
	}
	seen := map[string]bool{}
	for _, e := range r.Env {
		if len(validation.IsEnvVarName(e.Name)) > 0 || seen[e.Name] || strings.HasPrefix(e.Name, "SW_") {
			return fmt.Errorf("环境变量名称无效、重复或属于托管探针: %s", e.Name)
		}
		seen[e.Name] = true
		switch e.Source {
		case "value":
			if len(e.Value) > 8192 {
				return fmt.Errorf("环境变量值最多 8192 字节")
			}
		case "configmap", "secret":
			if len(validation.IsDNS1123Subdomain(e.Resource)) > 0 || len(validation.IsConfigMapKey(e.Key)) > 0 {
				return fmt.Errorf("环境变量资源或键名无效")
			}
		default:
			return fmt.Errorf("环境变量来源无效")
		}
	}
	seen = map[string]bool{}
	for _, name := range r.ImagePullSecrets {
		if len(validation.IsDNS1123Subdomain(name)) > 0 || seen[name] {
			return fmt.Errorf("镜像拉取 Secret 名称无效或重复")
		}
		seen[name] = true
	}
	switch r.ReadinessMode {
	case "none", "tcp", "exec", "grpc":
	case "http":
		if !strings.HasPrefix(r.ReadinessPath, "/") || len(r.ReadinessPath) > 200 || strings.ContainsAny(r.ReadinessPath, "\r\n") {
			return fmt.Errorf("就绪探测路径须以 / 开头，最多 200 字符")
		}
	default:
		return fmt.Errorf("请选择有效的就绪探测方式")
	}
	if r.StorageSize != "" {
		q, e := resource.ParseQuantity(r.StorageSize)
		if kind != "statefulset" || e != nil || q.Sign() <= 0 || q.Cmp(resource.MustParse("1024Gi")) > 0 {
			return fmt.Errorf("持久化仅适用于 StatefulSet，容量不能超过 1024 Gi")
		}
	}
	if r.StorageClass != "" && (r.StorageSize == "" || len(validation.IsDNS1123Subdomain(r.StorageClass)) > 0) {
		return fmt.Errorf("请先设置持久化容量，并选择有效的 StorageClass")
	}
	return nil
}

func UpdateRuntimeManifest(raw []byte, s Spec, r RuntimeSettings) ([]byte, error) {
	if err := ValidateRuntimeSettings(r, s.Kind); err != nil {
		return nil, err
	}
	doc, pod, err := readRuntimeDoc(raw)
	if err != nil {
		return nil, err
	}
	old, err := ReadRuntimeSettings(raw)
	if err != nil {
		return nil, err
	}
	m, _ := ManifestSettings(raw)
	containers, _, _ := unstructured.NestedSlice(doc.Object, "spec", "template", "spec", "containers")
	c := containers[0].(map[string]any)
	setQuantity := func(section, key, value string) {
		if value == "" {
			unstructured.RemoveNestedField(c, "resources", section, key)
		} else {
			q, _ := resource.ParseQuantity(value)
			_ = unstructured.SetNestedField(c, q.String(), "resources", section, key)
		}
	}
	setQuantity("requests", "cpu", r.CPURequest)
	setQuantity("limits", "cpu", r.CPULimit)
	setQuantity("requests", "memory", r.MemoryRequest)
	setQuantity("limits", "memory", r.MemoryLimit)
	if old.Port != r.Port {
		ports, _, _ := unstructured.NestedSlice(c, "ports")
		updated := []any{}
		found := false
		for _, v := range ports {
			p := v.(map[string]any)
			if p["name"] == "http" || !found && int32(number(p["containerPort"])) == old.Port {
				found = true
				if r.Port == 0 {
					continue
				}
				p["containerPort"] = int64(r.Port)
			}
			updated = append(updated, p)
		}
		if !found && r.Port > 0 {
			updated = append(updated, map[string]any{"name": "http", "containerPort": int64(r.Port)})
		}
		if len(updated) == 0 {
			delete(c, "ports")
		} else {
			c["ports"] = updated
		}
	}
	protected := map[string]bool{}
	env, _, _ := unstructured.NestedSlice(c, "env")
	for _, e := range pod.Containers[0].Env {
		if protectedRuntimeEnv(e, m.Nacos != nil) {
			protected[e.Name] = true
		}
	}
	replacements := map[string]any{}
	for _, e := range r.Env {
		if protected[e.Name] {
			return nil, fmt.Errorf("%s 由 Nacos 或探针管理，请在关联配置中修改", e.Name)
		}
		v := map[string]any{"name": e.Name}
		if e.Source == "value" {
			v["value"] = e.Value
		} else {
			key := "configMapKeyRef"
			if e.Source == "secret" {
				key = "secretKeyRef"
			}
			ref := map[string]any{"name": e.Resource, "key": e.Key}
			if MiddlewareEnvironmentPresetField(e) {
				ref["optional"] = true
			}
			v["valueFrom"] = map[string]any{key: ref}
		}
		replacements[e.Name] = v
	}
	kept := []any{}
	for i, e := range pod.Containers[0].Env {
		if protected[e.Name] {
			if e.Name == "SERVER_PORT" && m.Nacos != nil && r.Port != old.Port {
				if e.ValueFrom != nil {
					return nil, fmt.Errorf("SERVER_PORT 使用自定义资源引用，请先在配置中心核对端口")
				}
				env[i].(map[string]any)["value"] = fmt.Sprint(r.Port)
			}
			kept = append(kept, env[i])
		} else if v, found := replacements[e.Name]; found {
			kept = append(kept, v)
			delete(replacements, e.Name)
		}
	}
	for _, e := range r.Env {
		if v, found := replacements[e.Name]; found {
			kept = append(kept, v)
			delete(replacements, e.Name)
		}
	}
	c["env"] = kept
	if r.ReadinessMode != old.ReadinessMode || r.ReadinessPath != old.ReadinessPath {
		switch r.ReadinessMode {
		case "none":
			delete(c, "readinessProbe")
		case "http", "tcp":
			probe, _, _ := unstructured.NestedMap(c, "readinessProbe")
			if probe == nil {
				probe = map[string]any{"initialDelaySeconds": int64(10), "periodSeconds": int64(5), "failureThreshold": int64(6)}
			}
			for _, key := range []string{"httpGet", "tcpSocket", "exec", "grpc"} {
				delete(probe, key)
			}
			if r.ReadinessMode == "http" {
				probe["httpGet"] = map[string]any{"path": r.ReadinessPath, "port": int64(r.Port)}
			} else {
				probe["tcpSocket"] = map[string]any{"port": int64(r.Port)}
			}
			c["readinessProbe"] = probe
		default:
			return nil, fmt.Errorf("现有自定义探针只能保留，不能从表单新建")
		}
	}
	if r.Port != old.Port {
		for _, key := range []string{"readinessProbe", "livenessProbe", "startupProbe"} {
			probe, _, _ := unstructured.NestedMap(c, key)
			if probe == nil {
				continue
			}
			for _, action := range []string{"httpGet", "tcpSocket", "grpc"} {
				a, _, _ := unstructured.NestedMap(probe, action)
				if a != nil && int32(number(a["port"])) == old.Port {
					a["port"] = int64(r.Port)
					probe[action] = a
				}
			}
			c[key] = probe
		}
	}
	pulls := []any{}
	for _, name := range r.ImagePullSecrets {
		pulls = append(pulls, map[string]any{"name": name})
	}
	_ = unstructured.SetNestedSlice(doc.Object, pulls, "spec", "template", "spec", "imagePullSecrets")
	if r.StorageSize != old.StorageSize || r.StorageClass != old.StorageClass {
		claims, _, _ := unstructured.NestedSlice(doc.Object, "spec", "volumeClaimTemplates")
		keptClaims := []any{}
		found := false
		for _, v := range claims {
			claim := v.(map[string]any)
			name, _, _ := unstructured.NestedString(claim, "metadata", "name")
			if name == "data" {
				found = true
				if r.StorageSize == "" {
					continue
				}
				_ = unstructured.SetNestedField(claim, r.StorageSize, "spec", "resources", "requests", "storage")
				if r.StorageClass == "" {
					unstructured.RemoveNestedField(claim, "spec", "storageClassName")
				} else {
					_ = unstructured.SetNestedField(claim, r.StorageClass, "spec", "storageClassName")
				}
			}
			keptClaims = append(keptClaims, claim)
		}
		if !found && r.StorageSize != "" {
			claim := map[string]any{"metadata": map[string]any{"name": "data"}, "spec": map[string]any{"accessModes": []any{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]any{"storage": r.StorageSize}}}}
			if r.StorageClass != "" {
				_ = unstructured.SetNestedField(claim, r.StorageClass, "spec", "storageClassName")
			}
			keptClaims = append(keptClaims, claim)
		}
		_ = unstructured.SetNestedSlice(doc.Object, keptClaims, "spec", "volumeClaimTemplates")
		mounts, _, _ := unstructured.NestedSlice(c, "volumeMounts")
		keptMounts := []any{}
		for _, v := range mounts {
			if v.(map[string]any)["name"] != "data" {
				keptMounts = append(keptMounts, v)
			}
		}
		if r.StorageSize != "" {
			keptMounts = append(keptMounts, map[string]any{"name": "data", "mountPath": "/data"})
		}
		c["volumeMounts"] = keptMounts
	}
	_ = unstructured.SetNestedField(doc.Object, int64(r.Replicas), "spec", "replicas")
	_ = unstructured.SetNestedSlice(doc.Object, containers, "spec", "template", "spec", "containers")
	templateAnnotations, _, _ := unstructured.NestedStringMap(doc.Object, "spec", "template", "metadata", "annotations")
	if templateAnnotations[EnvironmentInitMirrorsAnnotation] != "" {
		updatedRaw, _ := json.Marshal(doc.Object)
		_, updatedPod, e := readRuntimeDoc(updatedRaw)
		if e != nil {
			return nil, e
		}
		if e = MirrorInitializationEnvironment(templateAnnotations, &updatedPod); e != nil {
			return nil, e
		}
		encoded, _ := json.Marshal(updatedPod.InitContainers)
		var initializers []any
		_ = json.Unmarshal(encoded, &initializers)
		_ = unstructured.SetNestedSlice(doc.Object, initializers, "spec", "template", "spec", "initContainers")
	}
	annotations := doc.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[RuntimeSettingsAnnotation] = Hash(r)
	fields := map[string]bool{}
	beforeJSON, _ := json.Marshal(old)
	afterJSON, _ := json.Marshal(r)
	beforeMap, afterMap := map[string]any{}, map[string]any{}
	_ = json.Unmarshal(beforeJSON, &beforeMap)
	_ = json.Unmarshal(afterJSON, &afterMap)
	if stamp := doc.GetAnnotations()[RuntimeSettingsAnnotation]; stamp != "" && stamp != s.RuntimeAppliedHash {
		var previous []string
		_ = json.Unmarshal([]byte(annotations[runtimeFieldsAnnotation]), &previous)
		for _, key := range previous {
			fields[key] = true
		}
	}
	for key, value := range afterMap {
		if Hash(value) != Hash(beforeMap[key]) {
			fields[key] = true
		}
	}
	keys := []string{}
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	encoded, _ := json.Marshal(keys)
	annotations[runtimeFieldsAnnotation] = string(encoded)
	names := []string{}
	for _, e := range old.Env {
		names = append(names, e.Name)
	}
	var previousNames []string
	_ = json.Unmarshal([]byte(annotations[runtimeEnvNamesAnnotation]), &previousNames)
	names = append(names, previousNames...)
	encoded, _ = json.Marshal(names)
	annotations[runtimeEnvNamesAnnotation] = string(encoded)
	doc.SetAnnotations(annotations)
	return json.Marshal(doc.Object)
}
func number(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

// A Nacos edit starts from live state to preserve external changes. Reapply a
// deliberately saved runtime draft when it has not reached the cluster yet.
func PreservePendingRuntime(desired, live []byte, s Spec) ([]byte, error) {
	doc, _, err := readRuntimeDoc(desired)
	if err != nil {
		return nil, err
	}
	current, _, err := readRuntimeDoc(live)
	if err != nil {
		return nil, err
	}
	stamp := doc.GetAnnotations()[RuntimeSettingsAnnotation]
	if stamp == "" || stamp == current.GetAnnotations()[RuntimeSettingsAnnotation] {
		return live, nil
	}
	r, err := ReadRuntimeSettings(desired)
	if err != nil {
		return nil, err
	}
	currentSettings, err := ReadRuntimeSettings(live)
	if err != nil {
		return nil, err
	}
	var fields []string
	if json.Unmarshal([]byte(doc.GetAnnotations()[runtimeFieldsAnnotation]), &fields) != nil {
		return nil, fmt.Errorf("待发布运行参数的变更记录无效，请重新保存发布配置")
	}
	data, _ := json.Marshal(currentSettings)
	wanted := map[string]any{}
	_ = json.Unmarshal(data, &wanted)
	data, _ = json.Marshal(r)
	saved := map[string]any{}
	_ = json.Unmarshal(data, &saved)
	for _, key := range fields {
		wanted[key] = saved[key]
	}
	data, _ = json.Marshal(wanted)
	var merged RuntimeSettings
	_ = json.Unmarshal(data, &merged)
	for _, key := range fields {
		if key == "env" {
			owned := map[string]bool{}
			var names []string
			_ = json.Unmarshal([]byte(doc.GetAnnotations()[runtimeEnvNamesAnnotation]), &names)
			for _, name := range names {
				owned[name] = true
			}
			for _, e := range merged.Env {
				owned[e.Name] = true
			}
			for _, e := range currentSettings.Env {
				if !owned[e.Name] {
					merged.Env = append(merged.Env, e)
				}
			}
		}
	}
	return UpdateRuntimeManifest(live, s, merged)
}
