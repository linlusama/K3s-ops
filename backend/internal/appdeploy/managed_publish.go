package appdeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"k3s-ops/backend/internal/jenkinsxml"
	"regexp"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Editable values only; credentials and resource targets stay server controlled.
type PublishSettings struct {
	ApplicationType string           `json:"applicationType,omitempty"`
	Frontend        *FrontendBuild   `json:"frontend,omitempty"`
	Source          string           `json:"source"`
	GitURL          string           `json:"gitUrl"`
	GitBranch       string           `json:"gitBranch"`
	BuildTemplate   string           `json:"buildTemplate"`
	BuildContext    string           `json:"buildContext"`
	Dockerfile      string           `json:"dockerfile"`
	ArtifactPath    string           `json:"artifactPath"`
	Action          string           `json:"action"`
	Image           string           `json:"image"`
	Service         bool             `json:"service"`
	Exposure        string           `json:"exposure"`
	IngressHost     string           `json:"ingressHost"`
	IngressPath     string           `json:"ingressPath"`
	IngressClass    string           `json:"ingressClass"`
	TLSSecret       string           `json:"tlsSecret"`
	Runtime         *RuntimeSettings `json:"runtime,omitempty"`
}

func (p PublishSettings) Apply(s Spec) Spec {
	s.ApplicationType = p.ApplicationType
	s.Frontend = p.Frontend
	if r := p.Runtime; r != nil {
		s.Replicas = r.Replicas
		s.Port = r.Port
		s.CPURequest = r.CPURequest
		s.CPULimit = r.CPULimit
		s.MemoryRequest = r.MemoryRequest
		s.MemoryLimit = r.MemoryLimit
		s.Env = r.Env
		s.StorageClass = r.StorageClass
		s.ReadinessPath = r.ReadinessPath
		if r.ReadinessMode != "http" {
			s.ReadinessPath = ""
		}
		s.ImagePullSecret = ""
		if len(r.ImagePullSecrets) > 0 {
			s.ImagePullSecret = r.ImagePullSecrets[0]
		}
	}
	s.Source = p.Source
	s.GitURL = p.GitURL
	s.GitBranch = p.GitBranch
	s.BuildTemplate = p.BuildTemplate
	s.BuildContext = p.BuildContext
	s.Dockerfile = p.Dockerfile
	s.ArtifactPath = p.ArtifactPath
	s.Image = p.Image
	s.Service = p.Service
	s.Exposure = p.Exposure
	s.IngressHost = p.IngressHost
	s.IngressPath = p.IngressPath
	s.IngressClass = p.IngressClass
	s.TLSSecret = p.TLSSecret
	if s.Source == "git" {
		s.Image = ""
	}
	return s
}

