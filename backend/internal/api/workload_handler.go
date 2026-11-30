package api

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/k8s"
)

// workloadRow 工作负载列表行。
type workloadRow struct {
	UID             string            `json:"uid"`
	Kind            string            `json:"kind"` // deployment|statefulset
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	ApplicationType string            `json:"applicationType,omitempty"`
	Desired         int32             `json:"desired"`
	Ready           int32             `json:"ready"`
	Images          []string          `json:"images"`
	PodTotal        int               `json:"podTotal"`
	PodAttention    int               `json:"podAttention"`
	PodFailed       int               `json:"podFailed"`
	PodPending      int               `json:"podPending"`
	PodDeleting     int               `json:"podDeleting"`
	Labels          map[string]string `json:"labels,omitempty"`
	CreatedAt       string            `json:"createdAt"`
	RolloutID       string            `json:"rolloutID,omitempty"`
	RolloutComplete bool              `json:"rolloutComplete"`
}

// workloadDetail 详情 = 列表行 + Pod 列表 + 事件 + 策略摘要。
type workloadDetail struct {
	workloadRow
	Pods                []aggregate.PodSummary   `json:"pods"`
	Events              []aggregate.EventSummary `json:"events"`
	Strategy            string                   `json:"strategy,omitempty"`
	CanDeleteFailedPods bool                     `json:"canDeleteFailedPods"`
	ResumeReplicas      int32                    `json:"resumeReplicas"`
	CanPower            bool                     `json:"canPower"`
	CanRestartPods      bool                     `json:"canRestartPods"`
}

// handleWorkloads GET /namespaces/{ns}/workloads?type=deployment|statefulset|all（默认 all）
func (s *Server) handleWorkloads(c *gin.Context) {
	s = s.forRequest(c)
	ns := c.Param("ns")
	typ := c.Query("type")
	if typ == "" {
		typ = "all"
	}
	if typ != "deployment" && typ != "statefulset" && typ != "all" {
		Fail(c, http.StatusBadRequest, "type 取值 deployment|statefulset|all")
		return
	}
	snap := s.metrics.Snapshot()
	rows := []workloadRow{}

	if typ == "deployment" || typ == "all" {
		deps, _ := s.cache.Deployments.Deployments(ns).List(labels.Everything())
		for _, d := range deps {
			row := workloadRow{
				UID:  string(d.UID),
				Kind: "deployment", Name: d.Name, Namespace: ns,
				Labels:    d.Spec.Template.Labels,
				CreatedAt: d.CreationTimestamp.UTC().Format(timeFormat),
			}
			if d.Spec.Replicas != nil {
				row.Desired = *d.Spec.Replicas
			}
			row.Ready = d.Status.ReadyReplicas
			row.deploymentRollout(d)
			row.Images = templateImages(&d.Spec.Template)
			row.fillPodStats(s.cache, snap)
			row.ApplicationType = s.applicationType(ns, "deployment", d.Name)
			rows = append(rows, row)
		}
	}
	if typ == "statefulset" || typ == "all" {
		stss, _ := s.cache.StatefulSets.StatefulSets(ns).List(labels.Everything())
		for _, ss := range stss {
			row := workloadRow{
				UID:  string(ss.UID),
				Kind: "statefulset", Name: ss.Name, Namespace: ns,
				Ready:     ss.Status.ReadyReplicas,
				Images:    templateImages(&ss.Spec.Template),
				Labels:    ss.Spec.Template.Labels,
				CreatedAt: ss.CreationTimestamp.UTC().Format(timeFormat),
			}
			if ss.Spec.Replicas != nil {
				row.Desired = *ss.Spec.Replicas
			}
			row.fillPodStats(s.cache, snap)
			row.ApplicationType = s.applicationType(ns, "statefulset", ss.Name)
			rows = append(rows, row)
		}
	}
	s.OK(c, rows)
}

func (r *workloadRow) fillPodStats(cache *k8s.Cache, snap *k8s.MetricsSnapshot) {
	_ = snap // 列表页不算每 Pod 用量（详情才算），避免无谓计算
	for _, p := range cache.PodsForWorkload(r.Namespace, r.Kind, r.Name) {
		r.addPodStats(p)
	}
}

