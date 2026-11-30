package api

import (
	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
	"strings"
)

// Compute the scope of this action, not the union of unrelated read/write roles.
// Keep this available on the root server too: metadata handlers deliberately
// retain the unfiltered catalog for atomic writes.
func (s *Server) accessScope(c *gin.Context) *auth.DataScope {
	key := c.Request.Method + " " + strings.TrimPrefix(c.FullPath(), "/api/v1")
	policy, ok := accessPolicies[key]
	if !ok {
		return s.auth.Scope(actor(c))
	}
	permissions := []string{}
	if policy.Capability != "" {
		permissions = append(permissions, policy.Capability)
	}
	if strings.HasSuffix(c.FullPath(), "/jenkins/releases/:id/cancel") && s.releases != nil {
		if record, ok := s.releases.Get(c.Param("id")); ok {
			permission := "jenkins.trigger"
			if record.Mode == "rollback" {
				permission = "jenkins.rollback"
			}
			permissions = append(permissions, permission)
		}
	}
	if id := c.Param("id"); id != "" && s.jobs != nil && (strings.HasSuffix(c.FullPath(), "/retry") || strings.HasSuffix(c.FullPath(), "/rollback")) {
		if job, ok := s.jobs.Get(id); ok {
			if permission := map[string]string{"application-create": "applications.create", "application-config": "applications.configure", "application-environment": "applications.configure", "application-resources": "applications.configure", "application-publish-config": "applications.configure", "application-delete": "applications.delete", "application-migrate": "applications.migrate", "ingress-change": "ingress.write", "scale": "scale.execute", "sts-restart": "sts.maintain", "configmap-change": "config.write"}[job.Type]; permission != "" {
				permissions = append(permissions, permission)
			}
		}
	}
	return s.auth.ScopeForAccess(actor(c), policy.Pages, permissions...)
}

func (s *Server) userScope(username string, permissions ...string) *auth.DataScope {
	if len(permissions) == 0 && s.scope != nil {
		return s.scope.grant
	}
	return s.auth.ScopeFor(username, permissions...)
}
