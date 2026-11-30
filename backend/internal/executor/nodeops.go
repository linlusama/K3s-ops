package executor

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/jobstore"
)

// ---------- 节点封堵/解封（设计文档 §5.1 节点退役第一步） ----------

// Cordon 封堵（禁止新调度）或解封节点，并记录资产事件。
func (e *Executor) Cordon(actor, node string, unschedulable bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	patch := fmt.Sprintf(`{"spec":{"unschedulable":%t}}`, unschedulable)
	_, err := e.Clientset.CoreV1().Nodes().Patch(ctx, node, mergePatch, []byte(patch), metav1.PatchOptions{})
	if err != nil {
		return err
	}
	action := "cordon"
	if !unschedulable {
		action = "uncordon"
	}
	e.Assets.Record(NodeAssetEvent{Node: node, Event: action, Actor: actor})
	e.audit(actor, "node."+action, "", "node/"+node, "", "", "ok")
	return nil
}

const mergePatch = "application/merge-patch+json"

// ---------- 排水（drain）计划与执行 ----------

// DrainPlan 排水/退役预检（设计文档 §5.1：预检本地 PVC、DaemonSet、PDB 与容量；
// 承载 local-path PVC 的节点阻断一键退役，转数据迁移方案）。
type DrainPlan struct {
	Node           string   `json:"node"`
	IsControlPlane bool     `json:"isControlPlane"`
	Cordoned       bool     `json:"cordoned"`
	EvictablePods  []string `json:"evictablePods"` // 将被驱逐的业务 Pod（排除 DS/静态 Pod）
	DaemonSetPods  int      `json:"daemonSetPods"`
	LocalPathPVCs  []string `json:"localPathPVCs,omitempty"` // 阻断项：节点上的 local-path 卷
	PDBCount       int      `json:"pdbCount"`
	Allowed        bool     `json:"allowed"`
	Blockers       []string `json:"blockers,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
}

// PlanDrain 生成排水计划（只读）。
func (e *Executor) PlanDrain(node string) (*DrainPlan, error) {
	p := &DrainPlan{Node: node}
	n, err := e.Cache.Nodes.Get(node)
	if err != nil {
		return nil, fmt.Errorf("节点 %s 不存在", node)
	}
	_, cp := n.Labels["node-role.kubernetes.io/control-plane"]
	p.IsControlPlane = cp
	p.Cordoned = n.Spec.Unschedulable

	if cp {
		p.Blockers = append(p.Blockers, "控制面/etcd 节点不可排水（仲裁风险）——控制面变更需独立维护窗口流程")
	}

	pods := e.Cache.AllPods()
	var onNode []*corev1.Pod
	for _, pod := range pods {
		if pod.Spec.NodeName != node {
			continue
		}
		onNode = append(onNode, pod)
		if isDaemonSetPod(pod) || isStaticPod(pod) {
			p.DaemonSetPods++
			continue
		}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		p.EvictablePods = append(p.EvictablePods, pod.Namespace+"/"+pod.Name)
	}

	// local-path PVC 检查：节点上运行的 Pod 挂载的 PVC，其 PV 为 local 卷且 nodeAffinity 指向本节点
	pvs, _ := e.Cache.PVs.List(labels.Everything())
	pvByPVC := map[string]corev1.PersistentVolume{}
	for _, pv := range pvs {
		if pv.Spec.ClaimRef != nil {
			pvByPVC[pv.Spec.ClaimRef.Namespace+"/"+pv.Spec.ClaimRef.Name] = *pv
		}
	}
	seen := map[string]bool{}
	for _, pod := range onNode {
		for _, vol := range pod.Spec.Volumes {
			if vol.PersistentVolumeClaim == nil {
				continue
			}
			key := pod.Namespace + "/" + vol.PersistentVolumeClaim.ClaimName
			if seen[key] {
				continue
			}
			if pv, ok := pvByPVC[key]; ok && pv.Spec.Local != nil {
				seen[key] = true
				p.LocalPathPVCs = append(p.LocalPathPVCs, key+"（"+pod.Name+" 挂载）")
			}
		}
	}
	if len(p.LocalPathPVCs) > 0 {
		p.Blockers = append(p.Blockers, fmt.Sprintf("节点承载 %d 个 local-path 数据卷（%v），排水会中断 MySQL/ES 类单副本服务——请走数据迁移方案（设计文档 §5.4）", len(p.LocalPathPVCs), p.LocalPathPVCs))
	}

	// PDB 数量（驱逐时由 eviction API 尊重，这里提示）
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if pdbs, err := e.Clientset.PolicyV1().PodDisruptionBudgets("").List(ctx, metav1.ListOptions{}); err == nil {
		p.PDBCount = len(pdbs.Items)
	} else {
		p.Warnings = append(p.Warnings, "PDB 列表读取失败（权限），驱逐阶段将由 API 自行校验")
	}

	if !p.Cordoned {
		p.Warnings = append(p.Warnings, "执行排水前会先封堵节点（cordon）")
	}
	if len(p.EvictablePods) == 0 && len(p.Blockers) == 0 {
		p.Warnings = append(p.Warnings, "节点上没有可驱逐的业务 Pod")
	}
	p.Allowed = len(p.Blockers) == 0
	return p, nil
}

func isDaemonSetPod(p *corev1.Pod) bool {
	for _, ref := range p.OwnerReferences {
		if ref.Kind == "DaemonSet" {
			return true
		}
	}
	return false
}

func isStaticPod(p *corev1.Pod) bool {
	_, ok := p.Annotations["kubernetes.io/config.mirror"]
	return ok
}

// SubmitDrain 提交排水任务：cordon → 逐 Pod eviction → 等待清空（可取消）。
// 不做主机卸载与删除 Node（退役另行确认）。
func (e *Executor) SubmitDrain(actor, reason, node string) (string, error) {
	plan, err := e.PlanDrain(node)
	if err != nil {
		return "", err
	}
	if !plan.Allowed {
		return "", fmt.Errorf("预检未通过: %v", plan.Blockers)
	}
	job := &jobstore.Job{
		Type: "node-drain", Actor: actor, Target: "node/" + node, Reason: reason,
		Params: map[string]any{"pods": len(plan.EvictablePods)},
		Stages: []jobstore.Stage{{Name: "preflight"}, {Name: "cordon"}, {Name: "evict"}, {Name: "verify"}},
	}
	job.ID = newJobID("drain")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.audit(actor, "node.drain", "", "node/"+node, fmt.Sprintf("驱逐 %d 个业务 Pod（原因: %s）", len(plan.EvictablePods), reason), job.ID, "ok")
	// §8.1：排水属高危操作，需另一名有权限用户审批后执行
	e.Store.SetState(job.ID, jobstore.StatePendingApproval, "等待审批（双人复核）")
	e.RegisterApprovable(job.ID, func(id, approver string) { e.runDrain(id, approver, node) })
	return job.ID, nil
}

func (e *Executor) runDrain(jobID, actor, node string) {
	e.markRunning(jobID, func() { e.runDrainLocked(jobID, actor, node) })
}

func (e *Executor) runDrainLocked(jobID, actor, node string) {
	e.Store.StartStage(jobID, "preflight")
	plan, err := e.PlanDrain(node)
	if err != nil || !plan.Allowed {
		detail := fmt.Sprint(err)
		if err == nil {
			detail = fmt.Sprint(plan.Blockers)
		}
		e.Store.EndStage(jobID, "preflight", false, jobstore.StateFailedPreflight, detail)
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "预检失败: "+detail)
		return
	}
	e.Store.EndStage(jobID, "preflight", true, "", fmt.Sprintf("将驱逐 %d 个业务 Pod", len(plan.EvictablePods)))

	e.Store.StartStage(jobID, "cordon")
	if err := e.Cordon(actor, node, true); err != nil {
		e.Store.EndStage(jobID, "cordon", false, jobstore.StateFailedExecute, err.Error())
		e.Store.SetState(jobID, jobstore.StateFailedExecute, "封堵失败: "+err.Error())
		return
	}
	e.Store.EndStage(jobID, "cordon", true, "", "已封堵")

	// 驱逐（eviction API 自带 PDB 遵守与重试语义；此处循环直到清空或超时）
	e.Store.StartStage(jobID, "evict")
	e.Store.SetState(jobID, jobstore.StateExecuting, "")
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		if e.cancelled(jobID) {
			e.Store.SetState(jobID, jobstore.StateCancelled, "用户取消（节点保持封堵状态）")
			return
		}
		remaining := e.evictablePodsOn(node)
		if len(remaining) == 0 {
			break
		}
		for _, key := range remaining {
			ns, name := splitNsName(key)
			err := e.evictPod(ns, name)
			if err != nil && !apierrors.IsNotFound(err) {
				e.Store.AppendLog(jobID, "驱逐 "+key+" 失败: "+err.Error())
			}
		}
		time.Sleep(5 * time.Second)
	}
	remaining := e.evictablePodsOn(node)
	if len(remaining) > 0 {
		e.Store.EndStage(jobID, "evict", false, jobstore.StateFailedVerify, fmt.Sprintf("超时未清空: %v", remaining))
		e.Store.SetState(jobID, jobstore.StatePartial, "排水未完成（PDB 约束或 Pod 重建），节点保持封堵")
		return
	}
	e.Store.EndStage(jobID, "evict", true, "", "业务 Pod 已清空")

	e.Store.StartStage(jobID, "verify")
	if n, err := e.Cache.Nodes.Get(node); err == nil && n.Spec.Unschedulable {
		e.Store.EndStage(jobID, "verify", true, "", "节点已封堵且无业务 Pod")
		e.Store.SetState(jobID, jobstore.StateSucceeded, "排水完成（可进行主机下线/删除 Node）")
		e.Assets.Record(NodeAssetEvent{Node: node, Event: "drain-done", JobID: jobID})
		return
	}
	e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, "状态异常")
	e.Store.SetState(jobID, jobstore.StatePartial, "验证失败")
}

func (e *Executor) evictablePodsOn(node string) []string {
	var out []string
	for _, pod := range e.Cache.AllPods() {
		if pod.Spec.NodeName != node || isDaemonSetPod(pod) || isStaticPod(pod) {
			continue
		}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		out = append(out, pod.Namespace+"/"+pod.Name)
	}
	return out
}

func (e *Executor) evictPod(ns, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return e.Clientset.PolicyV1().Evictions(ns).Evict(ctx, &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Name: name},
	})
}

func splitNsName(key string) (string, string) {
	for i := 0; i < len(key); i++ {
		if key[i] == '/' {
			return key[:i], key[i+1:]
		}
	}
	return key, ""
}

// ---------- 退役（删除 Node 对象） ----------

// RetireNode 删除 Node 对象（要求：已排水=无业务 Pod，且无 local-path PVC）。
// 主机卸载（k3s-agent-uninstall）属带外操作，不在平台执行。
func (e *Executor) RetireNode(actor, node string) error {
	plan, err := e.PlanDrain(node)
	if err != nil {
		return err
	}
	if !plan.Allowed {
		e.Assets.Record(NodeAssetEvent{Node: node, Event: "retire-blocked", Actor: actor, Note: fmt.Sprint(plan.Blockers)})
		return fmt.Errorf("退役被阻断: %v", plan.Blockers)
	}
	if len(plan.EvictablePods) > 0 {
		return fmt.Errorf("节点仍有 %d 个业务 Pod，请先排水", len(plan.EvictablePods))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := e.Clientset.CoreV1().Nodes().Delete(ctx, node, metav1.DeleteOptions{}); err != nil {
		return err
	}
	e.Assets.Record(NodeAssetEvent{Node: node, Event: "retire", Actor: actor})
	e.audit(actor, "node.retire", "", "node/"+node, "删除 Node 对象", "", "ok")
	return nil
}
