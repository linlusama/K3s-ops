package api

import (
	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/labels"

	"k3s-ops/backend/internal/aggregate"
	"k3s-ops/backend/internal/registry"
)

// nsRow /namespaces 响应行。
type nsRow struct {
	Name            string                   `json:"name"`
	DisplayName     string                   `json:"displayName,omitempty"`
	Owner           string                   `json:"owner,omitempty"`
	Description     string                   `json:"description,omitempty"`
	EnvironmentName string                   `json:"environmentName"`
	Status          string                   `json:"status"`
	EnvironmentID   string                   `json:"environmentId"` // 未映射 = unassigned
	Deployments     int                      `json:"deployments"`
	StatefulSets    int                      `json:"statefulsets"`
	PodCount        int                      `json:"podCount"`
	AttentionPods   int                      `json:"attentionPods"`
	PVCCount        int                      `json:"pvcCount"`
	Resources       aggregate.ResourceTriple `json:"resources"`
	CreatedAt       string                   `json:"createdAt"`
}

// handleNamespaces GET /api/v1/namespaces?environmentId= —— 含空环境，不把 test-b 当整个集群。
func (s *Server) handleNamespaces(c *gin.Context) {
	s = s.forRequest(c)
	nss, _ := s.cache.Namespaces.List(labels.Everything())
	envFilter := c.Query("environmentId")
	snap := s.metrics.Snapshot()

	rows := make([]nsRow, 0, len(nss))
	for _, ns := range nss {
		envID := s.reg.ResolveNamespace(ns.Name)
		legacyID := envID
		if envID == registry.UnassignedID {
			envID = namespaceEnvironmentID(ns.Name)
		}
		if envFilter != "" && envFilter != envID && envFilter != legacyID {
			continue
		}
		row := nsRow{
			Name:          ns.Name,
			Status:        string(ns.Status.Phase),
			EnvironmentID: envID,
			CreatedAt:     ns.CreationTimestamp.UTC().Format(timeFormat),
		}
		metadata := s.reg.NamespaceMetadata(ns.Name)
		row.DisplayName = metadata.DisplayName
		row.Owner = metadata.Owner
		row.Description = metadata.Description
		row.EnvironmentName = "独立命名空间"
		if e, ok := s.reg.EnvironmentByID(legacyID); ok {
			row.EnvironmentName = e.Name
		}
		nsPods := s.cache.PodsIn(ns.Name)
		row.PodCount = len(nsPods)
		for _, p := range nsPods {
			if sev, _ := aggregate.PodAttention(p); sev == aggregate.SevDanger || sev == aggregate.SevWarning {
				row.AttentionPods++
			}
		}
		deps, _ := s.cache.Deployments.Deployments(ns.Name).List(labels.Everything())
		row.Deployments = len(deps)
		stss, _ := s.cache.StatefulSets.StatefulSets(ns.Name).List(labels.Everything())
		row.StatefulSets = len(stss)
		pvcs, _ := s.cache.PVCs.PersistentVolumeClaims(ns.Name).List(labels.Everything())
		row.PVCCount = len(pvcs)
		row.Resources = aggregate.NamespaceResources(nsPods, snap)
		rows = append(rows, row)
	}
	s.OK(c, rows)
}