func (r *workloadRow) addPodStats(p *corev1.Pod) {
	r.PodTotal++
	if p.DeletionTimestamp != nil {
		r.PodDeleting++
		return
	}
	sev, _ := aggregate.PodAttention(p)
	if sev == aggregate.SevDanger {
		r.PodFailed++
	}
	if sev == aggregate.SevWarning {
		r.PodPending++
	}
	if sev == aggregate.SevDanger || sev == aggregate.SevWarning {
		r.PodAttention++
	}
}

func templateImages(t *corev1.PodTemplateSpec) []string {
	seen := map[string]bool{}
	var imgs []string
	for _, ctr := range t.Spec.Containers {
		if !seen[ctr.Image] {
			seen[ctr.Image] = true
			imgs = append(imgs, ctr.Image)
		}
	}
	return imgs
}

// handleWorkloadDetail GET /namespaces/{ns}/workloads/{kind}/{name}
func (s *Server) handleWorkloadDetail(c *gin.Context) {
	s = s.forRequest(c)
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	if kind != "deployment" && kind != "statefulset" {
		Fail(c, http.StatusBadRequest, "kind 取值 deployment|statefulset")
		return
	}
	if c.Query("fresh") == "1" {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
		defer cancel()
		detail, err := s.freshWorkloadDetail(ctx, ns, kind, name)
		if err != nil {
			Fail(c, 502, "读取最新运行状态失败：%s", err)
			return
		}
		s.OK(c, detail)
		return
	}
	var resumeReplicas int32 = 1
	var row workloadRow
	if kind == "deployment" {
		d, err := s.cache.Deployments.Deployments(ns).Get(name)
		if err != nil {
			Fail(c, http.StatusNotFound, "Deployment %s/%s 不存在", ns, name)
			return
		}
		resumeReplicas = savedResumeReplicas(d.Annotations)
		row = workloadRow{
			UID:  string(d.UID),
			Kind: kind, Name: name, Namespace: ns,
			Ready: d.Status.ReadyReplicas, Images: templateImages(&d.Spec.Template),
			Labels: d.Spec.Template.Labels, CreatedAt: d.CreationTimestamp.UTC().Format(timeFormat),
		}
		if d.Spec.Replicas != nil {
			row.Desired = *d.Spec.Replicas
		}
		row.deploymentRollout(d)
	} else {
		ss, err := s.cache.StatefulSets.StatefulSets(ns).Get(name)
		if err != nil {
			Fail(c, http.StatusNotFound, "StatefulSet %s/%s 不存在", ns, name)
			return
		}
		resumeReplicas = savedResumeReplicas(ss.Annotations)
		row = workloadRow{
			UID:  string(ss.UID),
			Kind: kind, Name: name, Namespace: ns,
			Ready:  ss.Status.ReadyReplicas,
			Images: templateImages(&ss.Spec.Template), Labels: ss.Spec.Template.Labels,
			CreatedAt: ss.CreationTimestamp.UTC().Format(timeFormat),
		}
		if ss.Spec.Replicas != nil {
			row.Desired = *ss.Spec.Replicas
		}
	}

	snap := s.metrics.Snapshot()
	pods := s.cache.PodsForWorkload(ns, kind, name)
	detail := workloadDetail{ResumeReplicas: resumeReplicas, CanPower: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns), workloadRow: row, Pods: []aggregate.PodSummary{}, Events: []aggregate.EventSummary{}, CanDeleteFailedPods: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns), CanRestartPods: s.podDeletionNamespace(ns) && !s.reg.NamespaceFrozen(ns)}
	podNames := map[string]struct{}{}
	for _, p := range pods {
		detail.addPodStats(p)
		podNames[p.Name] = struct{}{}
		cpu, mem, _ := snap.PodUsage(ns, p.Name)
		detail.Pods = append(detail.Pods, aggregate.SummarizePod(p, cpu, mem))
	}

	events, _ := s.cache.Events.List(labels.Everything())
	for _, e := range aggregate.EventsForTarget(events, ns, kind, name, podNames) {
		detail.Events = append(detail.Events, aggregate.SummarizeEvent(e))
	}
	aggregate.SortEventsByLastSeen(detail.Events)
	if len(detail.Events) > 100 {
		detail.Events = detail.Events[:100]
	}

	if kind == "deployment" {
		d, _ := s.cache.Deployments.Deployments(ns).Get(name)
		if d != nil {
			detail.Strategy = string(d.Spec.Strategy.Type)
		}
	} else {
		detail.Strategy = "RollingUpdate(stateful)"
	}
	detail.ApplicationType = s.applicationType(ns, kind, name)
	s.OK(c, detail)
}
