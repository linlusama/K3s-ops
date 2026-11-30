package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

var environmentSensitiveName = regexp.MustCompile(`(?i)password|passwd|secret|token|credential|access.?key|private.?key|authentication`)
var environmentSensitiveValue = regexp.MustCompile(`(?i)(password|passwd|secret|token|access.?key)["']?\s*[:=]|://[^/@\s]+:[^/@\s]+@`)

type environmentVariable struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	Value     string `json:"value,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Key       string `json:"key,omitempty"`
	Inherited bool   `json:"inherited"`
	Masked    bool   `json:"masked"`
	Generated bool   `json:"generated,omitempty"`
	Persisted bool   `json:"persisted,omitempty"`
}
type environmentContainer struct {
	Name      string                `json:"name"`
	Image     string                `json:"image"`
	Variables []environmentVariable `json:"variables"`
	Sources   []string              `json:"sources"`
}
type workloadEnvironment struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Revision  string `json:"revision"`
	// EnvironmentRevision only covers state the environment editor can change
	// or rely on: container env/envFrom, referenced ConfigMap/Secret contents,
	// saved overrides, replicas and update strategy. Unrelated churn (status
	// writes, probe or scheduling edits, annotations, Jenkins config saves)
	// must not lock the editor out with a stale-revision 409.
	EnvironmentRevision string                     `json:"environmentRevision"`
	Business            string                     `json:"business"`
	Editable            bool                       `json:"editable"`
	Reason              string                     `json:"reason,omitempty"`
	Managed             bool                       `json:"managed"`
	Job                 string                     `json:"job,omitempty"`
	Replicas            int32                      `json:"replicas"`
	Strategy            string                     `json:"strategy"`
	Containers          []environmentContainer     `json:"containers"`
	Warnings            []string                   `json:"warnings"`
	ActiveChange        *environmentChangeProgress `json:"activeChange,omitempty"`
	Persistence         string                     `json:"persistence"`
	OverrideCount       int                        `json:"overrideCount"`
	workload            *environmentWorkload
	rawPipeline         string
	manifest            []byte
	overrides           *appdeploy.EnvironmentOverrides
}
type environmentWorkload struct {
	Namespace, Kind, Name, UID, Version string
	Generation                          int64
	Replicas                            int32
	Template                            corev1.PodTemplateSpec
	Selector                            *metav1.LabelSelector
	Terminating                         bool
	Labels, Annotations                 map[string]string
	Strategy                            string
	Mutable                             bool
	ClaimTemplates                      []string
}
type environmentChange struct {
	Container string `json:"container"`
	Name      string `json:"name"`
	Delete    bool   `json:"delete,omitempty"`
	Source    string `json:"source,omitempty"`
	Value     string `json:"value,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Key       string `json:"key,omitempty"`
}
type environmentInput struct {
	Revision            string              `json:"revision"`
	EnvironmentRevision string              `json:"environmentRevision"`
	Action              string              `json:"action"`
	Changes             []environmentChange `json:"changes"`
	Reason              string              `json:"reason"`
	RequestID           string              `json:"requestId"`
	Fingerprint         string              `json:"fingerprint"`
}
type environmentDifference struct {
	Container string `json:"container"`
	Name      string `json:"name"`
	Before    string `json:"before"`
	After     string `json:"after"`
}
type environmentPlan struct {
	Fingerprint string                  `json:"fingerprint"`
	Namespace   string                  `json:"namespace"`
	Kind        string                  `json:"kind"`
	Name        string                  `json:"name"`
	Action      string                  `json:"action"`
	Managed     bool                    `json:"managed"`
	Job         string                  `json:"job,omitempty"`
	Replicas    int32                   `json:"replicas"`
	Differences []environmentDifference `json:"differences"`
	Warnings    []string                `json:"warnings"`
	state       workloadEnvironment
	template    corev1.PodTemplateSpec
	edits       []appdeploy.EnvironmentEdit
	secret      *corev1.Secret
	next        string
	annotations map[string]string
	placement   *schedulingNode
}