func literalValue(script, key string) (string, error) {
	hits := regexp.MustCompile(`(?m)^    `+regexp.QuoteMeta(key)+`=("[^"\r\n]*")\r?$`).FindAllStringSubmatch(script, -1)
	if len(hits) != 1 {
		return "", fmt.Errorf("流水线的 %s 配置不唯一或已被手工修改", key)
	}
	value, err := strconv.Unquote(hits[0][1])
	if err != nil || strings.Contains(value, "$") {
		return "", fmt.Errorf("流水线配置不是固定字面量")
	}
	return value, nil
}
func stringDefault(script, name string) (string, error) {
	hits := regexp.MustCompile(`string\(name:'`+regexp.QuoteMeta(name)+`', defaultValue:('(?:\\.|[^'\\\r\n])*'|"(?:\\.|[^"\\\r\n])*")`).FindAllStringSubmatch(script, -1)
	if len(hits) != 1 {
		return "", fmt.Errorf("流水线的 %s 默认值不可读取", name)
	}
	literal := hits[0][1]
	if strings.HasPrefix(literal, `"`) {
		value, err := strconv.Unquote(strings.ReplaceAll(literal, `\$`, `$`))
		if err != nil {
			return "", fmt.Errorf("流水线参数默认值不可解析")
		}
		return value, nil
	}
	return strings.NewReplacer(`\'`, `'`, `\\`, `\`).Replace(literal[1 : len(literal)-1]), nil
}

var actionChoices = regexp.MustCompile(`choice\(name:'ACTION', choices:\[('[A-Z_]+'(?:,'[A-Z_]+')*)\]`)

func publishAction(script string) (string, error) {
	hits := actionChoices.FindAllStringSubmatch(script, -1)
	if len(hits) != 1 {
		return "", fmt.Errorf("流水线作业方式不可读取")
	}
	choices := strings.Split(strings.ReplaceAll(hits[0][1], "'", ""), ",")
	seen := map[string]bool{}
	for _, v := range choices {
		seen[v] = true
	}
	if len(choices) != 3 || len(seen) != 3 || !seen["BUILD_AND_DEPLOY"] || !seen["BUILD_IMAGE_ONLY"] || !seen["DEPLOY_EXISTING_IMAGE"] {
		return "", fmt.Errorf("流水线作业方式已被手工修改")
	}
	return choices[0], nil
}

func ReadManagedNetwork(raw string, s Spec) ([]NetworkResource, error) {
	if _, err := ReadManagedManifest(raw, s); err != nil {
		return nil, err
	}
	script, _, _, _ := pipelineScript(raw)
	hits := managedNetworkFile.FindAllStringSubmatch(script, -1)
	out := []NetworkResource{}
	seen := map[string]bool{}
	for index, hit := range hits {
		if hit[1] != fmt.Sprintf("network-%d", index) {
			return nil, fmt.Errorf("访问资源编号不可读取")
		}
		data, err := base64.StdEncoding.DecodeString(hit[2])
		if err != nil {
			return nil, fmt.Errorf("访问资源不可读取")
		}
		var doc unstructured.Unstructured
		if json.Unmarshal(data, &doc.Object) != nil {
			return nil, fmt.Errorf("访问资源格式无效")
		}
		kind := strings.ToLower(doc.GetKind())
		name := doc.GetName()
		if doc.GetNamespace() != s.Namespace || doc.GetLabels()["k3s-ops.io/business"] != s.Business || doc.GetLabels()["k3s-ops.io/deployment-id"] != managedID(s) || doc.GetLabels()["app.kubernetes.io/managed-by"] != "k3s-ops" || len(doc.GetOwnerReferences()) > 0 || seen[kind+"/"+name] {
			return nil, fmt.Errorf("访问资源归属不匹配")
		}
		if kind == "service" && (name == s.Name || s.Kind == "statefulset" && name == s.Name+"-access") || kind == "ingress" && name == s.Name {
			out = append(out, NetworkResource{Kind: kind, Name: name, JSON: data})
			seen[kind+"/"+name] = true
		} else {
			return nil, fmt.Errorf("流水线包含额外访问资源，请从原入口维护")
		}
	}
	return out, nil
}

func ReadPublishSettings(raw string, s Spec) (PublishSettings, error) {
	var p PublishSettings
	manifest, err := ReadManagedManifest(raw, s)
	if err != nil {
		return p, err
	}
	p.Runtime, err = ReadRuntimeSettings(manifest)
	if err != nil {
		return p, err
	}
	s.Port = p.Runtime.Port
	script, _, _, _ := pipelineScript(raw)
	p.Source = "image"
	p.Action = "DEPLOY_EXISTING_IMAGE"
	p.Exposure = "internal"
	p.Image, err = stringDefault(script, "IMAGE_REFERENCE")
	if err != nil {
		return p, err
	}
	if strings.Contains(script, "    SOURCE_URL=") {
		p.Source = "git"
		for key, dst := range map[string]*string{"SOURCE_URL": &p.GitURL, "BUILD_CONTEXT": &p.BuildContext, "DOCKERFILE_PATH": &p.Dockerfile, "ARTIFACT_PATH": &p.ArtifactPath, "BUILD_TEMPLATE": &p.BuildTemplate} {
			if *dst, err = literalValue(script, key); err != nil {
				return p, err
			}
		}
		if p.GitBranch, err = stringDefault(script, "GIT_BRANCH"); err != nil {
			return p, err
		}
		if p.Action, err = publishAction(script); err != nil {
			return p, err
		}
	}
	var identity struct {
		Metadata struct {
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if json.Unmarshal(manifest, &identity) == nil {
		p.ApplicationType = identity.Metadata.Labels[ApplicationTypeLabel]
	}
	if p.ApplicationType == "" {
		p.ApplicationType = ApplicationType(Spec{Name: s.Name, BuildTemplate: p.BuildTemplate})
	}
	if strings.Contains(script, "    FRONTEND_NODE_VERSION=") {
		f := FrontendBuild{}
		for key, dst := range map[string]*string{"FRONTEND_NODE_VERSION": &f.NodeVersion, "FRONTEND_PACKAGE_MANAGER": &f.PackageManager, "FRONTEND_OUTPUT_DIR": &f.OutputDir, "FRONTEND_NGINX_CONFIG": &f.NginxConfig} {
			if *dst, err = literalValue(script, key); err != nil {
				return p, err
			}
		}
		if f.BuildCommand, err = stringDefault(script, "FRONTEND_BUILD_COMMAND"); err != nil {
			return p, err
		}
		if f.InstallCommand, err = stringDefault(script, "FRONTEND_INSTALL_COMMAND"); err != nil {
			return p, err
		}
		if selected, readErr := stringDefault(script, "FRONTEND_NODE_VERSION"); readErr == nil {
			f.NodeVersion = selected
		}
		p.Frontend = &f
	}
	resources, err := ReadManagedNetwork(raw, s)
	if err != nil {
		return p, err
	}
	nodePort, ingress := false, false
	for _, r := range resources {
		if r.Kind == "service" {
			var v corev1.Service
			_ = json.Unmarshal(r.JSON, &v)
			if len(v.Spec.Ports) != 1 || len(v.Spec.Selector) != 1 || v.Spec.Selector["k3s-ops.io/deployment-id"] != managedID(s) || v.Spec.Ports[0].Port != s.Port || v.Spec.Ports[0].TargetPort.IntVal != s.Port || (v.Spec.Type != "" && v.Spec.Type != corev1.ServiceTypeClusterIP && v.Spec.Type != corev1.ServiceTypeNodePort) {
				return p, fmt.Errorf("访问 Service 包含自定义端口或选择器，请先在网络页面核对")
			}
			p.Service = true
			nodePort = nodePort || v.Spec.Type == corev1.ServiceTypeNodePort
		} else {
			var v netv1.Ingress
			_ = json.Unmarshal(r.JSON, &v)
			if len(v.Spec.Rules) != 1 || v.Spec.DefaultBackend != nil || v.Spec.Rules[0].HTTP == nil || len(v.Spec.Rules[0].HTTP.Paths) != 1 || len(v.Spec.TLS) > 1 {
				return p, fmt.Errorf("入口含多条自定义路由，请从网关路由页面编辑")
			}
			path := v.Spec.Rules[0].HTTP.Paths[0]
			if path.PathType == nil || *path.PathType != netv1.PathTypePrefix || path.Backend.Service == nil || path.Backend.Service.Name != AccessService(Spec{Name: s.Name, Kind: s.Kind, Exposure: "ingress"}) || path.Backend.Service.Port.Number != s.Port {
				return p, fmt.Errorf("入口含自定义转发规则，请从网关路由页面编辑")
			}
			ingress = true
			p.IngressHost = v.Spec.Rules[0].Host
			p.IngressPath = path.Path
			if v.Spec.IngressClassName != nil {
				p.IngressClass = *v.Spec.IngressClassName
			}
			if len(v.Spec.TLS) == 1 {
				p.TLSSecret = v.Spec.TLS[0].SecretName
				for _, h := range v.Spec.TLS[0].Hosts {
					if h != p.IngressHost {
						return p, fmt.Errorf("入口证书覆盖多个域名，请从网关路由页面编辑")
					}
				}
			}
		}
	}
	if ingress && nodePort {
		p.Exposure = "both"
	} else if ingress {
		p.Exposure = "ingress"
	} else if nodePort {
		p.Exposure = "nodeport"
	}
	return p, nil
}

func ValidatePublishSettings(p PublishSettings, s Spec) error {
	if p.ApplicationType != "" && s.ApplicationType != "" && p.ApplicationType != s.ApplicationType {
		return fmt.Errorf("应用类型在创建时确定，请在当前类型下修改构建配置")
	}
	if p.Runtime != nil {
		if err := ValidateRuntimeSettings(*p.Runtime, s.Kind); err != nil {
			return err
		}
	}
	spec := p.Apply(s)
	if err := validateSource(spec); err != nil {
		return err
	}
	if err := validateExposure(spec); err != nil {
		return err
	}
	if p.Source == "git" && !relativeBuildPath(DockerfilePath(spec), false) {
		return fmt.Errorf("Dockerfile 路径必须位于构建目录内")
	}
	if p.Action != "DEPLOY_EXISTING_IMAGE" && (p.Source != "git" || (p.Action != "BUILD_AND_DEPLOY" && p.Action != "BUILD_IMAGE_ONLY")) {
		return fmt.Errorf("请选择有效的作业方式")
	}
	if p.Source != "git" || p.Action == "DEPLOY_EXISTING_IMAGE" || p.Image != "" {
		if err := ValidateImage(p.Image); err != nil {
			return err
		}
	}
	if p.Service && spec.Port < 1 {
		return fmt.Errorf("应用没有容器端口，不能启用访问 Service")
	}
	if s.Kind == "statefulset" && !p.Service {
		return fmt.Errorf("StatefulSet 必须保留无头 Service")
	}
	return nil
}

func updatedNetworkResources(s Spec, old []NetworkResource) []NetworkResource {
	generated := NetworkResources(s)
	for index, r := range generated {
		for _, prev := range old {
			if prev.Kind != r.Kind || prev.Name != r.Name {
				continue
			}
			var a, b unstructured.Unstructured
			_ = json.Unmarshal(prev.JSON, &a.Object)
			_ = json.Unmarshal(r.JSON, &b.Object)
			a.Object["spec"] = b.Object["spec"]
			annotations := a.GetAnnotations()
			delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
			delete(annotations, "k3s-ops.io/route-change")
			if r.Kind == "ingress" && annotations["kubernetes.io/ingress.class"] != "" {
				annotations["kubernetes.io/ingress.class"] = s.IngressClass
			}
			a.SetAnnotations(annotations)
			generated[index].JSON, _ = json.Marshal(a.Object)
		}
	}
	return generated
}

// Replace only generator-owned literals and network blocks. Workload, Nacos,
// custom stages, credentials and other job settings remain unchanged.
func ReplacePublishSettings(raw string, s Spec, p PublishSettings) (string, []NetworkResource, error) {
	old, err := ReadPublishSettings(raw, s)
	if err != nil {
		return "", nil, err
	}
	if old.Source != p.Source {
		return "", nil, fmt.Errorf("应用来源不能在此切换；Git 流水线可使用“发布已有镜像”")
	}
	s = old.Apply(s)
	if err := ValidatePublishSettings(p, s); err != nil {
		return "", nil, err
	}
	resources, err := ReadManagedNetwork(raw, s)
	if err != nil {
		return "", nil, err
	}
	script, _, _, _ := pipelineScript(raw)
	replace := func(from, to string) error {
		if strings.Count(script, from) != 1 {
			return fmt.Errorf("流水线模板已变化，请重新核对或从 Jenkins 维护")
		}
		script = strings.Replace(script, from, to, 1)
		return nil
	}
	if p.Source == "git" {
		values := map[string]string{"SOURCE_URL": p.GitURL, "BUILD_CONTEXT": ContextPath(p.Apply(s)), "DOCKERFILE_PATH": DockerfilePath(p.Apply(s)), "ARTIFACT_PATH": p.ArtifactPath, "BUILD_TEMPLATE": p.BuildTemplate, "JAVA_VERSION": strings.TrimPrefix(p.BuildTemplate, "maven")}
		if old.Frontend != nil {
			if p.Frontend == nil {
				return "", nil, fmt.Errorf("请保留前端构建设置")
			}
			for key, value := range frontendEnvironment(p.Apply(s)) {
				values[key] = value
			}
		} else if p.BuildTemplate == "node" {
			return "", nil, fmt.Errorf("旧流水线尚未生成 Node 构建阶段，请使用已有 Dockerfile 或新建前端应用")
		}
		for key, value := range values {
			previous, e := literalValue(script, key)
			if e != nil {
				return "", nil, e
			}
			if e = replace("    "+key+"="+strconv.Quote(previous), "    "+key+"="+strconv.Quote(value)); e != nil {
				return "", nil, e
			}
		}
		choices := []string{p.Action}
		for _, action := range []string{"BUILD_AND_DEPLOY", "BUILD_IMAGE_ONLY", "DEPLOY_EXISTING_IMAGE"} {
			if action != p.Action {
				choices = append(choices, action)
			}
		}
		hit := actionChoices.FindString(script)
		if err = replace(hit, "choice(name:'ACTION', choices:['"+strings.Join(choices, "','")+"']"); err != nil {
			return "", nil, err
		}
	}
	defaults := map[string]string{"IMAGE_REFERENCE": p.Image}
	if p.Runtime != nil {
		// The pipeline applies params.REPLICAS over the workload manifest. Keep
		// both Groovy and Jenkins parameter properties aligned with this draft.
		defaults["REPLICAS"] = strconv.Itoa(int(p.Runtime.Replicas))
	}
	if p.Source == "git" {
		defaults["GIT_BRANCH"] = p.GitBranch
		if old.Frontend != nil {
			for name, value := range map[string]string{"FRONTEND_BUILD_COMMAND": p.Frontend.BuildCommand, "FRONTEND_INSTALL_COMMAND": p.Frontend.InstallCommand} {
				previous, e := stringDefault(script, name)
				if e != nil {
					return "", nil, e
				}
				if e = replace("string(name:'"+name+"', defaultValue:"+groovyString(previous), "string(name:'"+name+"', defaultValue:"+groovyString(value)); e != nil {
					return "", nil, e
				}
				defaults[name] = value
			}
			if _, e := stringDefault(script, "FRONTEND_NODE_VERSION"); e == nil {
				defaults["FRONTEND_NODE_VERSION"] = p.Frontend.NodeVersion
			}
		}
	}
	for name, value := range defaults {
		pattern := regexp.MustCompile(`string\(name:'` + name + `', defaultValue:('([^'\r\n]*)'|"([^"\r\n]*)")`)
		hit := pattern.FindString(script)
		if err = replace(hit, "string(name:'"+name+"', defaultValue:"+strconv.Quote(value)); err != nil {
			return "", nil, err
		}
	}
	nextResources := resources
	if Hash(NetworkPlan(old.Apply(s))) != Hash(NetworkPlan(p.Apply(s))) || old.Service != p.Service {
		nextResources = updatedNetworkResources(p.Apply(s), resources)
		oldSteps, oldCheck, oldApply, oldGuard := networkPipelineParts(s, resources)
		newSteps, newCheck, newApply, newGuard := networkPipelineParts(s, nextResources)
		workload := managedWorkloadFile.FindString(script)
		preflight := workloadCommandBlock(script, workloadPreflightCommand(s.Namespace), workloadPreflightLabel)
		deploy := workloadCommandBlock(script, workloadDeployCommand(s.Namespace), workloadDeployLabel)
		pairs := [][2]string{
			{workload + "\n        " + oldSteps + "\n        sh", workload + "\n        " + newSteps + "\n        sh"},
			{"grep -q 'NotFound' workload-error.txt || { cat workload-error.txt >&2; exit 1; }\n          fi\n          " + oldGuard + "\n        '''", "grep -q 'NotFound' workload-error.txt || { cat workload-error.txt >&2; exit 1; }\n          fi\n          " + newGuard + "\n        '''"},
			{preflight + "          " + oldCheck + "\n        '''", preflight + "          " + newCheck + "\n        '''"},
			{"if [ \"$CREATE_ONLY\" = true ]; then verb=create; fi\n          " + oldApply + "\n" + deploy, "if [ \"$CREATE_ONLY\" = true ]; then verb=create; fi\n          " + newApply + "\n" + deploy},
		}
		for _, pair := range pairs {
			if err = replace(pair[0], pair[1]); err != nil {
				return "", nil, err
			}
		}
	}
	next, err := replacePipelineScript(raw, script)
	if err != nil {
		return "", nil, err
	}
	next, err = updatePublishParameterXML(next, p, defaults)
	if err == nil && p.Runtime != nil && Hash(p.Runtime) != Hash(old.Runtime) {
		manifest, e := ReadManagedManifest(raw, s)
		if e != nil {
			return "", nil, e
		}
		updated, e := UpdateRuntimeManifest(manifest, s, *p.Runtime)
		if e != nil {
			return "", nil, e
		}
		next, err = ReplaceManagedManifest(next, s, updated)
	}
	if err == nil {
		manifest, e := ReadManagedManifest(next, s)
		if e != nil {
			return "", nil, e
		}
		updated, e := UpdateJavaRuntimeManifest(manifest, p.Apply(s))
		if e != nil {
			return "", nil, e
		}
		if !bytes.Equal(updated, manifest) {
			next, err = ReplaceManagedManifest(next, s, updated)
		}
	}
	return next, nextResources, err
}

func updatePublishParameterXML(raw string, p PublishSettings, defaults map[string]string) (string, error) {
	pattern := regexp.MustCompile(`(?s)<hudson\.model\.(StringParameterDefinition|ChoiceParameterDefinition)(?:\s[^>]*)?>.*?</hudson\.model\.(?:StringParameterDefinition|ChoiceParameterDefinition)>`)
	counts := map[string]int{}
	var failure error
	raw = pattern.ReplaceAllStringFunc(raw, func(block string) string {
		var param struct {
			Name string `xml:"name"`
		}
		if xml.Unmarshal([]byte(block), &param) != nil {
			return block
		}
		value, exists := defaults[param.Name]
		tag := "defaultValue"
		if param.Name == "ACTION" && p.Source == "git" {
			tag = "choices"
			items := []string{p.Action}
			for _, v := range []string{"BUILD_AND_DEPLOY", "BUILD_IMAGE_ONLY", "DEPLOY_EXISTING_IMAGE"} {
				if v != p.Action {
					items = append(items, v)
				}
			}
			value = `<a class="string-array"><string>` + strings.Join(items, "</string><string>") + `</string></a>`
			exists = true
		}
		if !exists {
			return block
		}
		counts[param.Name]++
		re := regexp.MustCompile(`(?s)<` + tag + `(?:\s[^>]*)?>.*?</` + tag + `>|<` + tag + `\s*/>`)
		if len(re.FindAllString(block, -1)) > 1 {
			failure = fmt.Errorf("Jenkins 参数默认值配置不唯一")
			return block
		}
		if tag == "defaultValue" {
			var escaped bytes.Buffer
			_ = xml.EscapeText(&escaped, []byte(value))
			value = "<defaultValue>" + escaped.String() + "</defaultValue>"
		} else {
			value = `<choices class="java.util.Arrays$ArrayList">` + value + `</choices>`
		}
		if len(re.FindAllString(block, -1)) == 1 {
			return re.ReplaceAllStringFunc(block, func(string) string { return value })
		}
		// Jenkins drops <defaultValue>/<choices> when a parameter was saved with
		// an empty value. Recreate the element in schema position instead of
		// refusing the edit.
		anchor := strings.LastIndex(block, "</description>")
		cut := -1
		if anchor >= 0 {
			cut = anchor + len("</description>")
		} else if anchor = strings.Index(block, "</name>"); anchor >= 0 {
			cut = anchor + len("</name>")
		}
		if cut < 0 {
			failure = fmt.Errorf("Jenkins 参数 %s 定义不可解析", param.Name)
			return block
		}
		return block[:cut] + value + block[cut:]
	})
	for name := range defaults {
		if counts[name] != 1 {
			return "", fmt.Errorf("Jenkins 缺少唯一的 %s 参数定义", name)
		}
	}
	if p.Source == "git" && counts["ACTION"] != 1 {
		return "", fmt.Errorf("Jenkins 缺少唯一作业方式定义")
	}
	return raw, failure
}

func PublishParametersMatch(raw string, p PublishSettings) bool {
	var doc struct {
		Properties struct {
			Parameters struct {
				Definitions struct {
					Items []struct {
						Name    string `xml:"name"`
						Default string `xml:"defaultValue"`
						Choices struct {
							Values []string `xml:"a>string"`
						} `xml:"choices"`
					} `xml:",any"`
				} `xml:"parameterDefinitions"`
			} `xml:"hudson.model.ParametersDefinitionProperty"`
		} `xml:"properties"`
	}
	if xml.Unmarshal(jenkinsxml.Compatible(raw), &doc) != nil {
		return false
	}
	found := map[string]bool{}
	for _, v := range doc.Properties.Parameters.Definitions.Items {
		switch v.Name {
		case "GIT_BRANCH":
			found[v.Name] = v.Default == p.GitBranch
		case "IMAGE_REFERENCE":
			found[v.Name] = v.Default == p.Image
		case "REPLICAS":
			found[v.Name] = p.Runtime == nil || v.Default == strconv.Itoa(int(p.Runtime.Replicas))
		case "ACTION":
			found[v.Name] = len(v.Choices.Values) == 3 && v.Choices.Values[0] == p.Action
		case "FRONTEND_BUILD_COMMAND":
			found[v.Name] = p.Frontend != nil && v.Default == p.Frontend.BuildCommand
		case "FRONTEND_INSTALL_COMMAND":
			found[v.Name] = p.Frontend != nil && v.Default == p.Frontend.InstallCommand
		case "FRONTEND_NODE_VERSION":
			found[v.Name] = p.Frontend != nil && v.Default == p.Frontend.NodeVersion
		}
	}
	return found["IMAGE_REFERENCE"] && (p.Runtime == nil || found["REPLICAS"]) && (p.Source != "git" || found["GIT_BRANCH"] && found["ACTION"] && (p.Frontend == nil || found["FRONTEND_BUILD_COMMAND"] && found["FRONTEND_INSTALL_COMMAND"] && (!strings.Contains(raw, "<name>FRONTEND_NODE_VERSION</name>") || found["FRONTEND_NODE_VERSION"])))
}

func PublishImageRepository(raw string, s Spec) (string, error) {
	p, err := ReadPublishSettings(raw, s)
	if err != nil {
		return "", err
	}
	if p.Source == "git" {
		script, _, _, _ := pipelineScript(raw)
		return literalValue(script, "IMAGE_REPOSITORY")
	}
	image := p.Image
	if i := strings.Index(image, "@"); i >= 0 {
		return image[:i], nil
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i], nil
	}
	return "", fmt.Errorf("镜像仓库不可读取")
}
