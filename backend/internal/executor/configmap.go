package executor

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/registry"
)

// ---------- ConfigMap 变更（设计文档 §5.3：表单优先、diff 预览、dry-run、版本快照回滚） ----------

// CMChangePlan 配置变更预览。
type CMChangePlan struct {
	Namespace         string            `json:"namespace"`
	Name              string            `json:"name"`
	Added             []string          `json:"added,omitempty"`
	Removed           []string          `json:"removed,omitempty"`
	Changed           []string          `json:"changed,omitempty"`
	OldValues         map[string]string `json:"-"` // 不回传前端整个旧值集（diff 用键名列表足够；单键旧值见 preview 接口）
	NewValues         map[string]string `json:"-"`
	AffectedWorkloads []string          `json:"affectedWorkloads,omitempty"` // 引用该 CM 的 Deployment
	RestartHint       string            `json:"restartHint"`
	Allowed           bool              `json:"allowed"`
	Blockers          []string          `json:"blockers,omitempty"`
}

// PlanCMChange 生成配置变更计划。
func (e *Executor) PlanCMChange(ns, name string, newValues map[string]string) (*CMChangePlan, error) {
	plan := &CMChangePlan{Namespace: ns, Name: name, NewValues: newValues, RestartHint: "ConfigMap 更新不会自动重载，需滚动重启引用方或等待应用热加载"}
	if e.Registry.NamespaceFrozen(ns) {
		plan.Blockers = append(plan.Blockers, "所属环境已冻结，禁止写入操作")
	}
	cm, err := e.Cache.ConfigMaps.ConfigMaps(ns).Get(name)
	if err != nil {
		return nil, fmt.Errorf("ConfigMap %s/%s 不存在", ns, name)
	}
	old := cm.Data
	plan.OldValues = old
	for k, v := range newValues {
		ov, ok := old[k]
		switch {
		case !ok:
			plan.Added = append(plan.Added, k)
		case ov != v:
			plan.Changed = append(plan.Changed, k)
		}
	}
	for k := range old {
		if _, ok := newValues[k]; !ok {
			plan.Removed = append(plan.Removed, k)
		}
	}
	if len(plan.Added)+len(plan.Changed)+len(plan.Removed) == 0 {
		plan.Blockers = append(plan.Blockers, "没有发生任何变更")
	}
	// 引用方（提示影响面）
	plan.AffectedWorkloads = e.cmReferencedBy(ns, name)
	plan.Allowed = len(plan.Blockers) == 0
	return plan, nil
}

// cmReferencedBy 找出通过 envFrom/volumes/env valueFrom 引用该 CM 的 Deployment。
func (e *Executor) cmReferencedBy(ns, name string) []string {
	deps, _ := e.Cache.Deployments.Deployments(ns).List(labels.Everything())
	var out []string
	for _, d := range deps {
		tpl := d.Spec.Template.Spec
		hit := false
		for _, c := range tpl.Containers {
			for _, ef := range c.EnvFrom {
				if ef.ConfigMapRef != nil && ef.ConfigMapRef.Name == name {
					hit = true
				}
			}
			for _, ev := range c.Env {
				if ev.ValueFrom != nil && ev.ValueFrom.ConfigMapKeyRef != nil && ev.ValueFrom.ConfigMapKeyRef.Name == name {
					hit = true
				}
			}
		}
		for _, v := range tpl.Volumes {
			if v.ConfigMap != nil && v.ConfigMap.Name == name {
				hit = true
			}
		}
		if hit {
			out = append(out, "deployment/"+d.Name)
		}
	}
	return out
}

// SubmitCMChange 提交配置变更任务。
func (e *Executor) SubmitCMChange(actor, reason, ns, name string, newValues map[string]string) (string, error) {
	plan, err := e.PlanCMChange(ns, name, newValues)
	if err != nil {
		return "", err
	}
	if !plan.Allowed {
		return "", fmt.Errorf("预检未通过: %v", plan.Blockers)
	}
	job := &jobstore.Job{
		Type: "configmap-change", Actor: actor, Namespace: ns, Target: "configmap/" + name,
		Params: map[string]any{
			"added": plan.Added, "changed": plan.Changed, "removed": plan.Removed,
		},
		Reason: reason,
		Stages: []jobstore.Stage{{Name: "preflight"}, {Name: "dry-run"}, {Name: "execute"}, {Name: "verify"}},
	}
	job.ID = newJobID("cm")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.audit(actor, "configmap.change", ns, "configmap/"+name,
		fmt.Sprintf("新增%v 修改%v 删除%v（原因: %s）", plan.Added, plan.Changed, plan.Removed, reason), job.ID, "ok")
	go e.runCMChange(job.ID, ns, name, newValues)
	return job.ID, nil
}

func (e *Executor) runCMChange(jobID, ns, name string, newValues map[string]string) {
	e.markRunning(jobID, func() { e.runCMChangeLocked(jobID, ns, name, newValues) })
}