func (s *Server) environmentWorkload(ctx context.Context, ns, kind, name string) (*environmentWorkload, error) {
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || kind != "deployment" && kind != "statefulset" {
		return nil, fmt.Errorf("工作负载标识无效")
	}
	w := &environmentWorkload{Namespace: ns, Kind: kind, Name: name, Replicas: 1, Mutable: true}
	if kind == "deployment" {
		d, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		w.UID, w.Version, w.Generation, w.Template, w.Labels, w.Annotations = string(d.UID), d.ResourceVersion, d.Generation, *d.Spec.Template.DeepCopy(), d.Labels, d.Annotations
		w.Selector, w.Terminating = d.Spec.Selector, d.DeletionTimestamp != nil
		if d.Spec.Replicas != nil {
			w.Replicas = *d.Spec.Replicas
		}
		w.Strategy, w.Mutable = string(d.Spec.Strategy.Type), !d.Spec.Paused && d.DeletionTimestamp == nil
	} else {
		d, err := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		w.UID, w.Version, w.Generation, w.Template, w.Labels, w.Annotations = string(d.UID), d.ResourceVersion, d.Generation, *d.Spec.Template.DeepCopy(), d.Labels, d.Annotations
		w.Selector, w.Terminating = d.Spec.Selector, d.DeletionTimestamp != nil
		if d.Spec.Replicas != nil {
			w.Replicas = *d.Spec.Replicas
		}
		w.Strategy = string(d.Spec.UpdateStrategy.Type)
		for _, claim := range d.Spec.VolumeClaimTemplates {
			w.ClaimTemplates = append(w.ClaimTemplates, claim.Name)
		}
		w.Mutable = d.DeletionTimestamp == nil && d.Spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType
		if r := d.Spec.UpdateStrategy.RollingUpdate; r != nil && r.Partition != nil && *r.Partition > 0 {
			w.Mutable = false
		}
	}
	return w, nil
}

func environmentRow(e corev1.EnvVar, inherited bool) environmentVariable {
	v := environmentVariable{Name: e.Name, Source: "value", Value: e.Value, Inherited: inherited}
	if appdeploy.MiddlewareEnvironmentPreset(e) {
		return v // Present an unconfigured field, not the implementation's empty map.
	}
	if e.ValueFrom != nil {
		v.Value = ""
		switch {
		case e.ValueFrom.SecretKeyRef != nil:
			r := e.ValueFrom.SecretKeyRef
			v.Source, v.Resource, v.Key, v.Masked = "secret", r.Name, r.Key, true
		case e.ValueFrom.ConfigMapKeyRef != nil:
			r := e.ValueFrom.ConfigMapKeyRef
			v.Source, v.Resource, v.Key = "configmap", r.Name, r.Key
		case e.ValueFrom.FieldRef != nil:
			v.Source, v.Key, v.Generated = "field", e.ValueFrom.FieldRef.FieldPath, true
		default:
			v.Source, v.Generated = "runtime", true
		}
	} else if environmentSensitiveName.MatchString(e.Name) || environmentSensitiveValue.MatchString(e.Value) {
		v.Masked, v.Value = true, ""
	}
	return v
}

func (s *Server) environmentReferenceAllowed(user, ns, kind, name string) bool {
	grant := s.auth.ScopeFor(user, "config.read")
	return !grant.Restricted() || s.newRequestScope(grant).allowed(kind, ns, name)
}

