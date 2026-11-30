package executor

import (
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/jobstore"
)

// ---------- 有状态服务专属维护（设计文档 §5.2/§5.4） ----------
//
// MySQL/ES/Redis/Nacos 等 StatefulSet 不走通用副本按钮；
// 最常用且可控的维护动作是"逐 Pod 滚动重启"：eviction（尊重 PDB）→ 等待 Ready → 下一个。
// 前置事实展示：PVC 与节点的绑定（local-path 不可漂移）、依赖方提示、迁移指引。

// STSMaintPlan 有状态服务维护计划。
type STSMaintPlan struct {
	Namespace string       `json:"namespace"`
	Name      string       `json:"name"`
	Kind      string       `json:"kind"` // statefulset
	Replicas  int32        `json:"replicas"`
	Ready     int32        `json:"ready"`
	Images    []string     `json:"images"`
	PVCs      []PVCBinding `json:"pvcs"`
	Pods      []string     `json:"pods"`
	// 影响提示
	ScaleZeroWarning bool     `json:"scaleZeroWarning"`
	Blockers         []string `json:"blockers,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

// PVCBinding PVC 与其所在节点（local-path 卷与节点绑定，不可漂移）。
type PVCBinding struct {
	PVC          string `json:"pvc"`
	Capacity     string `json:"capacity"`
	BoundPV      string `json:"boundPV"`
	Node         string `json:"node"` // PV nodeAffinity
	MountedBy    string `json:"mountedBy"`
	StorageClass string `json:"storageClass"`
}

// PlanSTSMaint 生成维护计划（只读）。
func (e *Executor) PlanSTSMaint(ns, name string) (*STSMaintPlan, error) {
	ss, err := e.Cache.StatefulSets.StatefulSets(ns).Get(name)
	if err != nil {
		return nil, fmt.Errorf("StatefulSet %s/%s 不存在", ns, name)
	}
	p := &STSMaintPlan{Namespace: ns, Name: name, Kind: "statefulset", Images: templateImagesSTS(ss)}
	if ss.Spec.Replicas != nil {
		p.Replicas = *ss.Spec.Replicas
	}
	p.Ready = ss.Status.ReadyReplicas

	pods := e.Cache.PodsForWorkload(ns, "statefulset", name)
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })

	pvs, _ := e.Cache.PVs.List(labels.Everything())
	for _, pod := range pods {
		p.Pods = append(p.Pods, pod.Name)
		for _, vol := range pod.Spec.Volumes {
			if vol.PersistentVolumeClaim == nil {
				continue
			}
			pvcName := vol.PersistentVolumeClaim.ClaimName
			b := PVCBinding{PVC: ns + "/" + pvcName, MountedBy: pod.Name}
			if pvc, err := e.Cache.PVCs.PersistentVolumeClaims(ns).Get(pvcName); err == nil {
				if q, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
					b.Capacity = q.String()
				}
				b.BoundPV = pvc.Spec.VolumeName
				if pvc.Spec.StorageClassName != nil {
					b.StorageClass = *pvc.Spec.StorageClassName
				}
				for _, pv := range pvs {
					if pv.Name == b.BoundPV && pv.Spec.Local != nil {
						// local-path 卷：解析 nodeAffinity
						if pv.Spec.NodeAffinity != nil {
							for _, t := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
								for _, m := range t.MatchExpressions {
									if m.Key == "kubernetes.io/hostname" && len(m.Values) > 0 {
										b.Node = m.Values[0]
									}
								}
							}
						}
					}
				}
			}
			p.PVCs = append(p.PVCs, b)
		}
	}

	if p.Ready < p.Replicas {
		p.Blockers = append(p.Blockers, fmt.Sprintf("当前就绪 %d/%d，有副本未就绪时不应执行维护", p.Ready, p.Replicas))
	}
	if len(p.PVCs) > 0 {
		p.Warnings = append(p.Warnings, "数据卷为 local-path：与节点绑定不可漂移，重启期间数据保留但服务短暂中断；跨节点迁移需走数据迁移方案（设计文档 §5.4）")
	}
	if e.Registry.NamespaceFrozen(ns) {
		p.Blockers = append(p.Blockers, "所属环境已冻结，禁止写入操作")
	}
	return p, nil
}

// SubmitSTSRestart 提交滚动重启任务：逐 Pod eviction → 等待 Ready → 下一个。
// pod 为空时重启全部；指定 pod 名时只重启该实例。
func (e *Executor) SubmitSTSRestart(actor, reason, ns, name, pod string) (string, error) {
	plan, err := e.PlanSTSMaint(ns, name)
	if err != nil {
		return "", err
	}
	if len(plan.Blockers) > 0 {
		return "", fmt.Errorf("预检未通过: %v", plan.Blockers)
	}
	targets := plan.Pods
	if pod != "" {
		found := false
		for _, x := range plan.Pods {
			if x == pod {
				found = true
			}
		}
		if !found {
			return "", fmt.Errorf("Pod %s 不属于该 StatefulSet", pod)
		}
		targets = []string{pod}
	}
	job := &jobstore.Job{
		Type: "sts-restart", Actor: actor, Namespace: ns, Target: "statefulset/" + name, Reason: reason,
		Params: map[string]any{"pods": targets},
		Stages: []jobstore.Stage{{Name: "preflight"}, {Name: "restart"}, {Name: "verify"}},
	}
	job.ID = newJobID("sts")
	if err := e.Store.Create(job); err != nil {
		return "", err
	}
	e.audit(actor, "sts.restart", ns, "statefulset/"+name, fmt.Sprintf("滚动重启 %v（原因: %s）", targets, reason), job.ID, "ok")
	go e.runSTSRestart(job.ID, ns, name, targets)
	return job.ID, nil
}

func (e *Executor) runSTSRestart(jobID, ns, name string, targets []string) {
	e.markRunning(jobID, func() { e.runSTSRestartLocked(jobID, ns, name, targets) })
}

func (e *Executor) runSTSRestartLocked(jobID, ns, name string, targets []string) {
	e.Store.StartStage(jobID, "preflight")
	plan, err := e.PlanSTSMaint(ns, name)
	if err != nil || len(plan.Blockers) > 0 {
		detail := fmt.Sprint(err)
		if err == nil {
			detail = fmt.Sprint(plan.Blockers)
		}
		e.Store.EndStage(jobID, "preflight", false, jobstore.StateFailedPreflight, detail)
		e.Store.SetState(jobID, jobstore.StateFailedPreflight, "预检失败: "+detail)
		return
	}
	e.Store.EndStage(jobID, "preflight", true, "", fmt.Sprintf("就绪 %d/%d，将滚动重启 %v", plan.Ready, plan.Replicas, targets))

	e.Store.StartStage(jobID, "restart")
	e.Store.SetState(jobID, jobstore.StateExecuting, "")
	for _, podName := range targets {
		if e.cancelled(jobID) {
			e.Store.SetState(jobID, jobstore.StateCancelled, "用户取消（已重启的实例保持运行）")
			return
		}
		e.Store.AppendLog(jobID, "驱逐 "+podName+"（eviction，尊重 PDB）")
		if err := e.evictPod(ns, podName); err != nil {
			e.Store.EndStage(jobID, "restart", false, jobstore.StateFailedExecute, podName+": "+err.Error())
			e.Store.SetState(jobID, jobstore.StateFailedExecute, "重启失败: "+err.Error())
			return
		}
		// 等待该 Pod 重新 Ready（同名 Pod 重建）——按 STS 语义逐个滚动
		if err := e.waitPodReady(jobID, ns, podName, 5*time.Minute); err != nil {
			e.Store.EndStage(jobID, "restart", false, jobstore.StateFailedVerify, err.Error())
			e.Store.SetState(jobID, jobstore.StatePartial, "实例未恢复就绪，停止后续滚动: "+err.Error())
			return
		}
		e.Store.AppendLog(jobID, podName+" 已重建并就绪")
	}
	e.Store.EndStage(jobID, "restart", true, "", fmt.Sprintf("已滚动重启 %d 个实例", len(targets)))

	e.Store.StartStage(jobID, "verify")
	if plan2, err := e.PlanSTSMaint(ns, name); err == nil && plan2.Ready == plan2.Replicas {
		e.Store.EndStage(jobID, "verify", true, "", fmt.Sprintf("全部就绪 %d/%d", plan2.Ready, plan2.Replicas))
		e.Store.SetState(jobID, jobstore.StateSucceeded, "滚动重启完成")
		e.Assets.Record(NodeAssetEvent{Node: ns + "/" + name, Event: "sts-restart", JobID: jobID})
		return
	}
	e.Store.EndStage(jobID, "verify", false, jobstore.StateFailedVerify, "存在未就绪副本")
	e.Store.SetState(jobID, jobstore.StatePartial, "重启完成但存在未就绪副本")
}

// waitPodReady 等待 STS 同名 Pod 重建且 Ready。
func (e *Executor) waitPodReady(jobID, ns, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	startedAt := time.Now()
	for time.Now().Before(deadline) {
		if e.cancelled(jobID) {
			return fmt.Errorf("用户取消")
		}
		if p, err := e.Cache.Pods.Pods(ns).Get(name); err == nil {
			// 重建判定：Pod 的 startedAt 晚于驱逐时刻
			if p.Status.StartTime != nil && p.Status.StartTime.After(startedAt.Add(-time.Second)) {
				for _, cond := range p.Status.Conditions {
					if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
						return nil
					}
				}
			}
		}
		time.Sleep(3 * time.Second)
	}
	return fmt.Errorf("%s 在 %s 内未重建就绪", name, timeout)
}

func templateImagesSTS(ss *appsv1.StatefulSet) []string {
	seen := map[string]bool{}
	var imgs []string
	for _, c := range ss.Spec.Template.Spec.Containers {
		if !seen[c.Image] {
			seen[c.Image] = true
			imgs = append(imgs, c.Image)
		}
	}
	return imgs
}
