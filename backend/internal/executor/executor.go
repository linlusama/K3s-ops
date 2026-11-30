// Package executor 受控写操作执行引擎（设计文档 §5.2/§5.3/§7.2）。
// 所有写操作走统一状态机：预检 → (待审批) → dry-run → 执行 → 验证 → 成功/回滚；
// 执行前再次校验环境冻结与台账门禁；扩容验证失败自动恢复旧副本值。
package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/registry"
)

// Executor 任务执行器。
type Executor struct {
	Store       *jobstore.Store
	Audit       *audit.Log
	Cache       *k8s.Cache
	Clientset   *kubernetes.Clientset
	Catalog     *catalog.Catalog
	Registry    *registry.Registry
	Assets      *AssetLog
	APIEndpoint string // API VIP（入群安装 K3S_URL）

	mu      sync.Mutex
	running map[string]bool // 防重复执行

	JoinSecretsMu sync.Mutex
	JoinSecrets   map[string]JoinSecrets // jobID -> 敏感凭据（仅内存，任务结束删除）

	ApproveMu  sync.Mutex
	Approvable map[string]func(jobID, actor string) // jobID -> 审批续跑函数（§8.1 双人审批）
}

// New 构造执行器。
func New(st *jobstore.Store, lg *audit.Log, cache *k8s.Cache, cs *kubernetes.Clientset, cat *catalog.Catalog, reg *registry.Registry, assets *AssetLog, apiEndpoint string) *Executor {
	return &Executor{Store: st, Audit: lg, Cache: cache, Clientset: cs, Catalog: cat, Registry: reg, Assets: assets, APIEndpoint: apiEndpoint, running: map[string]bool{}, JoinSecrets: map[string]JoinSecrets{}, Approvable: map[string]func(jobID, actor string){}}
}

// ---------- 扩缩容 ----------

// ScalePlan 预检结果（POST scale-plans 响应）。
type ScalePlan struct {
	Namespace string   `json:"namespace"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Current   int32    `json:"current"`
	Target    int32    `json:"target"`
	Ready     int32    `json:"ready"`
	Allowed   bool     `json:"allowed"`
	Blockers  []string `json:"blockers,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	// 容量估算
	PerPodCPUMilli      int64         `json:"perPodCpuMilli,omitempty"`
	PerPodMemBytes      int64         `json:"perPodMemBytes,omitempty"`
	ClusterFreeCPUMilli int64         `json:"clusterFreeCpuMilli,omitempty"`
	ClusterFreeMemBytes int64         `json:"clusterFreeMemBytes,omitempty"`
	Catalog             catalog.Entry `json:"catalog"`
}

// PlanScale 生成扩缩容计划（只读预检，不产生任务）。
func (e *Executor) PlanScale(ns, kind, name string, target int32) (*ScalePlan, error) {
	plan := &ScalePlan{Namespace: ns, Kind: kind, Name: name, Target: target}

	if kind != "deployment" {
		plan.Blockers = append(plan.Blockers, "仅开放 Deployment 扩缩容；StatefulSet（MySQL/ES/Redis 等）需走专属向导（设计文档 §5.2）")
		return plan, nil
	}
	d, err := e.Cache.Deployments.Deployments(ns).Get(name)
	if err != nil {
		return nil, fmt.Errorf("Deployment %s/%s 不存在", ns, name)
	}
	cur := int32(0)
	if d.Spec.Replicas != nil {
		cur = *d.Spec.Replicas
	}
	plan.Current = cur
	plan.Ready = d.Status.ReadyReplicas
	plan.Catalog = e.Catalog.Lookup(ns, kind, name)

	// 环境冻结
	if e.Registry.NamespaceFrozen(ns) {
		plan.Blockers = append(plan.Blockers, "所属环境已冻结，禁止写入操作")
	}
	// 台账门禁：扩容须已通过多实例验收；缩容放行但受 min 限制
	if target > cur && plan.Catalog.MultiInstance != catalog.MITested {
		plan.Blockers = append(plan.Blockers, "服务台账未通过多实例验收（"+string(plan.Catalog.MultiInstance)+"）——需确认会话/定时任务/幂等后，由管理员在台账中放开")
	}
	// min/max
	if plan.Catalog.MinReplicas > 0 && target < int32(plan.Catalog.MinReplicas) {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf("低于台账最小副本数 %d", plan.Catalog.MinReplicas))
	}
	maxRep := int32(plan.Catalog.MaxReplicas)
	if maxRep == 0 {
		maxRep = cur * 2
		if maxRep < 4 {
			maxRep = 4
		}
	}
	if target > maxRep {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf("超过台账最大副本数 %d（默认上限=当前×2 与 4 取大）", maxRep))
	}
	if target == cur {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf("目标副本数与当前值相同（%d）", cur))
	}
	// HPA 冲突（设计文档 §5.2：不得与 HPA 反复抢写）
	if e.hpaControls(ns, name) {
		plan.Blockers = append(plan.Blockers, "该 Deployment 由 HPA 管理，请修改 HPA 的 min/max 而非直接改副本")
	}

	// 容量估算：per-pod requests × 增量 vs 集群余量
	if cpu, mem := perPodRequests(d); cpu > 0 || mem > 0 {
		plan.PerPodCPUMilli, plan.PerPodMemBytes = cpu, mem
		delta := int64(target - cur)
		if delta > 0 {
			freeCPU, freeMem := e.clusterFree()
			plan.ClusterFreeCPUMilli, plan.ClusterFreeMemBytes = freeCPU, freeMem
			if cpu*delta > freeCPU || mem*delta > freeMem {
				plan.Blockers = append(plan.Blockers, "集群可调度余量不足（估算，最终以 Scheduler 判定为准）")
			} else if cpu*delta > freeCPU/2 || mem*delta > freeMem/2 {
				plan.Warnings = append(plan.Warnings, "将占用集群剩余可调度容量的一半以上")
			}
		}
	} else {
		plan.Warnings = append(plan.Warnings, "该服务未设置 resources.requests，容量估算不可靠")
	}
	if target < cur {
		plan.Warnings = append(plan.Warnings, "缩容会触发滚动下线，请确认连接排空与最小可用数")
	}

	plan.Allowed = len(plan.Blockers) == 0
	return plan, nil
}