func (e *Executor) runCMChangeLocked(jobID, ns, name string, newValues map[string]string) {
	ctx := context.Background()

	// 预检
	e.Store.StartStage(jobID, "preflight")
	plan, err := e.PlanCMChange(ns, name, newValues)
	if err != nil || !plan.Allowed {
		detail := fmt.Sprint(err)
		if err == nil {
			detail = fmt.Sprint(plan.Blockers)
		}
		e.Store.EndStage(jobID, "preflight", false, jobstore.StateFailedPreflight, detail)
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "预检失败: "+detail)
		return
	}
	e.Store.EndStage(jobID, "preflight", true, "", fmt.Sprintf("新增%v 修改%v 删除%v", plan.Added, plan.Changed, plan.Removed))

	// 留存回滚快照（旧 data 全量）
	_ = e.Store.Mutate(jobID, func(j *jobstore.Job) error {
		snap := map[string]any{}
		for k, v := range plan.OldValues {
			snap[k] = v
		}
		j.PrevSnapshot = map[string]any{"data": snap}
		return nil
	})

	// dry-run + 执行
	e.Store.StartStage(jobID, "dry-run")
	if err := e.applyCM(ctx, ns, name, newValues, true); err != nil {
		e.Store.EndStage(jobID, "dry-run", false, jobstore.StateFailedPreflight, err.Error())
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "dry-run 失败: "+err.Error())
		return
	}
	e.Store.EndStage(jobID, "dry-run", true, "", "dry-run 通过")

	e.Store.StartStage(jobID, "execute")
	e.Store.SetState(jobID, jobstore.StateExecuting, "")
	if err := e.applyCM(ctx, ns, name, newValues, false); err != nil {
		e.Store.EndStage(jobID, "execute", false, jobstore.StateFailedExecute, err.Error())
		e.Store.SetState(jobID, jobstore.StateFailedExecute, "执行失败: "+err.Error())
		return
	}
	e.Store.EndStage(jobID, "execute", true, "", "已写入")

	// 验证：读回比较
	e.Store.StartStage(jobID, "verify")
	e.Store.SetState(jobID, jobstore.StateVerifying, "")
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	got, err := e.Clientset.CoreV1().ConfigMaps(ns).Get(vctx, name, metav1.GetOptions{})
	if err != nil || !reflect.DeepEqual(normalizeMap(got.Data), normalizeMap(newValues)) {
		detail := "读回不一致"
		if err != nil {
			detail = err.Error()
		}
		e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, detail)
		e.Store.SetState(jobID, jobstore.StatePartial, "验证失败: "+detail)
		return
	}
	e.Store.EndStage(jobID, "verify", true, "", "读回一致")
	e.Store.SetState(jobID, jobstore.StateSucceeded, "配置变更完成（提示：需滚动重启/热加载生效）")
}

func (e *Executor) applyCM(ctx context.Context, ns, name string, newValues map[string]string, dryRun bool) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cm, err := e.Clientset.CoreV1().ConfigMaps(ns).Get(cctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("读取 ConfigMap: %w", err)
	}
	cm.Data = newValues
	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	_, err = e.Clientset.CoreV1().ConfigMaps(ns).Update(cctx, cm, opts)
	return err
}

// RollbackCM 按任务快照回滚 ConfigMap。
func (e *Executor) RollbackCM(jobID, actor string) error {
	j, ok := e.Store.Get(jobID)
	if !ok || j.Type != "configmap-change" {
		return fmt.Errorf("任务 %s 不是配置变更任务", jobID)
	}
	snap, _ := j.PrevSnapshot["data"].(map[string]any)
	if snap == nil {
		return fmt.Errorf("任务缺少回滚快照")
	}
	restore := map[string]string{}
	for k, v := range snap {
		s, _ := v.(string)
		restore[k] = s
	}
	ns, cmName := j.Namespace, strings.TrimPrefix(j.Target, "configmap/")
	if err := e.applyCM(context.Background(), ns, cmName, restore, false); err != nil {
		return err
	}
	e.audit(actor, "configmap.rollback", ns, j.Target, "回滚至任务前快照", jobID, "ok")
	e.Store.SetState(jobID, j.State, "已回滚（"+time.Now().Format("15:04:05")+"）")
	return nil
}

// ---------- 环境创建（设计文档 §2.3/§5.5 简化版：建 NS + 打标 + 登记映射） ----------

// EnvPlan 环境创建计划。
type EnvPlan struct {
	EnvID               string            `json:"envId"`
	Name                string            `json:"name"`
	Namespace           string            `json:"namespace"`
	WillCreateNamespace bool              `json:"willCreateNamespace"`
	Labels              map[string]string `json:"labels"`
	Allowed             bool              `json:"allowed"`
	Blockers            []string          `json:"blockers,omitempty"`
}

