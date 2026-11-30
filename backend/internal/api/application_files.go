package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/pipelinelayout"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

type applicationFile struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Source    string   `json:"source"`
	Kind      string   `json:"kind"`
	Resource  string   `json:"resource"`
	Key       string   `json:"key,omitempty"`
	Language  string   `json:"language"`
	Usages    []string `json:"usages"`
	Available bool     `json:"available"`
	Reason    string   `json:"reason,omitempty"`
	object    any
	nacos     *appdeploy.NacosPlan
}

type applicationFileIndex struct {
	Namespace string            `json:"namespace"`
	Kind      string            `json:"kind"`
	Name      string            `json:"name"`
	UID       string            `json:"uid"`
	Source    string            `json:"source"`
	ReadAt    string            `json:"readAt"`
	Files     []applicationFile `json:"files"`
	Warnings  []string          `json:"warnings"`
	template  corev1.PodTemplateSpec
	workload  any
}

type applicationFileContent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Language  string `json:"language"`
	Content   string `json:"content"`
	Redacted  bool   `json:"redacted"`
	Truncated bool   `json:"truncated"`
	ReadAt    string `json:"readAt"`
	Notice    string `json:"notice"`
}

func applicationFileLanguage(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".json":
		return "json"
	case ".yml", ".yaml":
		return "yaml"
	case ".xml":
		return "xml"
	case ".properties":
		return "properties"
	default:
		return "text"
	}
}

func (index *applicationFileIndex) add(file applicationFile) {
	identity := []string{index.Namespace, index.UID, file.Source, file.Kind, file.Resource, file.Key}
	if file.nacos != nil {
		identity = append(identity, file.nacos.Target.Instance, file.nacos.Target.Tenant)
	}
	sum := sha256.Sum256([]byte(strings.Join(identity, "\x00")))
	file.ID = hex.EncodeToString(sum[:16])
	for i := range index.Files {
		if index.Files[i].ID == file.ID {
			for _, usage := range file.Usages {
				if !containsStr(index.Files[i].Usages, usage) {
					index.Files[i].Usages = append(index.Files[i].Usages, usage)
				}
			}
			return
		}
	}
	if len(index.Files) >= 200 {
		if !containsStr(index.Warnings, "关联文件较多，仅展示前 200 项。") {
			index.Warnings = append(index.Warnings, "关联文件较多，仅展示前 200 项。")
		}
		return
	}
	if file.Usages == nil {
		file.Usages = []string{}
	}
	if file.Language == "" {
		file.Language = applicationFileLanguage(file.Name)
	}
	index.Files = append(index.Files, file)
}

func (s *Server) applicationFileScope(user, permission, ns, kind, name string) bool {
	if !s.auth.Can(user, permission) {
		return false
	}
	grant := s.auth.ScopeFor(user, permission)
	return !grant.Restricted() || s.newRequestScope(grant).allowed(kind, ns, name)
}

func (s *Server) applicationFiles(ctx context.Context, user, ns, kind, name, source string) (applicationFileIndex, int, error) {
	index := applicationFileIndex{Namespace: ns, Kind: kind, Name: name, Source: source, ReadAt: time.Now().UTC().Format(time.RFC3339), Files: []applicationFile{}, Warnings: []string{}}
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || kind != "deployment" && kind != "statefulset" || source != "config" && source != "runtime" && source != "template" {
		return index, 400, fmt.Errorf("应用或文件分类无效")
	}
	if !s.auth.Can(user, "config.read") || !s.auth.ScopeFor(user, "config.read").Allows(ns, s.business(ns, kind, name)) {
		return index, 403, fmt.Errorf("该应用不在配置读取授权范围内")
	}
	if kind == "deployment" {
		object, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			code := 503
			if apierrors.IsNotFound(err) {
				code = 404
			}
			return index, code, fmt.Errorf("无法读取当前 Deployment，请刷新应用后重试")
		}
		object.APIVersion, object.Kind = "apps/v1", "Deployment"
		index.UID, index.template, index.workload = string(object.UID), object.Spec.Template, object
	} else {
		object, err := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			code := 503
			if apierrors.IsNotFound(err) {
				code = 404
			}
			return index, code, fmt.Errorf("无法读取当前 StatefulSet，请刷新应用后重试")
		}
		object.APIVersion, object.Kind = "apps/v1", "StatefulSet"
		index.UID, index.template, index.workload = string(object.UID), object.Spec.Template, object
	}
	switch source {
	case "config":
		s.applicationConfigFiles(ctx, user, &index)
	case "runtime":
		s.applicationRuntimeFiles(ctx, user, &index)
	case "template":
		s.applicationTemplateFiles(user, &index)
	}
	sort.SliceStable(index.Files, func(i, j int) bool {
		return index.Files[i].Kind+"/"+index.Files[i].Resource+"/"+index.Files[i].Key < index.Files[j].Kind+"/"+index.Files[j].Resource+"/"+index.Files[j].Key
	})
	return index, http.StatusOK, nil
}