// SubmitScale 提交扩缩容任务（后台异步执行）。
func (e *Executor) SubmitScale(actor, reason, ns, kind, name string, target int32) (string, error) {
	// 提交前先跑一次预检（不通过的直接拒绝，不产生任务）
	plan, err := e.PlanScale(ns, kind, name, target)
	if err != nil {
		return "", err
	}
	if !plan.Allowed {
		return "", fmt.Errorf("预检未通过: %v", plan.Blockers)
	}
	job := &jobstore.Job{
		Type: "scale", Actor: actor, Namespace: ns, Target: kind + "/" + name,
		Params: map[string]any{"replicas": target, "current": plan.Current},
		Reason: reason,
		Stages: []jobstore.Stage{
			{Name: "preflight"}, {Name: "dry-run"}, {Name: "execute"}, {Name: "verify"},
		},
	}
	job.ID = newJobID("scale")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.audit(actor, "scale.execute", ns, kind+"/"+name, fmt.Sprintf("%d → %d（原因: %s）", plan.Current, target, reason), job.ID, "ok")
	go e.runScale(job.ID, ns, kind, name, target, plan.Current)
	return job.ID, nil
}

func (e *Executor) runScale(jobID, ns, kind, name string, target, prevCurrent int32) {
	e.markRunning(jobID, func() { e.runScaleLocked(jobID, ns, kind, name, target, prevCurrent) })
}

func (e *Executor) runScaleLocked(jobID, ns, kind, name string, target, prevCurrent int32) {
	// 阶段1：预检（执行前再校一次，防止计划与执行之间状态漂移）
	e.Store.StartStage(jobID, "preflight")
	plan, err := e.PlanScale(ns, kind, name, target)
	if err != nil || !plan.Allowed {
		detail := fmt.Sprint(err)
		if err == nil {
			detail = fmt.Sprint(plan.Blockers)
		}
		e.Store.EndStage(jobID, "preflight", false, jobstore.StateFailedPreflight, detail)
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "预检失败: "+detail)
		return
	}
	e.Store.EndStage(jobID, "preflight", true, "", fmt.Sprintf("当前 %d → 目标 %d", plan.Current, target))

	// 阶段2：dry-run
	e.Store.StartStage(jobID, "dry-run")
	oldReplicas, rv, err := e.applyScale(ns, name, target, true)
	if err != nil {
		e.Store.EndStage(jobID, "dry-run", false, jobstore.StateFailedPreflight, err.Error())
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "dry-run 失败: "+err.Error())
		return
	}
	e.Store.EndStage(jobID, "dry-run", true, "", "dry-run 通过（resourceVersion "+rv+"）")

	// 留存回滚快照
	_ = e.Store.Mutate(jobID, func(j *jobstore.Job) error {
		j.PrevSnapshot = map[string]any{"replicas": float64(oldReplicas)}
		return nil
	})

	// 阶段3：执行（scale 子资源）
	e.Store.StartStage(jobID, "execute")
	e.Store.SetState(jobID, jobstore.StateExecuting, "")
	if _, _, err := e.applyScale(ns, name, target, false); err != nil {
		if apierrors.IsConflict(err) {
			e.Store.EndStage(jobID, "execute", false, jobstore.StateFailedExecute, "并发冲突(409)，请重新生成计划: "+err.Error())
			e.Store.SetState(jobID, jobstore.StateFailedExecute, "执行失败：对象被并发修改")
		} else {
			e.Store.EndStage(jobID, "execute", false, jobstore.StateFailedExecute, err.Error())
			e.Store.SetState(jobID, jobstore.StateFailedExecute, "执行失败: "+err.Error())
		}
		return
	}
	e.Store.EndStage(jobID, "execute", true, "", fmt.Sprintf("已提交副本数 %d", target))

	// 阶段4：验证新 Pod Ready（120s，期间感知取消）
	e.Store.StartStage(jobID, "verify")
	e.Store.SetState(jobID, jobstore.StateVerifying, "")
	if err := e.waitForReplicas(jobID, ns, name, target, 120*time.Second); err != nil {
		e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, err.Error())
		// 回滚：恢复旧副本值（无条件反向 PATCH 不做——仅在"没有任何新副本就绪"时回滚，设计 §5.2）
		if e.readyOf(ns, name) == 0 && oldReplicas > 0 {
			e.Store.AppendLog(jobID, "验证失败且 0 副本就绪，自动恢复旧副本数 "+fmt.Sprint(oldReplicas))
			if _, _, rbErr := e.applyScale(ns, name, oldReplicas, false); rbErr != nil {
				e.Store.SetState(jobID, jobstore.StatePartial, "验证失败且回滚失败，需人工处理: "+rbErr.Error())
				return
			}
		}
		e.Store.SetState(jobID, jobstore.StatePartial, "验证失败: "+err.Error()+"（已按预案处置）")
		return
	}
	e.Store.EndStage(jobID, "verify", true, "", fmt.Sprintf("副本 %d 全部就绪", target))
	e.Store.SetState(jobID, jobstore.StateSucceeded, fmt.Sprintf("副本 %d → %d 完成", prevCurrent, target))
}