func (s *Server) readWorkloadEnvironment(ctx context.Context, user, ns, kind, name string) (workloadEnvironment, int, error) {
	out := workloadEnvironment{Namespace: ns, Kind: kind, Name: name, Containers: []environmentContainer{}, Warnings: []string{}}
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || kind != "deployment" && kind != "statefulset" {
		return out, 400, fmt.Errorf("工作负载标识无效")
	}
	w, err := s.environmentWorkload(ctx, ns, kind, name)
	if err != nil {
		code := 502
		if apierrors.IsNotFound(err) {
			code = 404
		}
		return out, code, fmt.Errorf("无法读取当前工作负载，请刷新后重试")
	}
	out.workload, out.UID, out.Replicas, out.Strategy = w, w.UID, w.Replicas, w.Strategy
	out.Business = s.business(ns, kind, name)
	out.Job = normalizeJobPath(s.cat.Lookup(ns, kind, name).JenkinsJob)
	if !s.deploymentScope(user, appdeploy.Spec{Namespace: ns, Business: out.Business}) {
		return out, 403, fmt.Errorf("工作负载不在当前业务和环境授权范围内")
	}
	out.Managed = w.Labels["app.kubernetes.io/managed-by"] == "k3s-ops" && w.Labels["k3s-ops.io/deployment-id"] != ""
	out.overrides, err = appdeploy.ReadEnvironmentOverrides(w.Annotations, ns, kind, name, w.UID)
	if err != nil {
		out.Warnings = append(out.Warnings, err.Error())
	}
	persisted := map[string]bool{}
	if out.overrides != nil {
		out.OverrideCount = len(out.overrides.Variables)
		for _, v := range out.overrides.Variables {
			persisted[v.Container+"/"+v.Name] = !v.Delete
		}
	}
	versions := map[string]string{}
	configMaps := map[string]*corev1.ConfigMap{}
	secrets := map[string]*corev1.Secret{}
	load := func(source, resource string) {
		key := source + "/" + resource
		if _, seen := versions[key]; seen {
			return
		}
		versions[key] = "unavailable"
		if !s.environmentReferenceAllowed(user, ns, source, resource) {
			return
		}
		if source == "configmap" {
			v, e := s.clientset.CoreV1().ConfigMaps(ns).Get(ctx, resource, metav1.GetOptions{})
			if e == nil {
				versions[key], configMaps[resource] = v.ResourceVersion, v
			}
		} else {
			v, e := s.clientset.CoreV1().Secrets(ns).Get(ctx, resource, metav1.GetOptions{})
			if e == nil && v.Type != corev1.SecretTypeServiceAccountToken {
				versions[key], secrets[resource] = v.ResourceVersion, v
			}
		}
	}
	for _, c := range w.Template.Spec.Containers {
		container := environmentContainer{Name: c.Name, Image: c.Image, Variables: []environmentVariable{}, Sources: []string{}}
		rows := map[string]environmentVariable{}
		for _, from := range c.EnvFrom {
			source, resource := "", ""
			if from.ConfigMapRef != nil {
				source, resource = "configmap", from.ConfigMapRef.Name
			}
			if from.SecretRef != nil {
				source, resource = "secret", from.SecretRef.Name
			}
			if resource == "" {
				continue
			}
			load(source, resource)
			container.Sources = append(container.Sources, source+" / "+resource)
			if source == "configmap" && configMaps[resource] != nil {
				for key, value := range configMaps[resource].Data {
					v := environmentRow(corev1.EnvVar{Name: from.Prefix + key, Value: value}, true)
					v.Source, v.Resource, v.Key = source, resource, key
					rows[v.Name] = v
				}
			} else if source == "secret" && secrets[resource] != nil {
				for key := range secrets[resource].Data {
					rows[from.Prefix+key] = environmentVariable{Name: from.Prefix + key, Source: source, Resource: resource, Key: key, Inherited: true, Masked: true}
				}
			} else {
				out.Warnings = append(out.Warnings, resource+" 的键值未展开，请核对来源资源或读取权限。")
			}
		}
		for _, env := range c.Env {
			v := environmentRow(env, false)
			if v.Source == "configmap" || v.Source == "secret" {
				load(v.Source, v.Resource)
				if v.Source == "configmap" && configMaps[v.Resource] != nil {
					value := configMaps[v.Resource].Data[v.Key]
					v.Masked = environmentSensitiveName.MatchString(v.Name) || environmentSensitiveValue.MatchString(value)
					if !v.Masked {
						v.Value = value
					}
				}
			}
			if out.Managed && (strings.HasPrefix(v.Name, "SW_") || w.Template.Annotations["k3s-ops.io/nacos"] != "" && (appdeploy.ManagedNacosVariable(v.Name) || v.Name == "SERVER_PORT")) {
				v.Generated = true
			}
			rows[v.Name] = v
		}
		for _, row := range rows {
			row.Persisted = persisted[c.Name+"/"+row.Name]
			container.Variables = append(container.Variables, row)
		}
		sort.Slice(container.Variables, func(i, j int) bool { return container.Variables[i].Name < container.Variables[j].Name })
		out.Containers = append(out.Containers, container)
	}
	out.Editable = s.auth.Can(user, "applications.configure") && s.auth.Can(user, "pods.restart") && s.auth.Can(user, "config.read") && s.auth.ScopeFor(user, "applications.configure", "pods.restart", "config.read").Allows(ns, out.Business) && s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns) && w.Mutable && w.Replicas > 0
	if !out.Editable {
		out.Reason = "需要应用配置和 Pod 重启权限；环境须可写，服务须有副本且使用自动更新策略。OnDelete、分区更新和暂停的服务请使用维护入口。"
	}
	if out.Editable {
		if _, err := s.environmentWriteClient(ns); err != nil {
			out.Editable = false
			out.Reason = err.Error()
		}
	}
	if out.Managed {
		if s.jenkins == nil || out.Job == "" {
			out.Editable, out.Reason = false, "此托管应用缺少可用的发布流水线，暂不能同步环境变量。"
		} else {
			raw, exists, e := s.jenkins.Config(out.Job)
			if e != nil || !exists {
				out.Editable, out.Reason = false, "暂时无法读取发布配置，请稍后重试。"
			} else {
				out.manifest, e = appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: out.Business})
				if e != nil {
					out.Editable, out.Reason = false, "运行资源与托管流水线归属不一致，请先核对。"
				} else {
					out.rawPipeline = raw
				}
			}
		}
	}
	if _, e := appdeploy.ReadEnvironmentOverrides(w.Annotations, ns, kind, name, w.UID); e != nil {
		out.Editable = false
		out.Reason = "当前应用的独立环境变量记录无法校验，请先核对资源归属。"
	}
	out.Persistence = "workload"
	if out.Managed {
		out.Persistence = "pipeline"
	}
	if s.jobs != nil {
		for _, j := range s.jobs.List(10000) {
			if j.Type == "application-environment" && j.Namespace == ns && j.Target == kind+"/"+name && !j.State.Terminal() {
				out.ActiveChange = s.environmentProgress(user, j)
				break
			}
		}
	}
	out.Revision = appdeploy.Hash([]any{w.UID, w.Generation, w.Replicas, w.Template, w.Labels, w.Annotations, versions, out.rawPipeline})
	out.EnvironmentRevision = environmentRevisionHash(w, configMaps, secrets)
	return out, 200, nil
}