func (s *Server) applicationConfigFiles(ctx context.Context, user string, index *applicationFileIndex) {
	ns := index.Namespace
	add := func(kind, resource, key, usage string) {
		if resource == "" {
			return
		}
		permission := "config.read"
		if kind == "Secret" {
			permission = "secrets.read"
		}
		file := applicationFile{Source: "config", Kind: kind, Resource: resource, Key: key, Name: key, Usages: []string{usage}, Available: s.applicationFileScope(user, permission, ns, strings.ToLower(kind), resource)}
		if key == "" {
			file.Name, file.Language = resource+".yaml", "yaml"
		}
		if !file.Available {
			file.Reason = "无权读取此关联配置源"
		}
		index.add(file)
	}
	volumes := map[string]corev1.Volume{}
	for _, volume := range index.template.Spec.Volumes {
		volumes[volume.Name] = volume
	}
	for _, container := range append(append([]corev1.Container{}, index.template.Spec.Containers...), index.template.Spec.InitContainers...) {
		for _, env := range container.EnvFrom {
			if env.ConfigMapRef != nil {
				add("ConfigMap", env.ConfigMapRef.Name, "", container.Name+" · 环境变量来源")
			}
			if env.SecretRef != nil {
				add("Secret", env.SecretRef.Name, "", container.Name+" · 环境变量来源（值隐藏）")
			}
		}
		for _, env := range container.Env {
			if env.ValueFrom == nil {
				continue
			}
			if ref := env.ValueFrom.ConfigMapKeyRef; ref != nil {
				add("ConfigMap", ref.Name, "", container.Name+" · 环境变量 "+env.Name+" ← "+ref.Key)
			}
			if ref := env.ValueFrom.SecretKeyRef; ref != nil {
				add("Secret", ref.Name, "", container.Name+" · 环境变量 "+env.Name+" ← "+ref.Key+"（值隐藏）")
			}
		}
		for _, mount := range container.VolumeMounts {
			volume := volumes[mount.Name]
			mountSource := func(kind, resource string, items []corev1.KeyToPath) {
				if mount.SubPathExpr != "" {
					add(kind, resource, "", container.Name+" · "+mount.MountPath+" · subPathExpr: "+mount.SubPathExpr)
					return
				}
				if len(items) == 0 && kind == "ConfigMap" && s.applicationFileScope(user, "config.read", ns, "configmap", resource) {
					if cm, err := s.clientset.CoreV1().ConfigMaps(ns).Get(ctx, resource, metav1.GetOptions{}); err == nil {
						keys := []string{}
						for key := range cm.Data {
							keys = append(keys, key)
						}
						for key := range cm.BinaryData {
							keys = append(keys, key)
						}
						sort.Strings(keys)
						for _, key := range keys {
							items = append(items, corev1.KeyToPath{Key: key, Path: key})
						}
					}
				}
				if len(items) == 0 {
					add(kind, resource, "", container.Name+" · "+mount.MountPath)
				}
				for _, item := range items {
					location := path.Join(mount.MountPath, item.Path)
					if mount.SubPath != "" {
						if mount.SubPath != item.Path {
							continue
						}
						location = mount.MountPath
					}
					add(kind, resource, item.Key, container.Name+" · "+location)
				}
			}
			if volume.ConfigMap != nil {
				mountSource("ConfigMap", volume.ConfigMap.Name, volume.ConfigMap.Items)
			}
			if volume.Secret != nil {
				mountSource("Secret", volume.Secret.SecretName, volume.Secret.Items)
			}
			if volume.Projected != nil {
				for _, projection := range volume.Projected.Sources {
					if projection.ConfigMap != nil {
						mountSource("ConfigMap", projection.ConfigMap.Name, projection.ConfigMap.Items)
					}
					if projection.Secret != nil {
						mountSource("Secret", projection.Secret.Name, projection.Secret.Items)
					}
				}
			}
			if volume.PersistentVolumeClaim != nil {
				index.Warnings = append(index.Warnings, container.Name+" · "+mount.MountPath+" 来自数据卷 "+volume.PersistentVolumeClaim.ClaimName+"，此处仅展示挂载定义。")
			}
		}
	}
	var plan appdeploy.NacosPlan
	if json.Unmarshal([]byte(index.template.Annotations["k3s-ops.io/nacos"]), &plan) != nil || !plan.Binding.Config {
		return
	}
	profile, ok := applicationNacosProfiles()[plan.Binding.Profile]
	valid := ok && profile.Namespace == ns && profile.Business == s.business(ns, index.Kind, index.Name) && profile.Instance == plan.Target.Instance && profile.Tenant == plan.Target.Tenant
	for _, ref := range plan.Binding.Configs {
		allowed := valid && containsStr(profile.ConfigGroups, ref.Group)
		file := applicationFile{Source: "config", Kind: "Nacos", Resource: ref.Group, Key: ref.DataID, Name: ref.DataID, Usages: []string{"Nacos · " + plan.Target.Tenant + " / " + ref.Group}, Available: allowed, nacos: &plan}
		if !allowed {
			file.Reason = "Nacos 关联与当前业务环境不一致，请在关联设置中核对"
		}
		index.add(file)
	}
}

