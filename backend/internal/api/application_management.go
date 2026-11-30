package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/releases"
	appsv1 "k8s.io/api/apps/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

var applicationManagement sync.Mutex

type applicationIdentity struct {
	Namespace   string `json:"namespace"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Business    string `json:"business"`
	Revision    string `json:"revision"`
	Exists      bool   `json:"runtimeExists"`
	JenkinsJob  string `json:"jenkinsJob,omitempty"`
	entry       catalog.Entry
	workload    *applicationRemovalResource
	podLabels   map[string]string
}
type applicationRemovalResource struct {
	Kind    string    `json:"kind"`
	Name    string    `json:"name"`
	UID     types.UID `json:"uid"`
	Action  string    `json:"action"`
	Reason  string    `json:"reason,omitempty"`
	Version string    `json:"-"`
	Hash    string    `json:"-"`
	Object  any       `json:"-"`
}
type applicationRemovalPlan struct {
	Identity    applicationIdentity          `json:"identity"`
	Resources   []applicationRemovalResource `json:"resources"`
	Pipeline    *applicationRemovalPipeline  `json:"pipeline,omitempty"`
	Preserved   []string                     `json:"preserved"`
	Warnings    []string                     `json:"warnings"`
	Fingerprint string                       `json:"fingerprint"`
	Reason      string                       `json:"reason"`
}

func removalResource(kind string, meta metav1.Object, spec, object any) applicationRemovalResource {
	annotations := map[string]string{}
	for k, v := range meta.GetAnnotations() {
		if k != "deployment.kubernetes.io/revision" {
			annotations[k] = v
		}
	}
	return applicationRemovalResource{Kind: kind, Name: meta.GetName(), UID: meta.GetUID(), Version: meta.GetResourceVersion(), Action: "delete", Hash: gatewayHash([]any{meta.GetUID(), meta.GetLabels(), annotations, meta.GetOwnerReferences(), spec}), Object: object}
}
func (s *Server) applicationIdentity(ctx context.Context, c *gin.Context) (applicationIdentity, error) {
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	out := applicationIdentity{Namespace: ns, Kind: kind, Name: name}
	if (kind != "deployment" && kind != "statefulset") || len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return out, gatewayErr(400, "应用目标无效")
	}
	out.entry = s.cat.Lookup(ns, kind, name)
	out.DisplayName = out.entry.DisplayName
	out.Business = s.business(ns, kind, name)
	out.JenkinsJob = normalizeJobPath(out.entry.JenkinsJob)
	if !s.accessScope(c).Allows(ns, out.Business) {
		return out, gatewayErr(403, "该应用不在业务与命名空间授权范围内")
	}
	env, registered := s.reg.EnvironmentByID(s.reg.ResolveNamespace(ns))
	if !registered || string(env.Kind) != "business" {
		return out, gatewayErr(403, "仅业务环境支持管理应用")
	}
	var err error
	if kind == "deployment" {
		var d *appsv1.Deployment
		d, err = s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			r := removalResource(kind, d, d.Spec, d)
			out.workload = &r
			out.podLabels = d.Spec.Template.Labels
		}
	} else {
		var d *appsv1.StatefulSet
		d, err = s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			r := removalResource(kind, d, d.Spec, d)
			out.workload = &r
			out.podLabels = d.Spec.Template.Labels
		}
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return out, gatewayErr(503, "无法核对应用运行资源，请稍后重试")
	}
	out.Exists = out.workload != nil
	if !out.Exists {
		registered := false
		for _, e := range s.cat.List() {
			if e.Namespace == ns && e.Kind == kind && e.Name == name {
				registered = true
				break
			}
		}
		for _, j := range s.jobs.LatestTargets("", func(j *jobstore.Job) bool {
			return j.Namespace == ns && j.Target == kind+"/"+name && (j.Type == "application-create" || j.Type == "application-config" || (j.Type == "application-delete" && j.State == jobstore.StateSucceeded || j.Type == "application-migrate" && j.Params["cutover"] == true))
		}) {
			if j.Type != "application-delete" && j.Type != "application-migrate" {
				registered = true
				if out.JenkinsJob == "" {
					out.JenkinsJob, _ = j.Params["jenkinsJob"].(string)
				}
			}
		}
		if !registered {
			return out, gatewayErr(404, "应用已不存在，请刷新列表")
		}
	}
	uid := types.UID("")
	if out.Exists {
		uid = out.workload.UID
	}
	out.Revision = gatewayHash([]any{out.entry, uid})
	return out, nil
}
func (s *Server) handleApplicationIdentity(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	out, err := s.applicationIdentity(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, out)
}
func (s *Server) handleApplicationRename(c *gin.Context) {
	var req struct {
		DisplayName string `json:"displayName"`
		Revision    string `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "业务名称格式无效")
		return
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if err := catalog.ValidateDisplayName(req.DisplayName); err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	state, err := s.applicationIdentity(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if req.Revision == "" || req.Revision != state.Revision {
		Fail(c, 409, "应用信息已变化，请重新打开改名窗口")
		return
	}
	for _, j := range s.jobs.List(10000) {
		if (j.Type == "application-delete" || j.Type == "application-migrate") && !j.State.Terminal() && j.Namespace == state.Namespace && j.Target == state.Kind+"/"+state.Name {
			Fail(c, 409, "应用正在删除，请等待任务结束")
			return
		}
	}
	next := state.entry
	next.DisplayName = req.DisplayName
	if err = s.cat.CompareAndSwap(state.entry, &next); err != nil {
		Fail(c, 409, "名称未保存：%s", err)
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "application.rename", Namespace: state.Namespace, Target: state.Kind + "/" + state.Name, Summary: state.DisplayName + " → " + req.DisplayName, Result: "ok", SourceIP: audit.ClientIP(c.Request)})
	state.DisplayName = req.DisplayName
	state.entry = next
	uid := types.UID("")
	if state.Exists {
		uid = state.workload.UID
	}
	state.Revision = gatewayHash([]any{next, uid})
	s.OK(c, state)
}
func (s *Server) applicationRemovalIdle(state applicationIdentity) error {
	if s.reg.NamespaceFrozen(state.Namespace) {
		return gatewayErr(409, "当前环境已冻结，不能删除应用")
	}
	for _, j := range s.jobs.List(10000) {
		if !j.State.Terminal() && ((j.Namespace == state.Namespace && j.Target == state.Kind+"/"+state.Name) || (state.JenkinsJob != "" && j.Params["jenkinsJob"] == state.JenkinsJob)) {
			return gatewayErr(409, "应用已有进行中的任务，请等待完成后再删除")
		}
	}
	if state.JenkinsJob != "" {
		if s.releases != nil {
			for _, r := range s.releases.List() {
				if normalizeJobPath(r.Job) == state.JenkinsJob && releases.Active(r) {
					return gatewayErr(409, "应用仍有发布或运行验证任务，请先核对结果")
				}
			}
		}
		if s.jenkins == nil {
			return gatewayErr(409, "无法确认关联 Jenkins 任务空闲，请先检查排队与构建状态")
		}
		if _, exists, err := s.jenkins.Config(state.JenkinsJob); err != nil || exists && s.jenkins.Idle(state.JenkinsJob) != nil {
			return gatewayErr(409, "无法确认关联 Jenkins 任务空闲，请先检查排队与构建状态")
		}
	}
	return nil
}
func controllerOwnedBy(meta metav1.Object, uid types.UID) bool {
	for _, r := range meta.GetOwnerReferences() {
		if r.UID == uid && r.Controller != nil && *r.Controller {
			return true
		}
	}
	return false
}
func externalOwner(meta metav1.Object, uid types.UID) bool {
	for _, r := range meta.GetOwnerReferences() {
		if r.UID != uid {
			return true
		}
	}
	return false
}
func ingressBackends(i *netv1.Ingress) []string {
	out := []string{}
	if i.Spec.DefaultBackend != nil {
		if i.Spec.DefaultBackend.Service == nil {
			return []string{""}
		}
		out = append(out, i.Spec.DefaultBackend.Service.Name)
	}
	for _, r := range i.Spec.Rules {
		if r.HTTP != nil {
			for _, p := range r.HTTP.Paths {
				if p.Backend.Service == nil {
					out = append(out, "")
				} else {
					out = append(out, p.Backend.Service.Name)
				}
			}
		}
	}
	return out
}
func (s *Server) applicationRemovalPlan(ctx context.Context, c *gin.Context, reason string) (*applicationRemovalPlan, error) {
	if utf8.RuneCountInString(strings.TrimSpace(reason)) < 2 || utf8.RuneCountInString(reason) > 1200 {
		return nil, gatewayErr(400, "请填写删除原因（2–1200 字符）")
	}
	state, err := s.applicationIdentity(ctx, c)
	if err != nil {
		return nil, err
	}
	if err = s.applicationRemovalIdle(state); err != nil {
		return nil, err
	}
	p := &applicationRemovalPlan{Identity: state, Reason: reason, Resources: []applicationRemovalResource{}, Preserved: []string{"PVC / PV 与持久化数据", "ConfigMap / Secret 与 Nacos 配置", "Harbor 镜像", "共用 Jenkins 业务目录、环境视图与凭据", "平台变更任务与操作记录"}, Warnings: []string{"删除只影响当前命名空间；应用及其专属入口将停止服务。"}}
	p.Pipeline, err = s.removalPipeline(state)
	if err != nil {
		return nil, err
	}
	if p.Pipeline != nil {
		switch p.Pipeline.Action {
		case "delete":
			p.Warnings = append(p.Warnings, "将删除自动生成的专属 Jenkins 任务，包括发布脚本和该任务的构建历史。")
		case "retain":
			p.Warnings = append(p.Warnings, "保留的关联 Jenkins 流水线仍可能再次发布此应用，请核对外部触发器。")
		}
	}
	if state.workload != nil {
		var meta metav1.Object
		switch d := state.workload.Object.(type) {
		case *appsv1.Deployment:
			meta = d
		case *appsv1.StatefulSet:
			meta = d
			if policy := d.Spec.PersistentVolumeClaimRetentionPolicy; policy != nil && policy.WhenDeleted == appsv1.DeletePersistentVolumeClaimRetentionPolicyType {
				return nil, gatewayErr(409, "此 StatefulSet 会随删除自动清理 PVC，请先将数据保留策略改为 Retain")
			}
		}
		if len(meta.GetOwnerReferences()) > 0 {
			return nil, gatewayErr(409, "此工作负载由其他控制器管理，请从其所属资源执行删除")
		}
		if err = s.applicationRemovalNetwork(ctx, state, p); err != nil {
			return nil, err
		}
		p.Resources = append(p.Resources, *state.workload)
	} else {
		p.Warnings = append(p.Warnings, "当前工作负载不存在，将按清理范围删除应用登记和专属流水线；无法确认归属的遗留入口保留。")
	}
	fingerprints := []any{state.Revision, reason}
	if p.Pipeline != nil {
		fingerprints = append(fingerprints, []any{p.Pipeline.Job, p.Pipeline.Action, p.Pipeline.Hash, p.Pipeline.Reason})
	}
	for _, r := range p.Resources {
		fingerprints = append(fingerprints, []any{r.Kind, r.Name, r.Action, r.UID, r.Hash})
	}
	p.Fingerprint = gatewayHash(fingerprints)
	return p, nil
}
func (s *Server) applicationRemovalNetwork(ctx context.Context, state applicationIdentity, p *applicationRemovalPlan) error {
	ns := state.Namespace
	services, err := s.clientset.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对 Service 关联")
	}
	ingresses, err := s.clientset.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对 Ingress 关联")
	}
	ownership, err := s.readWorkloadServiceOwnership(ctx, ns, state.workload.UID)
	if err != nil {
		return err
	}
	related, exclusive := map[string]bool{}, map[string]bool{}
	serviceRows := []applicationRemovalResource{}
	for _, v := range services.Items {
		if len(v.Spec.Selector) == 0 || !labels.SelectorFromSet(v.Spec.Selector).Matches(labels.Set(state.podLabels)) {
			continue
		}
		related[v.Name] = true
		sel := labels.SelectorFromSet(v.Spec.Selector)
		shared := externalOwner(&v, state.workload.UID) || ownership.shared(sel)
		row := removalResource("service", &v, v.Spec, &v)
		if shared {
			row.Action = "retain"
			row.Reason = "由其他工作负载共享或管理"
		} else {
			exclusive[v.Name] = true
		}
		serviceRows = append(serviceRows, row)
	}
	for _, v := range ingresses.Items {
		refs := ingressBackends(&v)
		hit, only := false, len(refs) > 0 && !externalOwner(&v, state.workload.UID)
		for _, name := range refs {
			hit = hit || related[name]
			only = only && exclusive[name]
		}
		if !hit {
			continue
		}
		row := removalResource("ingress", &v, v.Spec, &v)
		if !only {
			row.Action = "retain"
			row.Reason = "共享路由或外部控制器管理"
		}
		p.Resources = append(p.Resources, row)
	}
	p.Resources = append(p.Resources, serviceRows...)
	plannedDelete := map[types.UID]bool{}
	for _, r := range p.Resources {
		if r.Action == "delete" {
			plannedDelete[r.UID] = true
		}
	}
	for _, v := range services.Items {
		for _, o := range v.OwnerReferences {
			if o.UID == state.workload.UID && !plannedDelete[v.UID] {
				return gatewayErr(409, "存在无法确认独占归属的自动回收 Service，请先解除回收关系")
			}
		}
	}
	for _, v := range ingresses.Items {
		for _, o := range v.OwnerReferences {
			if o.UID == state.workload.UID && !plannedDelete[v.UID] {
				return gatewayErr(409, "共享或未关联 Ingress 会被自动回收，请先解除回收关系")
			}
		}
	}

	// Kubernetes garbage collection must not remove preserved configuration or data.
	deleting := map[types.UID]bool{}
	for uid := range ownership.controllers {
		deleting[uid] = true
	}
	for _, pod := range ownership.pods {
		for _, owner := range pod.OwnerReferences {
			if ownership.controllers[owner.UID] {
				deleting[pod.UID] = true
			}
		}
	}
	for _, r := range p.Resources {
		if r.Action == "delete" {
			deleting[r.UID] = true
		}
	}
	wouldBeCollected := func(meta metav1.Object) bool {
		for _, o := range meta.GetOwnerReferences() {
			if deleting[o.UID] {
				return true
			}
		}
		return false
	}
	for _, r := range p.Resources {
		if r.Action == "retain" && wouldBeCollected(r.Object.(metav1.Object)) {
			return gatewayErr(409, "共享入口存在自动回收关系，请先解除该关系再删除应用")
		}
	}
	pvcs, err := s.clientset.CoreV1().PersistentVolumeClaims(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对数据卷保留关系")
	}
	for _, v := range pvcs.Items {
		if wouldBeCollected(&v) {
			return gatewayErr(409, "存在随应用或 Pod 回收的 PVC，请先解除自动回收关系以保留数据")
		}
	}
	if s.metadata == nil {
		return gatewayErr(503, "配置元数据校验尚未就绪")
	}
	for _, resource := range []string{"configmaps", "secrets"} {
		items, err := s.metadata.Resource(schema.GroupVersionResource{Version: "v1", Resource: resource}).Namespace(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return gatewayErr(503, "无法核对配置与密钥保留关系")
		}
		for _, v := range items.Items {
			if wouldBeCollected(&v) {
				return gatewayErr(409, "存在随应用回收的配置或密钥，请先解除自动回收关系以保留配置")
			}
		}
	}
	sort.Slice(p.Resources, func(i, j int) bool {
		if p.Resources[i].Kind != p.Resources[j].Kind {
			return p.Resources[i].Kind < p.Resources[j].Kind
		}
		return p.Resources[i].Name < p.Resources[j].Name
	})
	return nil
}
func (s *Server) removeApplicationResource(ctx context.Context, ns string, r applicationRemovalResource, dry bool) error {
	if !dry {
		var current applicationRemovalResource
		var err error
		switch r.Kind {
		case "deployment":
			v, e := s.clientset.AppsV1().Deployments(ns).Get(ctx, r.Name, metav1.GetOptions{})
			err = e
			if e == nil {
				current = removalResource(r.Kind, v, v.Spec, v)
			}
		case "statefulset":
			v, e := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, r.Name, metav1.GetOptions{})
			err = e
			if e == nil {
				current = removalResource(r.Kind, v, v.Spec, v)
			}
		case "service":
			v, e := s.clientset.CoreV1().Services(ns).Get(ctx, r.Name, metav1.GetOptions{})
			err = e
			if e == nil {
				current = removalResource(r.Kind, v, v.Spec, v)
			}
		case "ingress":
			v, e := s.clientset.NetworkingV1().Ingresses(ns).Get(ctx, r.Name, metav1.GetOptions{})
			err = e
			if e == nil {
				current = removalResource(r.Kind, v, v.Spec, v)
			}
		}
		if err != nil {
			return err
		}
		if current.UID != r.UID || current.Hash != r.Hash {
			return fmt.Errorf("资源内容已变化，请重新核对")
		}
		r.Version = current.Version
	}
	opt := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &r.UID, ResourceVersion: &r.Version}}
	if dry {
		opt.DryRun = []string{metav1.DryRunAll}
	}
	policy := metav1.DeletePropagationForeground
	switch r.Kind {
	case "deployment":
		opt.PropagationPolicy = &policy
		return s.clientset.AppsV1().Deployments(ns).Delete(ctx, r.Name, opt)
	case "statefulset":
		opt.PropagationPolicy = &policy
		return s.clientset.AppsV1().StatefulSets(ns).Delete(ctx, r.Name, opt)
	case "service":
		return s.clientset.CoreV1().Services(ns).Delete(ctx, r.Name, opt)
	case "ingress":
		return s.clientset.NetworkingV1().Ingresses(ns).Delete(ctx, r.Name, opt)
	}
	return fmt.Errorf("不支持的资源类型")
}
func (s *Server) dryRunApplicationRemoval(ctx context.Context, p *applicationRemovalPlan) error {
	for _, r := range p.Resources {
		if r.Action == "delete" {
			if r.UID == "" {
				return gatewayErr(409, "资源标识缺失，请刷新后重试")
			}
			if err := s.removeApplicationResource(ctx, p.Identity.Namespace, r, true); err != nil {
				return gatewayErr(409, "Kubernetes 删除预检未通过："+r.Kind+"/"+r.Name+"；请核对资源版本与删除权限")
			}
		}
	}
	return nil
}
func (s *Server) handleApplicationRemovalPlan(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "请填写删除原因")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	p, err := s.applicationRemovalPlan(ctx, c, strings.TrimSpace(req.Reason))
	if err == nil {
		err = s.dryRunApplicationRemoval(ctx, p)
	}
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, p)
}
func (s *Server) handleApplicationRemoval(c *gin.Context) {
	var req struct {
		Reason       string `json:"reason"`
		Fingerprint  string `json:"fingerprint"`
		RequestID    string `json:"requestId"`
		Confirmation string `json:"confirmation"`
	}
	if c.ShouldBindJSON(&req) != nil || !requestIDRE.MatchString(req.RequestID) || req.Fingerprint == "" {
		Fail(c, 400, "需要有效的删除计划与请求编号")
		return
	}
	if req.Confirmation != c.Param("ns")+"/"+c.Param("name") {
		Fail(c, 400, "请准确输入命名空间/资源名称以确认删除")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "任务服务尚未就绪")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	req.Reason = strings.TrimSpace(req.Reason)
	hash := gatewayHash([]any{c.Param("ns"), c.Param("kind"), c.Param("name"), req.Reason, req.Fingerprint})
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Type != "application-delete" || old.Actor != actor(c) || old.Params["requestHash"] != hash || !s.forRequest(c).allowedTask(old) {
			Fail(c, 409, "请求编号已用于其他操作")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	p, err := s.applicationRemovalPlan(ctx, c, req.Reason)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if req.Fingerprint != p.Fingerprint {
		Fail(c, 409, "资源或关联关系已变化，请重新核对删除范围")
		return
	}
	if err = s.dryRunApplicationRemoval(ctx, p); err != nil {
		gatewayFail(c, err)
		return
	}
	// Backup full resource manifests privately; API jobs contain metadata only.
	dir := filepath.Join(s.cfg.DataDir, "application-deletions", req.RequestID)
	if err = os.MkdirAll(dir, 0700); err != nil {
		Fail(c, 500, "无法建立删除前备份，尚未删除资源")
		return
	}
	backup := []any{p.Identity.entry}
	for _, r := range p.Resources {
		if r.Action == "delete" {
			backup = append(backup, r.Object)
		}
	}
	raw, _ := json.MarshalIndent(backup, "", "  ")
	if err = os.WriteFile(filepath.Join(dir, "resources.json"), raw, 0600); err != nil {
		Fail(c, 500, "删除前备份失败，尚未删除资源")
		return
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "application-delete", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: p.Identity.Namespace, Target: p.Identity.Kind + "/" + p.Identity.Name, Reason: req.Reason, Params: map[string]any{"business": p.Identity.Business, "jenkinsJob": p.Identity.JenkinsJob, "requestHash": hash, "resources": p.Resources, "pipeline": p.Pipeline}, Stages: []jobstore.Stage{{Name: "核对流水线清理"}, {Name: "删除专属访问入口"}, {Name: "删除运行资源"}, {Name: "清理 Jenkins 流水线"}, {Name: "验证删除结果"}}}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "删除任务保存失败，尚未删除资源")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.delete", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Summary: j.Reason, Result: "accepted", SourceIP: audit.ClientIP(c.Request)})
	go s.runApplicationRemoval(j, p)
	s.OK(c, gin.H{"jobId": j.ID})
}
func (s *Server) applicationRemovalVerified(ctx context.Context, p *applicationRemovalPlan) (bool, error) {
	for _, r := range p.Resources {
		if r.Action != "delete" {
			continue
		}
		var err error
		switch r.Kind {
		case "deployment":
			_, err = s.clientset.AppsV1().Deployments(p.Identity.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
		case "statefulset":
			_, err = s.clientset.AppsV1().StatefulSets(p.Identity.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
		case "service":
			_, err = s.clientset.CoreV1().Services(p.Identity.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
		case "ingress":
			_, err = s.clientset.NetworkingV1().Ingresses(p.Identity.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
		}
		if err == nil {
			return false, nil
		}
		if !apierrors.IsNotFound(err) {
			return false, err
		}
	}
	return true, nil
}
func (s *Server) runApplicationRemoval(j *jobstore.Job, p *applicationRemovalPlan) {
	defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, j.ID); s.deployment.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(s.deployment.ctx, 3*time.Minute)
	defer cancel()
	fail := func(message string) {
		if current, ok := s.jobs.Get(j.ID); ok && current.State == jobstore.StateVerifying {
			s.jobs.EndStage(j.ID, "验证删除结果", false, jobstore.StateFailedVerify, message)
		}
		s.jobs.SetState(j.ID, jobstore.StatePartial, message)
		s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.delete.result", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Result: message})
	}
	s.jobs.SetState(j.ID, jobstore.StateExecuting, "")
	s.jobs.StartStage(j.ID, "核对流水线清理")
	if !s.auth.Can(j.Actor, "applications.delete") || !s.auth.ScopeFor(j.Actor, "applications.delete").Allows(j.Namespace, p.Identity.Business) || s.reg.NamespaceFrozen(j.Namespace) {
		s.jobs.EndStage(j.ID, "核对流水线清理", false, jobstore.StateFailedPreflight, "权限已变化或环境已冻结，尚未删除资源")
		fail("权限已变化或环境已冻结，尚未删除资源")
		return
	}
	if err := s.prepareRemovalPipeline(p, filepath.Join(s.cfg.DataDir, "application-deletions", j.ID)); err != nil {
		s.jobs.EndStage(j.ID, "核对流水线清理", false, jobstore.StateFailedPreflight, err.Error())
		fail(err.Error())
		return
	}
	preflightDetail := "清理范围已核对，无需停用关联流水线"
	if p.Pipeline != nil && p.Pipeline.Action == "delete" {
		preflightDetail = "清理范围已核对；专属流水线已停用"
	}
	s.jobs.EndStage(j.ID, "核对流水线清理", true, "", preflightDetail)
	for _, stage := range []string{"删除专属访问入口", "删除运行资源"} {
		s.jobs.StartStage(j.ID, stage)
		for _, r := range p.Resources {
			if r.Action != "delete" || ((r.Kind == "deployment" || r.Kind == "statefulset") != (stage == "删除运行资源")) {
				continue
			}
			if err := s.removeApplicationResource(ctx, j.Namespace, r, false); err != nil && !apierrors.IsNotFound(err) {
				message := "删除未全部完成：" + r.Kind + "/" + r.Name + " 写入未确认，请刷新后核对；备份与历史记录保留"
				s.jobs.EndStage(j.ID, stage, false, jobstore.StateFailedExecute, message)
				fail(message)
				return
			}
			s.jobs.AppendLog(j.ID, "已提交删除 "+r.Kind+"/"+r.Name)
		}
		s.jobs.EndStage(j.ID, stage, true, "", "删除请求已提交")
	}
	s.jobs.StartStage(j.ID, "清理 Jenkins 流水线")
	if err := s.removeApplicationPipeline(p); err != nil {
		s.jobs.EndStage(j.ID, "清理 Jenkins 流水线", false, jobstore.StateFailedExecute, err.Error())
		fail("运行资源已提交删除，流水线清理待完成：" + err.Error())
		return
	}
	detail := "没有需要删除的专属流水线"
	if p.Pipeline != nil && p.Pipeline.Action == "delete" {
		detail = "专属 Jenkins 流水线与脚本已清理"
	}
	s.jobs.EndStage(j.ID, "清理 Jenkins 流水线", true, "", detail)
	s.jobs.SetState(j.ID, jobstore.StateVerifying, "")
	s.jobs.StartStage(j.ID, "验证删除结果")
	for {
		done, err := s.applicationRemovalVerified(ctx, p)
		if err != nil {
			fail("删除请求已提交，暂时无法确认资源回收结果，请核对变更任务")
			return
		}
		if done {
			break
		}
		select {
		case <-ctx.Done():
			fail("资源仍在终止或被重新创建，请核对终止中的 Pod、Finalizer 与外部发布任务")
			return
		case <-time.After(time.Second):
		}
	}
	applicationManagement.Lock()
	err := s.cat.CompareAndSwap(p.Identity.entry, nil)
	applicationManagement.Unlock()
	if err != nil {
		fail("运行资源已删除，台账信息发生变化，应用登记未清理，请刷新后重新核对")
		return
	}
	s.jobs.EndStage(j.ID, "验证删除结果", true, "", "运行资源与专属访问入口已确认删除")
	result := "应用登记、运行资源与专属访问入口已清理；数据、配置、镜像与平台操作记录保留"
	if p.Pipeline != nil && p.Pipeline.Action == "delete" {
		result = "应用登记、运行资源、专属入口及自动生成的 Jenkins 流水线已清理；数据、配置、镜像与平台操作记录保留"
	}
	s.jobs.SetState(j.ID, jobstore.StateSucceeded, result)
	s.audit.Record(audit.Entry{Actor: j.Actor, Action: "application.delete.result", Namespace: j.Namespace, Target: j.Target, JobID: j.ID, Result: "succeeded"})
}
