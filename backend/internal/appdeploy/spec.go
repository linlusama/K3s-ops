// Package appdeploy renders a fixed-target, sandboxed Jenkins deployment pipeline.
package appdeploy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"k3s-ops/backend/internal/jenkinsxml"
	"k3s-ops/backend/internal/pipelinelayout"
	"regexp"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

type Env struct {
	Name     string `json:"name"`
	Source   string `json:"source"`
	Value    string `json:"value,omitempty"`
	Resource string `json:"resource,omitempty"`
	Key      string `json:"key,omitempty"`
}
type Spec struct {
	Name               string         `json:"name"`
	ApplicationType    string         `json:"applicationType,omitempty"`
	Frontend           *FrontendBuild `json:"frontend,omitempty"`
	Business           string         `json:"business"`
	Environment        string         `json:"environment"`
	Namespace          string         `json:"namespace"`
	Kind               string         `json:"kind"`
	Image              string         `json:"image"`
	Source             string         `json:"source,omitempty"`
	GitURL             string         `json:"gitUrl,omitempty"`
	GitBranch          string         `json:"gitBranch,omitempty"`
	BuildTemplate      string         `json:"buildTemplate,omitempty"`
	BuildContext       string         `json:"buildContext,omitempty"`
	Dockerfile         string         `json:"dockerfile,omitempty"`
	ArtifactPath       string         `json:"artifactPath,omitempty"`
	Replicas           int32          `json:"replicas"`
	Port               int32          `json:"port"`
	Service            bool           `json:"service"`
	Exposure           string         `json:"exposure,omitempty"`
	IngressHost        string         `json:"ingressHost,omitempty"`
	IngressPath        string         `json:"ingressPath,omitempty"`
	IngressClass       string         `json:"ingressClass,omitempty"`
	TLSSecret          string         `json:"tlsSecret,omitempty"`
	CPURequest         string         `json:"cpuRequest"`
	CPULimit           string         `json:"cpuLimit"`
	MemoryRequest      string         `json:"memoryRequest"`
	MemoryLimit        string         `json:"memoryLimit"`
	Env                []Env          `json:"env"`
	ImagePullSecret    string         `json:"imagePullSecret,omitempty"`
	StorageGi          int            `json:"storageGi"`
	StorageClass       string         `json:"storageClass,omitempty"`
	ReadinessPath      string         `json:"readinessPath,omitempty"`
	Reason             string         `json:"reason"`
	Nacos              *NacosBinding  `json:"nacos,omitempty"`
	NacosDisabled      bool           `json:"nacosDisabled,omitempty"`
	RuntimeAppliedHash string         `json:"-"`
}
type Target struct {
	NamespaceCAUID      string
	NamespaceUID        string
	Kubeconfig          string
	Build               *BuildTarget
	Nacos               *NacosTarget
	JenkinsJob          string
	EnvironmentDefaults []Env
}
type Plan struct {
	Fingerprint         string     `json:"fingerprint"`
	Job                 string     `json:"job"`
	JenkinsView         string     `json:"jenkinsView"`
	Manifest            string     `json:"manifest"`
	Jenkinsfile         string     `json:"jenkinsfile"`
	Warnings            []string   `json:"warnings"`
	Spec                Spec       `json:"spec"`
	Allowed             bool       `json:"allowed"`
	Blockers            []string   `json:"blockers"`
	Endpoints           []Endpoint `json:"endpoints"`
	ImageRepository     string     `json:"imageRepository,omitempty"`
	Nacos               *NacosPlan `json:"nacos,omitempty"`
	EnvironmentDefaults []Env      `json:"environmentDefaults,omitempty"`
}

var businessRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
var imageRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,499}$`)

func Validate(s Spec) error {
	if err := validateApplicationType(s); err != nil {
		return err
	}
	if err := validateNacos(s); err != nil {
		return err
	}
	if err := validateExposure(s); err != nil {
		return err
	}
	if len(s.Name) > 50 || len(validation.IsDNS1123Label(s.Name)) > 0 || len(validation.IsDNS1123Label(s.Namespace)) > 0 || !businessRE.MatchString(s.Business) {
		return fmt.Errorf("应用名称和命名空间须为小写字母、数字或横线；应用名称最多 50 位")
	}
	if s.Kind != "deployment" && s.Kind != "statefulset" {
		return fmt.Errorf("请选择 Deployment 或 StatefulSet")
	}
	if err := validateSource(s); err != nil {
		return err
	}
	if !FromGit(s) {
		if err := ValidateImage(s.Image); err != nil {
			return err
		}
	}
	if s.Replicas < 1 || s.Replicas > 20 {
		return fmt.Errorf("初始副本数范围为 1–20")
	}
	if s.Port < 0 || s.Port > 65535 || ((s.Service || s.Kind == "statefulset" || s.ReadinessPath != "") && s.Port < 1) {
		return fmt.Errorf("服务与健康检查需配置 1–65535 的容器端口")
	}
	if s.Kind == "deployment" && s.StorageGi != 0 || s.StorageGi < 0 || s.StorageGi > 1024 {
		return fmt.Errorf("持久化仅适用于 StatefulSet，每副本容量范围为 1–1024 Gi")
	}
	if s.StorageClass != "" && len(validation.IsDNS1123Subdomain(s.StorageClass)) > 0 {
		return fmt.Errorf("StorageClass 名称无效")
	}
	if s.ImagePullSecret != "" && len(validation.IsDNS1123Subdomain(s.ImagePullSecret)) > 0 {
		return fmt.Errorf("拉取镜像的 Secret 名称无效")
	}
	if len(s.ReadinessPath) > 200 || s.ReadinessPath != "" && !strings.HasPrefix(s.ReadinessPath, "/") {
		return fmt.Errorf("就绪探测路径应以 / 开头，最多 200 字符")
	}
	for _, pair := range [][2]string{{s.CPURequest, s.CPULimit}, {s.MemoryRequest, s.MemoryLimit}} {
		a, e := resource.ParseQuantity(pair[0])
		b, f := resource.ParseQuantity(pair[1])
		if e != nil || f != nil || a.Sign() <= 0 || b.Sign() <= 0 || a.Cmp(b) > 0 {
			return fmt.Errorf("资源申请和上限须大于零，且上限不小于申请")
		}
	}
	cpu, _ := resource.ParseQuantity(s.CPULimit)
	mem, _ := resource.ParseQuantity(s.MemoryLimit)
	if cpu.Cmp(resource.MustParse("32")) > 0 || mem.Cmp(resource.MustParse("64Gi")) > 0 {
		return fmt.Errorf("单副本上限不超过 32 核和 64 Gi")
	}
	if configuredEnvironmentCount(s.Env) > 100 {
		return fmt.Errorf("自定义或已配置的环境变量最多 100 项，预置空字段不计入")
	}
	seen := map[string]bool{}
	for _, e := range s.Env {
		if len(validation.IsEnvVarName(e.Name)) > 0 || seen[e.Name] {
			return fmt.Errorf("环境变量名称无效或重复: %s", e.Name)
		}
		seen[e.Name] = true
		switch e.Source {
		case "value":
			if len(e.Value) > 8192 {
				return fmt.Errorf("单个环境变量值最多 8192 字节")
			}
		case "configmap", "secret":
			if len(validation.IsDNS1123Subdomain(e.Resource)) > 0 || len(validation.IsConfigMapKey(e.Key)) > 0 {
				return fmt.Errorf("%s 的资源引用或键名无效", e.Name)
			}
		default:
			return fmt.Errorf("环境变量来源无效")
		}
	}
	if len(strings.TrimSpace(s.Reason)) < 2 || len(s.Reason) > 1200 {
		return fmt.Errorf("请填写 2–1200 字符的发布说明")
	}
	return nil
}
func ValidateImage(image string) error {
	s := Spec{Image: image}
	if !imageRE.MatchString(s.Image) || (!strings.Contains(s.Image, ":") && !strings.Contains(s.Image, "@")) || strings.HasSuffix(s.Image, ":latest") {
		return fmt.Errorf("请使用带明确版本或 sha256 摘要的镜像，不使用 latest")
	}
	repo := s.Image
	if i := strings.Index(repo, "@"); i >= 0 {
		repo = repo[:i]
		if strings.LastIndex(repo, ":") > strings.LastIndex(repo, "/") {
			return fmt.Errorf("摘要镜像请使用 仓库@sha256:摘要 格式")
		}
	} else {
		i := strings.LastIndex(repo, ":")
		if i < 0 || !regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`).MatchString(repo[i+1:]) {
			return fmt.Errorf("镜像版本标签无效")
		}
		repo = repo[:i]
	}
	if repo != strings.ToLower(repo) || strings.Contains(repo, "//") {
		return fmt.Errorf("镜像仓库路径无效")
	}
	for i, part := range strings.Split(repo, "/") {
		if i == 0 && strings.Contains(part, ":") {
			parts := strings.Split(part, ":")
			if len(parts) != 2 || !regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*:[0-9]{1,5}$`).MatchString(part) {
				return fmt.Errorf("镜像仓库地址无效")
			}
			continue
		}
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`).MatchString(part) || part == "." || part == ".." {
			return fmt.Errorf("镜像仓库路径无效")
		}
	}
	tail := strings.Split(s.Image, "/")
	last := tail[len(tail)-1]
	if !strings.Contains(last, ":") && !strings.Contains(last, "@") {
		return fmt.Errorf("镜像缺少版本标签")
	}
	if strings.Contains(s.Image, "@") {
		p := strings.Split(s.Image, "@")
		if len(p) != 2 || !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(p[1]) {
			return fmt.Errorf("镜像摘要无效")
		}
	}

	return nil
}