func (s *Server) applicationRuntimeFiles(ctx context.Context, user string, index *applicationFileIndex) {
	ns := index.Namespace
	add := func(kind, name string, object any, usage string) {
		index.add(applicationFile{Source: "runtime", Kind: kind, Resource: name, Name: name + "." + strings.ToLower(kind) + ".yaml", Language: "yaml", Available: true, Usages: []string{usage}, object: object})
	}
	workloadKind := "Deployment"
	if index.Kind == "statefulset" {
		workloadKind = "StatefulSet"
	}
	add(workloadKind, index.Name, index.workload, "集群当前定义")
	selector := ""
	if object, ok := index.workload.(*appsv1.Deployment); ok {
		if object.Spec.Selector != nil {
			if sel, err := metav1.LabelSelectorAsSelector(object.Spec.Selector); err == nil {
				selector = sel.String()
			}
		}
	} else if object, ok := index.workload.(*appsv1.StatefulSet); ok && object.Spec.Selector != nil {
		if sel, err := metav1.LabelSelectorAsSelector(object.Spec.Selector); err == nil {
			selector = sel.String()
		}
	}
	owners := map[types.UID]bool{types.UID(index.UID): true}
	claims := map[string]bool{}
	for _, volume := range index.template.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil {
			claims[volume.PersistentVolumeClaim.ClaimName] = true
		}
	}
	if selector != "" {
		if index.Kind == "deployment" {
			sets, err := s.clientset.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
			if err == nil {
				for _, set := range sets.Items {
					for _, owner := range set.OwnerReferences {
						if owner.UID == types.UID(index.UID) && owner.Controller != nil && *owner.Controller {
							owners[set.UID] = true
						}
					}
				}
			} else {
				index.Warnings = append(index.Warnings, "暂时无法读取副本归属，Pod 清单可能不完整。")
			}
		}
		pods, err := s.clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err == nil {
			for _, pod := range pods.Items {
				for _, owner := range pod.OwnerReferences {
					if owners[owner.UID] && owner.Controller != nil && *owner.Controller {
						for _, volume := range pod.Spec.Volumes {
							if volume.PersistentVolumeClaim != nil {
								claims[volume.PersistentVolumeClaim.ClaimName] = true
							}
						}
						pod.APIVersion, pod.Kind = "v1", "Pod"
						add("Pod", pod.Name, pod.DeepCopy(), "当前应用的实际 Pod")
						break
					}
				}
			}
		} else {
			index.Warnings = append(index.Warnings, "暂时无法读取 Pod 清单。")
		}
	}
	services := map[string]bool{}
	if list, err := s.clientset.CoreV1().Services(ns).List(ctx, metav1.ListOptions{}); err == nil {
		for _, svc := range list.Items {
			matched := len(svc.Spec.Selector) > 0
			for key, value := range svc.Spec.Selector {
				actual, present := index.template.Labels[key]
				matched = matched && present && actual == value
			}
			if !matched || !s.applicationFileScope(user, "config.read", ns, "service", svc.Name) {
				continue
			}
			svc.APIVersion, svc.Kind = "v1", "Service"
			services[svc.Name] = true
			add("Service", svc.Name, svc.DeepCopy(), "Selector 关联当前应用")
		}
	} else {
		index.Warnings = append(index.Warnings, "暂时无法读取 Service 清单。")
	}
	if list, err := s.clientset.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{}); err == nil {
		for _, ingress := range list.Items {
			matched := ingress.Spec.DefaultBackend != nil && ingress.Spec.DefaultBackend.Service != nil && services[ingress.Spec.DefaultBackend.Service.Name]
			for _, rule := range ingress.Spec.Rules {
				if rule.HTTP != nil {
					for _, p := range rule.HTTP.Paths {
						matched = matched || p.Backend.Service != nil && services[p.Backend.Service.Name]
					}
				}
			}
			if !matched || !s.applicationFileScope(user, "config.read", ns, "ingress", ingress.Name) {
				continue
			}
			ingress.APIVersion, ingress.Kind = "networking.k8s.io/v1", "Ingress"
			add("Ingress", ingress.Name, ingress.DeepCopy(), "访问入口关联当前 Service")
		}
	} else {
		index.Warnings = append(index.Warnings, "暂时无法读取 Ingress 清单。")
	}
	claimNames := []string{}
	for name := range claims {
		claimNames = append(claimNames, name)
	}
	sort.Strings(claimNames)
	for _, name := range claimNames {
		if !s.applicationFileScope(user, "config.read", ns, "persistentvolumeclaim", name) {
			continue
		}
		if pvc, err := s.clientset.CoreV1().PersistentVolumeClaims(ns).Get(ctx, name, metav1.GetOptions{}); err == nil {
			pvc.APIVersion, pvc.Kind = "v1", "PersistentVolumeClaim"
			add("PersistentVolumeClaim", name, pvc, "当前工作负载或实际 Pod 使用的数据卷")
		}
	}
}

