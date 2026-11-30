package api

import (
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/pipelinelayout"
	"strings"
)

// Prefer the exact existing test-b application spelling, including historic folder ownership.
func (s *Server) applicationPipelinePath(spec appdeploy.Spec) string {
	for _, entry := range s.cat.List() {
		if entry.Namespace != "test-b" || entry.Kind != spec.Kind || entry.Name != spec.Name || s.business(entry.Namespace, entry.Kind, entry.Name) != spec.Business {
			continue
		}
		parts := strings.Split(normalizeJobPath(entry.JenkinsJob), "/")
		if len(parts) != 2 || !strings.HasPrefix(parts[1], "TEST-B-") {
			continue
		}
		job := parts[0] + "/" + pipelinelayout.View(spec.Namespace) + "-" + strings.TrimPrefix(parts[1], "TEST-B-")
		if pipelinelayout.Allowed(spec.Business, spec.Namespace, job) {
			return job
		}
	}
	return appdeploy.JobPath(spec)
}