// applyScale 通过 scale 子资源提交目标副本；dryRun=true 时仅校验。
// 返回（旧副本数, resourceVersion, err）。
func (e *Executor) applyScale(ns, name string, target int32, dryRun bool) (int32, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	opts := metav1.UpdateOptions{}
	if dryRun {
		opts.DryRun = []string{metav1.DryRunAll}
	}
	sc, err := e.Clientset.AppsV1().Deployments(ns).GetScale(ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, "", fmt.Errorf("读取 scale 子资源: %w", err)
	}
	old := sc.Spec.Replicas
	rv := sc.ResourceVersion
	sc.Spec.Replicas = target
	_, err = e.Clientset.AppsV1().Deployments(ns).UpdateScale(ctx, name, sc, opts)
	if err != nil {
		return old, rv, err
	}
	return old, rv, nil
}

func (e *Executor) readyOf(ns, name string) int32 {
	if d, err := e.Cache.Deployments.Deployments(ns).Get(name); err == nil {
		return d.Status.ReadyReplicas
	}
	return 0
}

func (e *Executor) waitForReplicas(jobID, ns, name string, target int32, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if e.cancelled(jobID) {
			return fmt.Errorf("任务已被用户取消")
		}
		if d, err := e.Cache.Deployments.Deployments(ns).Get(name); err == nil {
			if d.Status.ReadyReplicas == target && d.Generation >= d.Status.ObservedGeneration {
				return nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	// 未就绪原因（调度失败/镜像拉取等）
	if d, err := e.Cache.Deployments.Deployments(ns).Get(name); err == nil {
		for _, c := range d.Status.Conditions {
			if c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue {
				return fmt.Errorf("120s 内未全部就绪: %s", c.Message)
			}
		}
	}
	return fmt.Errorf("120s 内副本未全部就绪（当前就绪 %d/%d）", e.readyOf(ns, name), target)
}

// hpaControls 是否存在 HPA 控制该 Deployment。
func (e *Executor) hpaControls(ns, deploy string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hpas, err := e.Clientset.AutoscalingV2().HorizontalPodAutoscalers(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return false // 读不到 HPA 时放行（只读权限缺失），不阻断主流程
	}
	for _, h := range hpas.Items {
		if h.Spec.ScaleTargetRef.Kind == "Deployment" && h.Spec.ScaleTargetRef.Name == deploy {
			return true
		}
	}
	return false
}

var _ = autoscalingv2.HorizontalPodAutoscaler{} // 保持导入

// clusterFree 集群可调度余量 ≈ ΣAllocatable − ΣRequests（安全余量口径见设计 §6.3）。
func (e *Executor) clusterFree() (cpuMilli, memBytes int64) {
	nodes, _ := e.Cache.Nodes.List(labels.Everything())
	var capCPU, capMem, reqCPU, reqMem int64
	for _, n := range nodes {
		capCPU += n.Status.Allocatable.Cpu().MilliValue()
		capMem += n.Status.Allocatable.Memory().Value()
	}
	for _, p := range e.Cache.AllPods() {
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		for _, c := range p.Spec.Containers {
			if c.Resources.Requests != nil {
				reqCPU += c.Resources.Requests.Cpu().MilliValue()
				reqMem += c.Resources.Requests.Memory().Value()
			}
		}
	}
	// 预留 10% 安全余量
	free := func(capv, reqv, ratio int64) int64 {
		free := capv - capv/ratio - reqv
		if free < 0 {
			return 0
		}
		return free
	}
	return free(capCPU, reqCPU, 10), free(capMem, reqMem, 10)
}

func perPodRequests(d *appsv1.Deployment) (cpuMilli, memBytes int64) {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Resources.Requests != nil {
			cpuMilli += c.Resources.Requests.Cpu().MilliValue()
			memBytes += c.Resources.Requests.Memory().Value()
		}
	}
	return
}

// ---------- 公共 ----------

// cancelled 任务是否已被取消（验证轮询期间感知）。
func (e *Executor) cancelled(jobID string) bool {
	j, ok := e.Store.Get(jobID)
	return ok && j.State == jobstore.StateCancelled
}

func (e *Executor) markRunning(jobID string, fn func()) {
	e.mu.Lock()
	if e.running[jobID] {
		e.mu.Unlock()
		return
	}
	e.running[jobID] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.running, jobID)
		e.mu.Unlock()
	}()
	fn()
}