func (s *Server) applicationTemplateFiles(user string, index *applicationFileIndex) {
	business := s.business(index.Namespace, index.Kind, index.Name)
	if !s.auth.Can(user, "jenkins.read") || !s.auth.ScopeFor(user, "jenkins.read").Allows(index.Namespace, business) {
		index.Warnings = append(index.Warnings, "查看发布模板需要此业务环境的 Jenkins 读取权限。")
		return
	}
	job := normalizeJobPath(s.cat.Lookup(index.Namespace, index.Kind, index.Name).JenkinsJob)
	if !pipelinelayout.Allowed(business, index.Namespace, job) {
		index.Warnings = append(index.Warnings, "当前应用未关联可读取的托管流水线。")
		return
	}
	if s.jenkins == nil {
		index.Warnings = append(index.Warnings, "Jenkins 暂不可用。")
		return
	}
	raw, found, err := s.jenkins.Config(job)
	if err != nil || !found {
		index.Warnings = append(index.Warnings, "无法读取当前流水线模板，请稍后重试。")
		return
	}
	manifest, err := appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: index.Namespace, Kind: index.Kind, Name: index.Name, Business: business})
	if err != nil {
		index.Warnings = append(index.Warnings, "手工或 SCM 流水线没有平台托管模板；请以运行清单为准。")
		return
	}
	var object map[string]any
	if json.Unmarshal(manifest, &object) != nil {
		index.Warnings = append(index.Warnings, "发布模板格式无效。")
		return
	}
	workloadKind := "Deployment"
	if index.Kind == "statefulset" {
		workloadKind = "StatefulSet"
	}
	index.add(applicationFile{Source: "template", Kind: workloadKind, Resource: index.Name, Name: index.Name + ".template.yaml", Language: "yaml", Available: true, Usages: []string{job}, object: object})
}