func Hash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func JobPath(s Spec) string {
	if s.ApplicationType != "" {
		return pipelinelayout.PathForType(s.Business, s.Namespace, s.Name, s.ApplicationType)
	}
	name := strings.ToLower(s.Name)
	front := strings.Contains(name, "-fe") || strings.Contains(name, "frontend") || strings.HasSuffix(name, "-h5") || strings.HasSuffix(name, "-web")
	return pipelinelayout.Path(s.Business, s.Namespace, s.Name, front)
}
func managedID(s Spec) string { return Hash([]string{s.Namespace, s.Kind, s.Name, s.Business})[:24] }
func Render(s Spec, t Target) (Plan, error) {
	if err := Validate(s); err != nil {
		return Plan{}, err
	}
	validCredential := strings.HasPrefix(t.Kubeconfig, "credential:") && regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`).MatchString(strings.TrimPrefix(t.Kubeconfig, "credential:"))
	if t.Kubeconfig == "" || (!strings.HasPrefix(t.Kubeconfig, "/") && !validCredential) || strings.ContainsAny(t.Kubeconfig, "'\n\r") {
		return Plan{}, fmt.Errorf("Jenkins 集群凭据路径无效")
	}
	image := s.Image
	if FromGit(s) {
		if err := ValidateBuildTarget(s, t.Build); err != nil {
			return Plan{}, err
		}
		image = t.Build.Repository + ":build-pending-" + s.Namespace
	}
	tags := map[string]string{"app.kubernetes.io/name": s.Name, "app.kubernetes.io/managed-by": "k3s-ops", "k3s-ops.io/business": s.Business, "k3s-ops.io/deployment-id": managedID(s)}
	if s.ApplicationType != "" {
		tags[ApplicationTypeLabel] = s.ApplicationType
	}
	selector := map[string]string{"k3s-ops.io/deployment-id": managedID(s)}
	env, err := nacosEnv(s, t.Nacos)
	if err != nil {
		return Plan{}, err
	}
	fields := append(slices.Clone(s.Env), t.EnvironmentDefaults...)
	if configuredEnvironmentCount(fields) > 100 {
		return Plan{}, fmt.Errorf("应用自定义变量与环境默认值合计最多 100 项")
	}
	for _, e := range fields {
		v := corev1.EnvVar{Name: e.Name}
		switch e.Source {
		case "value":
			v.Value = e.Value
		case "configmap":
			v.ValueFrom = &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: e.Resource}, Key: e.Key}}
			if MiddlewareEnvironmentPresetField(e) {
				optional := true
				v.ValueFrom.ConfigMapKeyRef.Optional = &optional
			}
		case "secret":
			v.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: e.Resource}, Key: e.Key}}
		}
		env = append(env, v)
	}
	no := false
	pod := corev1.PodSpec{AutomountServiceAccountToken: &no, Containers: []corev1.Container{{Name: s.Name, Image: image, Env: env, Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(s.CPURequest), corev1.ResourceMemory: resource.MustParse(s.MemoryRequest)}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(s.CPULimit), corev1.ResourceMemory: resource.MustParse(s.MemoryLimit)}}, SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no}}}}
	configureJavaRuntimeEnvironment(&pod.Containers[0], s)
	configureSkywalkingEnvironment(&pod, s)
	if t.EnvironmentDefaults == nil {
		configureMiddlewareEnvironment(&pod.Containers[0], s)
	} else {
		pod.Containers[0].Env = orderEnvironmentDependencies(pod.Containers[0].Env)
	}
	if s.Port > 0 {
		pod.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: s.Port}}
	}
	if FromGit(s) && s.BuildTemplate == "node" && s.ReadinessPath == "" {
		pod.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intPort(s.Port)}}, InitialDelaySeconds: 5, PeriodSeconds: 5, FailureThreshold: 6}
	} else if s.ReadinessPath != "" {
		pod.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: s.ReadinessPath, Port: intPort(s.Port)}}, InitialDelaySeconds: 10, PeriodSeconds: 5, FailureThreshold: 6}
	} else if (s.Nacos != nil || managedJavaRuntime(s)) && s.Port > 0 {
		pod.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intPort(s.Port)}}, InitialDelaySeconds: 10, PeriodSeconds: 5, FailureThreshold: 6}
	}
	pullSecret := s.ImagePullSecret
	if FromGit(s) && pullSecret == "" {
		pullSecret = t.Build.ImagePullSecret
	}
	if pullSecret != "" {
		pod.ImagePullSecrets = []corev1.LocalObjectReference{{Name: pullSecret}}
	}
	meta := metav1.ObjectMeta{Name: s.Name, Namespace: s.Namespace, Labels: tags, Annotations: nacosAnnotations(s, t.Nacos)}
	template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: tags, Annotations: nacosAnnotations(s, t.Nacos)}, Spec: pod}
	var workload any
	if s.Kind == "deployment" {
		d := &appsv1.Deployment{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}, ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Replicas: &s.Replicas, Selector: &metav1.LabelSelector{MatchLabels: selector}, Template: template}}
		configureDeploymentAvailability(d, s)
		workload = d
	} else {
		ss := &appsv1.StatefulSet{TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"}, ObjectMeta: meta, Spec: appsv1.StatefulSetSpec{ServiceName: s.Name, Replicas: &s.Replicas, Selector: &metav1.LabelSelector{MatchLabels: selector}, Template: template}}
		if s.StorageGi > 0 {
			ss.Spec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "data", MountPath: "/data"}}
			claim := corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data", Labels: tags}, Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(strconv.Itoa(s.StorageGi) + "Gi")}}}}
			if s.StorageClass != "" {
				claim.Spec.StorageClassName = &s.StorageClass
			}
			ss.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{claim}
		}
		workload = ss
	}
	wb, _ := json.Marshal(workload)
	wy, _ := yaml.JSONToYAML(wb)
	manifest := string(wy)
	network := NetworkResources(s)
	for _, obj := range network {
		sy, _ := yaml.JSONToYAML(obj.JSON)
		manifest += "---\n" + string(sy)
	}
	pipeline := renderPipeline(s, t, base64.StdEncoding.EncodeToString(wb), network)
	job := t.JenkinsJob
	if job == "" {
		job = JobPath(s)
	}
	if !pipelinelayout.Allowed(s.Business, s.Namespace, job) {
		return Plan{}, fmt.Errorf("该业务尚未关联有效的 Jenkins 业务目录")
	}
	p := Plan{Job: job, JenkinsView: pipelinelayout.View(s.Namespace), Manifest: manifest, Jenkinsfile: pipeline, Warnings: []string{}, Spec: s, Allowed: true, Blockers: []string{}, Endpoints: PreviewEndpoints(s)}
	p.Nacos = NacosMetadata(s, t.Nacos)
	p.EnvironmentDefaults = t.EnvironmentDefaults
	if s.Nacos != nil {
		p.Warnings = append(p.Warnings, "Nacos 接入要求应用已引入匹配版本的 Spring Cloud Alibaba 客户端。配置预检只确认可读取；服务注册会在副本就绪后独立核对。配置使用动态更新，应用镜像回滚不会自动回滚 Nacos 配置。")
	} else if managedJavaRuntime(s) {
		p.Warnings = append(p.Warnings, "当前 Java 应用未关联 Nacos。请核对是否需要配置中心或服务注册。")
	}
	if HasIngress(s) {
		p.Warnings = append(p.Warnings, "Ingress 仅用于 HTTP/HTTPS；需将域名通过 DNS 或 hosts 解析到控制器入口。平台不会自动修改 DNS，也不将规则创建等同于外网连通。")
	}
	if FromGit(s) {
		p.ImageRepository = t.Build.Repository
		p.Warnings = append(p.Warnings, "镜像将在 Jenkins 检出代码后生成，推送成功后按 sha256 摘要部署；此处的 build-pending 仅用于预览。")
	}
	if s.Kind == "statefulset" {
		if s.StorageGi == 0 {
			p.Warnings = append(p.Warnings, "未配置持久化卷，Pod 重建后容器内数据会丢失")
		} else {
			p.Warnings = append(p.Warnings, "为每个副本独立创建 PVC，数据目录为 /data；删除工作负载不会自动删除数据卷")
		}
	}
	if s.BuildTemplate == "maven21" && s.Kind == "deployment" && s.ReadinessPath == "" {
		p.Warnings = append(p.Warnings, "Java 21 默认使用业务端口 /readyz 就绪探测；项目须引入 Spring Boot Actuator 并允许该路径访问，否则新实例会保持未就绪。")
	} else if s.ReadinessPath == "" && s.BuildTemplate != "node" {
		p.Warnings = append(p.Warnings, "未配置应用就绪探测；运行验证只能确认容器和副本状态")
	}
	if s.Replicas > 1 {
		p.Warnings = append(p.Warnings, "请确认应用支持多副本：会话、定时任务和本地文件需要妥善处理；扩容台账仍按待验证登记")
	}
	p.Fingerprint = Hash(struct {
		Spec     Spec
		Target   Target
		Pipeline string
	}{s, t, pipeline})
	return p, nil
}
func ConfigXML(p Plan) string {
	type definition struct {
		Class   string `xml:"class,attr"`
		Script  string `xml:"script"`
		Sandbox bool   `xml:"sandbox"`
	}
	type job struct {
		XMLName     xml.Name   `xml:"flow-definition"`
		Description string     `xml:"description"`
		Disabled    bool       `xml:"disabled"`
		Definition  definition `xml:"definition"`
	}
	b, _ := xml.Marshal(job{Description: "由 K3s Ops 部署向导生成 · " + p.Spec.Business + " / " + p.Spec.Namespace + " / " + p.Spec.Name + " · " + p.Fingerprint, Definition: definition{"org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition", p.Jenkinsfile, true}})
	properties := `<properties><hudson.model.ParametersDefinitionProperty><parameterDefinitions>`
	params := []struct{ Name, Value, Kind string }{{"IMAGE_REFERENCE", p.Spec.Image, "string"}, {"REPLICAS", strconv.Itoa(int(p.Spec.Replicas)), "string"}, {"RELEASE_ID", "", "string"}, {"CREATE_ONLY", "false", "boolean"}, {"CHECK_ONLY", "false", "boolean"}}
	if FromGit(p.Spec) {
		params = append(params, struct{ Name, Value, Kind string }{"GIT_BRANCH", p.Spec.GitBranch, "string"})
		if ApplicationType(p.Spec) == "frontend" {
			f := frontendSettings(p.Spec)
			params = append(params, struct{ Name, Value, Kind string }{"FRONTEND_BUILD_COMMAND", f.BuildCommand, "string"}, struct{ Name, Value, Kind string }{"FRONTEND_INSTALL_COMMAND", f.InstallCommand, "string"}, struct{ Name, Value, Kind string }{"FRONTEND_NODE_VERSION", f.NodeVersion, "string"})
		}
		properties += `<hudson.model.ChoiceParameterDefinition><name>ACTION</name><description>从 Git 构建发布、只构建镜像或部署已有镜像</description><choices class="java.util.Arrays$ArrayList"><a class="string-array"><string>BUILD_AND_DEPLOY</string><string>BUILD_IMAGE_ONLY</string><string>DEPLOY_EXISTING_IMAGE</string></a></choices></hudson.model.ChoiceParameterDefinition>`
	}
	for _, v := range params {
		typ := "hudson.model.StringParameterDefinition"
		if v.Kind == "boolean" {
			typ = "hudson.model.BooleanParameterDefinition"
		}
		name, _ := xml.Marshal(struct {
			XMLName xml.Name `xml:"name"`
			Value   string   `xml:",chardata"`
		}{Value: v.Name})
		value, _ := xml.Marshal(struct {
			XMLName xml.Name `xml:"defaultValue"`
			Value   string   `xml:",chardata"`
		}{Value: v.Value})
		properties += "<" + typ + ">" + string(name) + string(value) + "</" + typ + ">"
	}
	properties += `</parameterDefinitions></hudson.model.ParametersDefinitionProperty></properties>`
	gateDefinitions := ""
	for _, name := range []string{"OPS_MCP_PLAN_ID", "OPS_MCP_GATE_URL", "EXPECTED_COMMIT_SHA"} {
		gateDefinitions += "<hudson.model.StringParameterDefinition><name>" + name + "</name><defaultValue></defaultValue></hudson.model.StringParameterDefinition>"
	}
	gateDefinitions += "<hudson.model.PasswordParameterDefinition><name>OPS_MCP_GATE_TOKEN</name><defaultValue></defaultValue></hudson.model.PasswordParameterDefinition>"
	properties = strings.Replace(properties, "</parameterDefinitions>", gateDefinitions+"</parameterDefinitions>", 1)
	return xml.Header + strings.Replace(string(b), "<definition ", properties+"<definition ", 1)
}

// Jenkins normalizes config XML; verify the sandboxed script, not XML formatting.
func MatchesConfig(raw string, p Plan) bool {
	var got struct {
		Description string `xml:"description"`
		Definition  struct {
			Script  string `xml:"script"`
			Sandbox bool   `xml:"sandbox"`
		} `xml:"definition"`
	}
	return xml.Unmarshal(jenkinsxml.Compatible(raw), &got) == nil && got.Definition.Sandbox && got.Definition.Script == p.Jenkinsfile && strings.Contains(got.Description, p.Fingerprint)
}