func (e *Executor) audit(actor, action, ns, target, summary, jobID, result string) {
	e.Audit.Record(audit.Entry{
		Actor: actor, Action: action, ClusterID: "k3s-main",
		Namespace: ns, Target: target, Summary: summary, JobID: jobID, Result: result,
	})
}

func newJobID(prefix string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return prefix + "-" + time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// ---------- 双人审批（设计文档 §8.1：高危操作需另一名有权限用户确认） ----------

// RegisterApprovable 登记审批通过后的续跑函数。
func (e *Executor) RegisterApprovable(jobID string, fn func(jobID, actor string)) {
	e.ApproveMu.Lock()
	e.Approvable[jobID] = fn
	e.ApproveMu.Unlock()
}

// Approve 审批通过：校验审批人 != 发起人，然后启动续跑。
// 进程重启后续跑闭包丢失（凭据只在内存）：drain 可重建，join 引导重新提交。
func (e *Executor) Approve(jobID, approver string) error {
	j, ok := e.Store.Get(jobID)
	if !ok {
		return fmt.Errorf("任务 %s 不存在", jobID)
	}
	if j.State != jobstore.StatePendingApproval {
		return fmt.Errorf("任务状态为 %s，无需审批", j.State)
	}
	if approver == j.Actor {
		return fmt.Errorf("审批人不能与发起人相同（%s）——双人审批要求另一名有权限用户确认", approver)
	}
	e.ApproveMu.Lock()
	fn := e.Approvable[jobID]
	delete(e.Approvable, jobID)
	e.ApproveMu.Unlock()

	_ = e.Store.Mutate(jobID, func(x *jobstore.Job) error {
		x.ApprovedBy = approver
		x.State = jobstore.StateReady
		return nil
	})
	e.Store.AppendLog(jobID, "由 "+approver+" 审批通过，开始执行")
	e.audit(approver, "job.approve", j.Namespace, j.Target, "审批通过 "+j.Actor+" 发起的任务", jobID, "ok")

	if fn != nil {
		go fn(jobID, approver)
		return nil
	}
	// 重启后闭包丢失：drain 可重建；join 因凭据失效引导重提
	if j.Type == "node-drain" {
		node := strings.TrimPrefix(j.Target, "node/")
		go e.runDrain(jobID, approver, node)
		return nil
	}
	e.Store.SetState(jobID, jobstore.StateFailedPreflight, "平台重启导致审批后续跑信息丢失，请重新提交任务")
	return nil
}

// Reject 拒绝审批。
func (e *Executor) Reject(jobID, rejecter, reason string) error {
	j, ok := e.Store.Get(jobID)
	if !ok {
		return fmt.Errorf("任务 %s 不存在", jobID)
	}
	if j.State != jobstore.StatePendingApproval {
		return fmt.Errorf("任务状态为 %s，无需审批", j.State)
	}
	if rejecter == j.Actor {
		return fmt.Errorf("审批人不能与发起人相同")
	}
	e.ApproveMu.Lock()
	delete(e.Approvable, jobID)
	e.ApproveMu.Unlock()
	note := "被 " + rejecter + " 拒绝"
	if reason != "" {
		note += "：" + reason
	}
	e.Store.SetState(jobID, jobstore.StateCancelled, note)
	e.audit(rejecter, "job.reject", j.Namespace, j.Target, "拒绝 "+j.Actor+" 发起的任务", jobID, "ok")
	return nil
}