// PlanEnv 环境创建预检。
func (e *Executor) PlanEnv(envID, name, namespace, owner string) (*EnvPlan, error) {
	p := &EnvPlan{
		EnvID: envID, Name: name, Namespace: namespace,
		Labels: map[string]string{
			"environmentId": envID,
			"owner":         owner,
			"managedBy":     "k3s-ops-platform",
		},
	}
	if envID == "" || name == "" || namespace == "" {
		p.Blockers = append(p.Blockers, "环境 ID/名称/命名空间均必填")
	}
	if envID == registry.UnassignedID || envID == "system" {
		p.Blockers = append(p.Blockers, "环境 ID 不可用（保留字）")
	}
	if _, exists := e.Registry.EnvironmentByID(envID); exists {
		p.Blockers = append(p.Blockers, "环境 ID 已存在")
	}
	if _, err := e.Cache.Namespaces.Get(namespace); err == nil {
		if e.Registry.ResolveNamespace(namespace) != registry.UnassignedID {
			p.Blockers = append(p.Blockers, "命名空间已存在且已映射到其他环境")
		} else {
			p.WillCreateNamespace = false // 已存在未归属 → 仅登记映射
		}
	} else {
		p.WillCreateNamespace = true
	}
	p.Allowed = len(p.Blockers) == 0
	return p, nil
}

// SubmitEnvCreate 提交环境创建任务。
func (e *Executor) SubmitEnvCreate(actor, envID, name, namespace, owner string) (string, error) {
	plan, err := e.PlanEnv(envID, name, namespace, owner)
	if err != nil {
		return "", err
	}
	if !plan.Allowed {
		return "", fmt.Errorf("预检未通过: %v", plan.Blockers)
	}
	job := &jobstore.Job{
		Type: "environment-create", Actor: actor, Namespace: namespace, Target: "environment/" + envID,
		Params: map[string]any{"name": name, "owner": owner, "willCreateNamespace": plan.WillCreateNamespace},
		Stages: []jobstore.Stage{{Name: "preflight"}, {Name: "execute"}, {Name: "verify"}, {Name: "register"}},
	}
	job.ID = newJobID("env")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.audit(actor, "env.create", namespace, "environment/"+envID, "创建环境 "+name, job.ID, "ok")
	go e.runEnvCreate(job.ID, plan)
	return job.ID, nil
}

func (e *Executor) runEnvCreate(jobID string, plan *EnvPlan) {
	e.markRunning(jobID, func() { e.runEnvCreateLocked(jobID, plan) })
}

func (e *Executor) runEnvCreateLocked(jobID string, plan *EnvPlan) {
	// execute：建 NS（如需）
	if plan.WillCreateNamespace {
		e.Store.StartStage(jobID, "execute")
		e.Store.SetState(jobID, jobstore.StateExecuting, "")
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, err := e.Clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: plan.Namespace, Labels: plan.Labels},
		}, metav1.CreateOptions{})
		cancel()
		if err != nil {
			e.Store.EndStage(jobID, "execute", false, jobstore.StateFailedExecute, err.Error())
			e.Store.SetState(jobID, jobstore.StateFailedExecute, "创建命名空间失败: "+err.Error())
			return
		}
		e.Store.EndStage(jobID, "execute", true, "", "命名空间 "+plan.Namespace+" 已创建")
	} else {
		e.Store.EndStage(jobID, "execute", true, "", "命名空间已存在，跳过创建")
	}

	// verify：NS Active
	e.Store.StartStage(jobID, "verify")
	deadline := time.Now().Add(30 * time.Second)
	active := false
	for time.Now().Before(deadline) {
		if ns, err := e.Cache.Namespaces.Get(plan.Namespace); err == nil && ns.Status.Phase == corev1.NamespaceActive {
			active = true
			break
		}
		time.Sleep(time.Second)
	}
	if !active {
		e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, "命名空间未进入 Active")
		e.Store.SetState(jobID, jobstore.StatePartial, "命名空间未 Active，需人工检查")
		return
	}
	e.Store.EndStage(jobID, "verify", true, "", "Active")

	// register：登记环境映射并持久化
	e.Store.StartStage(jobID, "register")
	env := registry.Environment{
		ID: plan.EnvID, Name: plan.Name, Kind: registry.KindBusiness,
		State: registry.StateActive, Owner: plan.Labels["owner"],
		Namespaces:  []string{plan.Namespace},
		Description: "由平台创建（操作中心可追溯）",
	}
	if err := e.Registry.AddEnvironment(env); err != nil {
		e.Store.EndStage(jobID, "register", false, jobstore.StatePartial, err.Error())
		e.Store.SetState(jobID, jobstore.StatePartial, "命名空间已创建但环境登记失败: "+err.Error())
		return
	}
	e.Store.EndStage(jobID, "register", true, "", "环境已登记")
	e.Store.SetState(jobID, jobstore.StateSucceeded, "环境创建完成")
}

func normalizeMap(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}
