package api

import (
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
)

func exposedApplicationType(labelSets ...map[string]string) string {
	for _, values := range labelSets {
		switch value := values[appdeploy.ApplicationTypeLabel]; value {
		case "frontend", "backend":
			return value
		}
	}
	return ""
}

// Prefer an entry's explicit type, then the actual selector-matched workloads.
// Names remain a fallback for older resources without application metadata.
func (s *Server) exposedServiceGroup(svc *corev1.Service, workloads []string) string {
	if group := exposedApplicationType(svc.Labels); group != "" {
		return group
	}
	group := ""
	for _, workload := range workloads {
		kind, name, ok := strings.Cut(workload, "/")
		if !ok {
			return svcGroup(svc.Name)
		}
		current := ""
		switch kind {
		case "deployment":
			if d, err := s.cache.Deployments.Deployments(svc.Namespace).Get(name); err == nil {
				current = exposedApplicationType(d.Labels, d.Spec.Template.Labels)
			}
		case "statefulset":
			if d, err := s.cache.StatefulSets.StatefulSets(svc.Namespace).Get(name); err == nil {
				current = exposedApplicationType(d.Labels, d.Spec.Template.Labels)
			}
		}
		if current == "" || group != "" && current != group {
			return svcGroup(svc.Name)
		}
		group = current
	}
	if group != "" {
		return group
	}
	return svcGroup(svc.Name)
}
