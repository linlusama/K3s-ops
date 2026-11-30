package api

import (
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/registry"
)

// envStats 环境聚合统计（跨其全部命名空间）。
type envStats struct {
	Deployments struct {
		Total int `json:"total"`
		Ready int `json:"ready"`
	} `json:"deployments"`
	StatefulSets struct {
		Total int `json:"total"`
		Ready int `json:"ready"`
	} `json:"statefulsets"`
	Pods struct {
		Total     int `json:"total"`
		Attention int `json:"attention"`
	} `json:"pods"`
	Resources aggregate.ResourceTriple `json:"resources"`
}

// envRow /environments 响应行。
type envRow struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	State       string   `json:"state"` // active | frozen
	Owner       string   `json:"owner,omitempty"`
	Description string   `json:"description,omitempty"`
	Namespaces  []string `json:"namespaces"`
	Stats       envStats `json:"stats"`
}

// handleEnvironments GET /api/v1/environments —— 含"未分配"伪环境（诚实展示）。
func (s *Server) handleEnvironments(c *gin.Context) {
	s = s.forRequest(c)
	snap := s.metrics.Snapshot()
	pods := s.cache.AllPods()

	envs := s.reg.EnvironmentsSnapshot()
	rows := make([]envRow, 0, len(envs)+1)
	for _, e := range envs {
		state := string(e.State)
		if state == "" {
			state = "active"
		}
		row := envRow{
			ID: e.ID, Name: e.Name, Kind: string(e.Kind), State: state,
			Owner: e.Owner, Description: e.Description, Namespaces: e.Namespaces,
		}
		row.Stats = s.envStatsFor(e.Namespaces, pods, snap)
		rows = append(rows, row)
	}

	// Unregistered namespaces remain independently browsable without creating
	// an environment or granting deployment permissions for that namespace.
	nss, _ := s.cache.Namespaces.List(labels.Everything())
	sort.Slice(nss, func(i, j int) bool { return nss[i].Name < nss[j].Name })
	for _, ns := range nss {
		if s.reg.ResolveNamespace(ns.Name) == registry.UnassignedID {
			metadata := s.reg.NamespaceMetadata(ns.Name)
			name := ns.Name + " · 未登记环境"
			if ns.Name == "default" {
				name = "默认命名空间 · default"
			}
			if metadata.DisplayName != "" {
				name = metadata.DisplayName + " · " + ns.Name
			}
			description := metadata.Description
			if description == "" {
				description = "命名空间独立浏览范围；尚未登记为业务环境"
			}
			row := envRow{ID: namespaceEnvironmentID(ns.Name), Name: name, Kind: "unassigned", State: "active", Namespaces: []string{ns.Name}, Owner: metadata.Owner, Description: description}
			row.Stats = s.envStatsFor(row.Namespaces, pods, snap)
			rows = append(rows, row)
		}
	}
	s.OK(c, rows)
}

const namespaceEnvironmentPrefix = "namespace:"

func namespaceEnvironmentID(ns string) string { return namespaceEnvironmentPrefix + ns }
func (s *Server) browseEnvironmentNamespaces(id string) ([]string, bool) {
	if e, found := s.reg.EnvironmentByID(id); found {
		return e.Namespaces, true
	}
	if strings.HasPrefix(id, namespaceEnvironmentPrefix) {
		ns := strings.TrimPrefix(id, namespaceEnvironmentPrefix)
		if s.reg.ResolveNamespace(ns) != registry.UnassignedID {
			return nil, false
		}
		if _, err := s.cache.Namespaces.Get(ns); err == nil {
			return []string{ns}, true
		}
	}
	return nil, false
}

func (s *Server) envStatsFor(namespaces []string, pods []*corev1.Pod, snap *k8s.MetricsSnapshot) envStats {
	var st envStats
	nsSet := map[string]bool{}
	for _, ns := range namespaces {
		nsSet[ns] = true
	}
	for _, ns := range namespaces {
		deps, _ := s.cache.Deployments.Deployments(ns).List(labels.Everything())
		for _, d := range deps {
			st.Deployments.Total++
			if k8s.DeploymentReady(d) {
				st.Deployments.Ready++
			}
		}
		stss, _ := s.cache.StatefulSets.StatefulSets(ns).List(labels.Everything())
		for _, ss := range stss {
			st.StatefulSets.Total++
			if ss.Spec.Replicas != nil && ss.Status.ReadyReplicas == *ss.Spec.Replicas {
				st.StatefulSets.Ready++
			}
		}
	}
	var nsPods []*corev1.Pod
	for _, p := range pods {
		if nsSet[p.Namespace] {
			nsPods = append(nsPods, p)
			st.Pods.Total++
			if sev, _ := aggregate.PodAttention(p); sev == aggregate.SevDanger || sev == aggregate.SevWarning {
				st.Pods.Attention++
			}
		}
	}
	st.Resources = aggregate.NamespaceResources(nsPods, snap)
	return st
}