// environmentRevisionHash scopes concurrency protection to what the
// environment editor reads and writes. ResourceVersion churn from status
// writes or sync loops, unrelated spec edits (image, probes, scheduling),
// annotation housekeeping and Jenkins config saves are deliberately excluded;
// the execute path still re-verifies them before applying anything.
func environmentRevisionHash(w *environmentWorkload, configMaps map[string]*corev1.ConfigMap, secrets map[string]*corev1.Secret) string {
	envSpec := map[string]any{}
	for _, c := range w.Template.Spec.Containers {
		envSpec[c.Name] = []any{c.Env, c.EnvFrom}
	}
	configData := map[string]map[string]string{}
	for name, cm := range configMaps {
		if cm == nil {
			continue
		}
		data := map[string]string{}
		for k, v := range cm.Data {
			data[k] = v
		}
		for k, v := range cm.BinaryData {
			data[k] = appdeploy.Hash([]byte(v))
		}
		configData["configmap/"+name] = data
	}
	for name, s := range secrets {
		if s == nil {
			continue
		}
		data := map[string]string{}
		for k, v := range s.Data {
			data[k] = appdeploy.Hash([]byte(v))
		}
		configData["secret/"+name] = data
	}
	return appdeploy.Hash([]any{w.UID, w.Replicas, w.Strategy, envSpec, w.Annotations[appdeploy.EnvironmentOverridesAnnotation], configData})
}

func (s *Server) handleWorkloadEnvironment(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	state, code, err := s.readWorkloadEnvironment(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"))
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, state)
}

func bindEnvironmentInput(c *gin.Context) (environmentInput, bool) {
	var req environmentInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024*1024)
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) || len(req.Changes) > 128 || len(strings.TrimSpace(req.Reason)) < 2 || len(req.Reason) > 1200 || req.Action != "save-restart" && req.Action != "restart" {
		Fail(c, 400, "环境变量、操作原因或请求编号无效")
		return req, false
	}
	return req, true
}

func (s *Server) patchEnvironment(ctx context.Context, w *environmentWorkload, template corev1.PodTemplateSpec, annotations map[string]string, dry bool) error {
	// Status updates also change resourceVersion. Compare configuration first,
	// then bind the patch to a fresh version so health polling is not a false edit.
	fresh, err := s.environmentWorkload(ctx, w.Namespace, w.Kind, w.Name)
	if err != nil || !sameEnvironmentConfiguration(w, fresh) {
		return fmt.Errorf("工作负载配置已变化")
	}
	w = fresh
	writer, err := s.environmentWriteClient(w.Namespace)
	if err != nil {
		return err
	}
	patch := []map[string]any{{"op": "test", "path": "/metadata/uid", "value": w.UID}, {"op": "test", "path": "/metadata/resourceVersion", "value": w.Version}, {"op": "replace", "path": "/spec/template", "value": template}}
	if annotations != nil {
		patch = append(patch, map[string]any{"op": "add", "path": "/metadata/annotations", "value": annotations})
	}
	data, _ := json.Marshal(patch)
	opts := metav1.PatchOptions{}
	if dry {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	if w.Kind == "deployment" {
		_, err := writer.AppsV1().Deployments(w.Namespace).Patch(ctx, w.Name, types.JSONPatchType, data, opts)
		return err
	}
	_, err = writer.AppsV1().StatefulSets(w.Namespace).Patch(ctx, w.Name, types.JSONPatchType, data, opts)
	return err
}

func sameEnvironmentConfiguration(before, after *environmentWorkload) bool {
	return before != nil && after != nil && before.UID == after.UID && before.Generation == after.Generation && before.Replicas == after.Replicas && before.Mutable == after.Mutable && before.Strategy == after.Strategy && reflect.DeepEqual(before.Template, after.Template) && reflect.DeepEqual(before.Labels, after.Labels) && reflect.DeepEqual(before.Annotations, after.Annotations)
}
