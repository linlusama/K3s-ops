package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type workloadResources struct {
	Namespace   string                         `json:"namespace"`
	Kind        string                         `json:"kind"`
	Name        string                         `json:"name"`
	Revision    string                         `json:"revision"`
	Business    string                         `json:"business"`
	Replicas    int32                          `json:"replicas"`
	Editable    bool                           `json:"editable"`
	Reason      string                         `json:"reason,omitempty"`
	SyncWarning string                         `json:"syncWarning,omitempty"`
	Managed     bool                           `json:"managed"`
	Job         string                         `json:"job,omitempty"`
	Containers  []appdeploy.ContainerResources `json:"containers"`
	Pending     []appdeploy.ContainerResources `json:"pending"`
	state       workloadEnvironment
}
type resourceInput struct {
	Revision    string                         `json:"revision"`
	Resources   []appdeploy.ContainerResources `json:"resources"`
	Reason      string                         `json:"reason"`
	RequestID   string                         `json:"requestId"`
	Fingerprint string                         `json:"fingerprint"`
}

func (s *Server) readWorkloadResources(ctx context.Context, user, ns, kind, name string) (workloadResources, int, error) {
	out := workloadResources{Namespace: ns, Kind: kind, Name: name, Containers: []appdeploy.ContainerResources{}, Pending: []appdeploy.ContainerResources{}}
	w, err := s.environmentWorkload(ctx, ns, kind, name)
	if err != nil {
		return out, 404, fmt.Errorf("无法读取当前应用运行资源")
	}
	business := s.business(ns, kind, name)
	if !s.deploymentScope(user, appdeploy.Spec{Namespace: ns, Business: business}) {
		return out, 403, fmt.Errorf("应用不在当前业务和名称空间授权范围内")
	}
	state := workloadEnvironment{Namespace: ns, Kind: kind, Name: name, UID: w.UID, Replicas: w.Replicas, Strategy: w.Strategy, Business: business, workload: w}
	state.Job = normalizeJobPath(s.cat.Lookup(ns, kind, name).JenkinsJob)
	state.Managed = w.Labels["app.kubernetes.io/managed-by"] == "k3s-ops" && w.Labels["k3s-ops.io/deployment-id"] != ""
	out.Business, out.Replicas, out.Managed, out.Job = business, w.Replicas, state.Managed, state.Job
	out.Editable = s.auth.Can(user, "applications.configure") && s.auth.Can(user, "pods.restart") && s.auth.ScopeFor(user, "applications.configure", "pods.restart").Allows(ns, business) && s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns) && w.Mutable && w.Replicas > 0
	if !out.Editable {
		out.Reason = "需要应用配置和 Pod 重启权限；环境须可写，应用须有副本且支持自动滚动更新。"
	}
	if out.Editable {
		if _, e := s.environmentWriteClient(ns); e != nil {
			out.Editable = false
			out.Reason = e.Error()
		}
	}
	for _, c := range w.Template.Spec.Containers {
		out.Containers = append(out.Containers, appdeploy.ReadContainerResources(c))
	}
	if state.Managed || state.Job != "" {
		if s.jenkins == nil || state.Job == "" {
			out.Editable = false
			out.Reason = "此应用缺少可用流水线，暂不能保留后续发布的资源额度。"
		} else {
			raw, exists, e := s.jenkins.Config(state.Job)
			if e != nil || !exists {
				out.Editable = false
				out.Reason = "暂时无法读取发布流水线，请稍后重试。"
			} else {
				// Keep the linked pipeline in revision checks and private backups,
				// even when its handwritten manifest cannot be safely rewritten.
				state.rawPipeline = raw
				manifest, e := appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: business})
				if e != nil {
					if state.Managed {
						out.Editable = false
						out.Reason = "平台发布模板无法校验，暂不能安全同步资源额度，请先修复关联流水线。"
					} else {
						out.SyncWarning = "已关联手工 Jenkins 流水线。本次只更新当前环境的运行资源，不改写流水线；后续发布可能覆盖这些额度，请在流水线中保持一致。"
					}
				} else {
					state.Managed = true
					out.Managed = true
					state.rawPipeline = raw
					state.manifest = manifest
					if settings, e := appdeploy.ReadRuntimeSettings(manifest); e == nil && len(out.Containers) == 1 {
						v := out.Containers[0]
						v.CPURequest = settings.CPURequest
						v.CPULimit = settings.CPULimit
						v.MemoryRequest = settings.MemoryRequest
						v.MemoryLimit = settings.MemoryLimit
						if !reflect.DeepEqual(v, out.Containers[0]) {
							out.Pending = append(out.Pending, v)
						}
					}
				}
			}
		}
	}
	state.Revision = appdeploy.Hash([]any{w.UID, w.Generation, w.Replicas, w.Template, w.Labels, w.Annotations, state.rawPipeline})
	out.Revision = state.Revision
	out.state = state
	return out, 200, nil
}
func (s *Server) handleWorkloadResources(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	value, code, err := s.readWorkloadResources(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"))
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, value)
}
func bindResourceInput(c *gin.Context) (resourceInput, bool) {
	var req resourceInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64*1024)
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) || len(req.Resources) < 1 || len(req.Resources) > 20 || len(strings.TrimSpace(req.Reason)) < 2 || len(req.Reason) > 1200 {
		Fail(c, 400, "资源额度、操作原因或请求编号无效")
		return req, false
	}
	return req, true
}
func (s *Server) planWorkloadResources(ctx context.Context, user, ns, kind, name string, req resourceInput) (environmentPlan, int, error) {
	var p environmentPlan
	state, code, err := s.readWorkloadResources(ctx, user, ns, kind, name)
	if err != nil {
		return p, code, err
	}
	if !state.Editable {
		return p, 403, fmt.Errorf("%s", state.Reason)
	}
	if req.Revision == "" || req.Revision != state.Revision {
		return p, 409, fmt.Errorf("应用或发布配置已变化，请刷新资源配置后重新核对")
	}
	if state.Job != "" && s.jenkins != nil {
		if err = s.jenkins.Idle(state.Job); err != nil {
			return p, 409, fmt.Errorf("发布流水线正在运行、排队或暂不可核对，请稍后再调整资源")
		}
	}
	p = environmentPlan{Namespace: ns, Kind: kind, Name: name, Action: "resources", Managed: state.Managed, Job: state.Job, Replicas: state.Replicas, state: state.state, template: *state.state.workload.Template.DeepCopy(), Differences: []environmentDifference{}, Warnings: []string{"调整当前应用容器的 CPU / 内存后将滚动更新 Pod；镜像、副本、环境变量和访问入口保持当前配置。"}}
	if state.Managed {
		p.Warnings = append(p.Warnings, "资源额度同步到原 Jenkins 流水线，后续发布继续使用；其他尚未发布的配置不在本次生效。")
	} else if state.SyncWarning != "" {
		p.Warnings = append(p.Warnings, state.SyncWarning)
	}
	if state.Replicas == 1 || state.state.Strategy == "Recreate" {
		p.Warnings = append(p.Warnings, "当前应用为单副本或重建策略，更新时可能短暂不可用。")
	}
	seen := map[string]bool{}
	for _, v := range req.Resources {
		if seen[v.Container] {
			return p, 400, fmt.Errorf("同一容器不能重复设置资源")
		}
		seen[v.Container] = true
		index := -1
		for i, c := range p.template.Spec.Containers {
			if c.Name == v.Container {
				index = i
				break
			}
		}
		if index < 0 {
			return p, 400, fmt.Errorf("目标容器不存在")
		}
		current := p.template.Spec.Containers[index]
		next, e := appdeploy.ApplyContainerResources(current.Resources, v)
		if e != nil {
			return p, 400, e
		}
		p.template.Spec.Containers[index].Resources = next
	}
	ranges, e := s.clientset.CoreV1().LimitRanges(ns).List(ctx, metav1.ListOptions{})
	if e != nil {
		return p, 503, fmt.Errorf("无法读取此名称空间的 LimitRange")
	}
	normalized, e := resourceDefaults(p.template.Spec, ranges.Items)
	if e != nil {
		return p, 409, e
	}
	effective := []appdeploy.ContainerResources{}
	for index, c := range p.template.Spec.Containers {
		if !seen[c.Name] {
			continue
		}
		before := appdeploy.ReadContainerResources(state.state.workload.Template.Spec.Containers[index])
		raw := appdeploy.ReadContainerResources(c)
		// Reflect the effective defaults in preview, the saved Jenkins manifest and
		// readiness verification, including requests defaulting to a supplied limit.
		c.Resources = normalized.Containers[index].Resources
		p.template.Spec.Containers[index].Resources = c.Resources
		after := appdeploy.ReadContainerResources(c)
		effective = append(effective, after)
		if appdeploy.Hash(raw) != appdeploy.Hash(after) {
			p.Warnings = append(p.Warnings, "容器 "+c.Name+" 未填写的额度已按 Kubernetes / LimitRange 默认值补齐，请核对下方实际变更。")
		}
		for _, row := range []struct{ name, before, after string }{{"CPU 申请", before.CPURequest, after.CPURequest}, {"CPU 上限", before.CPULimit, after.CPULimit}, {"内存申请", before.MemoryRequest, after.MemoryRequest}, {"内存上限", before.MemoryLimit, after.MemoryLimit}} {
			if row.before != row.after {
				p.Differences = append(p.Differences, environmentDifference{Container: c.Name, Name: row.name, Before: row.before, After: row.after})
			}
		}
	}

	if len(p.Differences) == 0 {
		return p, 400, fmt.Errorf("资源额度没有变化")
	}
	if p.template.Annotations == nil {
		p.template.Annotations = map[string]string{}
	}
	p.template.Annotations["k3s-ops.io/environment-change"] = req.RequestID
	if state.Managed {
		spec := appdeploy.Spec{Namespace: ns, Kind: kind, Name: name, Business: state.Business, RuntimeAppliedHash: state.state.workload.Annotations[appdeploy.RuntimeSettingsAnnotation]}
		next, e := appdeploy.UpdateManagedResources(state.state.manifest, spec, effective)
		if e != nil {
			return p, 409, e
		}
		p.next, e = appdeploy.ReplaceManagedManifest(state.state.rawPipeline, spec, next)
		if e != nil {
			return p, 409, fmt.Errorf("无法同步流水线的资源额度：%w", e)
		}
		live, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": state.state.workload.Annotations}, "spec": map[string]any{"replicas": p.Replicas, "template": p.template}})
		actual, ae := appdeploy.ReadRuntimeSettings(live)
		desired, de := appdeploy.ReadRuntimeSettings(next)
		if ae == nil && de == nil && appdeploy.Hash(actual) == appdeploy.Hash(desired) {
			p.annotations = map[string]string{}
			for k, v := range state.state.workload.Annotations {
				p.annotations[k] = v
			}
			p.annotations[appdeploy.RuntimeSettingsAnnotation] = appdeploy.Hash(desired)
		}
	}
	p.Fingerprint = appdeploy.Hash([]any{state.Revision, req.Resources, effective, ranges.Items, req.Reason, req.RequestID})
	warnings, preflightErr := s.resourcePreflight(ctx, p)
	if preflightErr != nil {
		return p, 409, preflightErr
	}
	p.Warnings = append(p.Warnings, warnings...)
	if err = s.patchEnvironment(ctx, state.state.workload, p.template, p.annotations, true); err != nil {
		return p, 409, fmt.Errorf("资源写入预检未通过，请核对名称空间配额、LimitRange 或当前配置：%w", err)
	}
	return p, 200, nil
}
func (s *Server) handleWorkloadResourcesPlan(c *gin.Context) {
	req, ok := bindResourceInput(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	p, code, err := s.planWorkloadResources(ctx, actor(c), c.Param("ns"), c.Param("kind"), c.Param("name"), req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	s.OK(c, p)
}
func (s *Server) handleWorkloadResourcesSubmit(c *gin.Context) {
	req, ok := bindResourceInput(c)
	if !ok {
		return
	}
	if s.deployment == nil || s.jobs == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	ns, kind, name, user := c.Param("ns"), c.Param("kind"), c.Param("name"), actor(c)
	hash := appdeploy.Hash([]any{ns, kind, name, req.Resources, req.Reason, req.Revision})
	if old, exists := s.jobs.Get(req.RequestID); exists {
		if old.Type != "application-resources" || old.Actor != user || old.Params["requestHash"] != hash {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	for _, j := range s.jobs.List(10000) {
		if !j.State.Terminal() && j.Namespace == ns && j.Target == kind+"/"+name {
			Fail(c, 409, "此应用已有进行中的变更，请先查看任务结果")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	p, code, err := s.planWorkloadResources(ctx, user, ns, kind, name, req)
	if err != nil {
		Fail(c, code, "%s", err)
		return
	}
	if req.Fingerprint == "" || req.Fingerprint != p.Fingerprint {
		Fail(c, 409, "资源配置已变化，请重新核对")
		return
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "application-resources", Actor: user, ClusterID: s.cfg.ClusterID, Namespace: ns, Target: kind + "/" + name, Reason: req.Reason, Params: map[string]any{"requestHash": hash, "business": p.state.Business, "managed": p.Managed, "jenkinsJob": p.Job, "resources": req.Resources}, Stages: []jobstore.Stage{{Name: "检查当前配置"}, {Name: "保存发布配置"}, {Name: "更新并重启"}, {Name: "等待实例就绪"}}}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "无法保存变更任务，尚未修改资源")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: user, Action: "application.resources", Namespace: ns, Target: j.Target, JobID: j.ID, Summary: "业务=" + p.state.Business, Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go s.runWorkloadEnvironment(j, p)
	s.OK(c, gin.H{"jobId": j.ID})
}