func (s *Server) applicationFileBody(ctx context.Context, file applicationFile, index applicationFileIndex) (applicationFileContent, int, error) {
	out := applicationFileContent{ID: file.ID, Name: file.Name, Language: file.Language, ReadAt: time.Now().UTC().Format(time.RFC3339), Notice: "只读快照。"}
	if !file.Available {
		return out, 403, fmt.Errorf("%s", file.Reason)
	}
	var raw string
	switch file.Kind {
	case "ConfigMap":
		cm, err := s.clientset.CoreV1().ConfigMaps(index.Namespace).Get(ctx, file.Resource, metav1.GetOptions{})
		if err != nil {
			return out, 404, fmt.Errorf("ConfigMap 已删除或暂不可读取")
		}
		if file.Key == "" {
			cm.APIVersion, cm.Kind = "v1", "ConfigMap"
			file.object = cm
		} else if value, ok := cm.Data[file.Key]; ok {
			raw = value
			out.Notice = "ConfigMap 当前存储版本；运行容器可能尚未重新加载，需结合挂载方式与运行状态确认。"
		} else if _, ok := cm.BinaryData[file.Key]; ok {
			raw = "二进制配置，暂不支持文本预览。\n"
			out.Notice = "二进制配置仅展示文件信息。"
		} else {
			return out, 404, fmt.Errorf("配置键已删除，请刷新文件列表")
		}
	case "Secret":
		// Never serialize Secret.Data or StringData, including encoded values.
		secret, err := s.clientset.CoreV1().Secrets(index.Namespace).Get(ctx, file.Resource, metav1.GetOptions{})
		if err != nil {
			return out, 404, fmt.Errorf("Secret 已删除或暂不可读取")
		}
		if file.Key != "" {
			if _, exists := secret.Data[file.Key]; !exists {
				return out, 404, fmt.Errorf("Secret 键已删除，请刷新文件列表")
			}
			raw = applicationFileHidden + "\n"
			out.Redacted, out.Notice = true, "预览始终隐藏 Secret 值；复制和下载时按权限获取该键明文。"
		} else {
			keys := map[string]any{}
			for key := range secret.Data {
				keys[key] = applicationFileHidden
			}
			file.object = map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": secret.Name, "namespace": secret.Namespace}, "type": string(secret.Type), "data": keys}
			out.Redacted, out.Notice = true, "仅展示 Secret 引用与键名，所有值始终隐藏；复制单个键可按权限获取明文。"
		}
	case "Nacos":
		if s.nacos == nil {
			return out, 503, fmt.Errorf("Nacos 连接暂不可读取")
		}
		profile, ok := applicationNacosProfiles()[file.nacos.Binding.Profile]
		if !ok {
			return out, 409, fmt.Errorf("Nacos 关联已变化，请刷新列表")
		}
		client, err := s.nacosApplicationClient(ctx, profile)
		if err != nil {
			return out, 503, fmt.Errorf("Nacos 连接暂不可读取")
		}
		value, err := client.GetConfig(profile.Tenant, file.Resource, file.Key)
		if err != nil {
			return out, 503, fmt.Errorf("Nacos 配置不存在、连接不可用或应用账号无读取权限")
		}
		raw = value
		out.Notice = "Nacos 当前存储版本；服务是否已热更新请结合运行日志确认。"
	}
	if file.object != nil {
		data, err := json.Marshal(file.object)
		if err != nil {
			return out, 500, fmt.Errorf("无法生成清单")
		}
		var object map[string]any
		if json.Unmarshal(data, &object) != nil {
			return out, 500, fmt.Errorf("清单结构无效")
		}
		if file.Kind == "ConfigMap" {
			if values, ok := object["data"].(map[string]any); ok {
				for key, value := range values {
					if text, ok := value.(string); ok {
						values[key], _ = applicationFileText(key, text)
					}
				}
			}
			if values, ok := object["binaryData"].(map[string]any); ok {
				for key := range values {
					values[key] = "[BINARY CONTENT HIDDEN]"
				}
			}
		}
		object = applicationFileCleanManifest(object)
		safe, err := yaml.Marshal(object)
		if err != nil {
			return out, 500, fmt.Errorf("无法生成 YAML 清单")
		}
		raw = string(safe)
		out.Redacted = out.Redacted || strings.Contains(raw, applicationFileHidden)
		if file.Kind != "Secret" {
			out.Notice = "精简的集群 API 定义；已省略 status、托管字段及内部配置注解。"
		}
		if index.Source == "template" {
			out.Notice = "Jenkins 当前保存的发布模板；镜像和发布参数在执行时渲染，与实际运行清单分开展示。"
		}
	} else if file.Kind != "Secret" {
		var redacted bool
		raw, redacted = applicationFileText(file.Name, raw)
		out.Redacted = out.Redacted || redacted
	}
	if out.Redacted && file.Kind != "Secret" {
		if applicationFileRevealable(file.Kind) {
			out.Notice += " 预览已脱敏；复制和下载时按权限获取明文。"
		} else {
			out.Notice += " 复制和下载均使用此处展示的脱敏内容。"
		}
	}
	out.Content, out.Truncated = applicationFileTruncate(raw)
	return out, 200, nil
}

// applicationFileRevealable 报告某类文件是否开放“按权限取明文”（见 secret_reveal.go）。
func applicationFileRevealable(kind string) bool {
	return kind == "ConfigMap" || kind == "Nacos" || kind == "Secret"
}

func (s *Server) handleApplicationFiles(c *gin.Context) {
	s = s.forRequest(c)
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	source := c.DefaultQuery("source", "config")
	index, code, err := s.applicationFiles(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"), source)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if id := c.Param("fileId"); id != "" {
		for _, file := range index.Files {
			if file.ID != id {
				continue
			}
			content, status, err := s.applicationFileBody(ctx, file, index)
			if err != nil {
				Fail(c, status, "%s", err)
				return
			}
			s.OK(c, content)
			return
		}
		Fail(c, 409, "应用或文件关联已变化，请刷新文件列表")
		return
	}
	s.OK(c, index)
}
