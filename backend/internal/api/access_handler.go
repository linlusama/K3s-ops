package api

import (
	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	"k8s.io/apimachinery/pkg/labels"
	"net/http"
	"sort"
)

func (s *Server) handleAccessList(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, gin.H{"users": s.auth.Users(), "roles": s.auth.Roles(), "capabilities": auth.Capabilities(), "scopeOptions": s.scopeOptions()})
}
func (s *Server) accessResult(c *gin.Context, action, target string, err error) {
	result := "ok"
	if err != nil {
		result = "denied"
	}
	// Never record request bodies, passwords or hashes in audit records.
	if s.audit != nil {
		s.audit.Record(audit.Entry{Actor: actor(c), Action: action, Target: target, Result: result, SourceIP: audit.ClientIP(c.Request)})
	}
	if err != nil {
		Fail(c, http.StatusBadRequest, "%s", err)
		return
	}
	s.OK(c, gin.H{"ok": true})
}
func (s *Server) handleUserSave(create bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Username    string      `json:"username"`
			DisplayName string      `json:"displayName"`
			Role        auth.Role   `json:"role"`
			Roles       []auth.Role `json:"roles"`
			Disabled    bool        `json:"disabled"`
			Password    string      `json:"password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, 400, "请求格式错误")
			return
		}
		if !create {
			req.Username = c.Param("name")
		}
		action := "access.user.update"
		if create {
			action = "access.user.create"
		} else if req.Password != "" {
			action = "access.user.password-reset"
		}
		s.accessResult(c, action, req.Username, s.auth.PutUser(actor(c), auth.User{Username: req.Username, DisplayName: req.DisplayName, Role: req.Role, Roles: req.Roles, Disabled: req.Disabled}, req.Password, create))
	}
}
func (s *Server) handleUserDelete(c *gin.Context) {
	s = s.forRequest(c)
	s.accessResult(c, "access.user.delete", c.Param("name"), s.auth.DeleteUser(actor(c), c.Param("name")))
}
func (s *Server) handleRoleSave(create bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req auth.RoleDefinition
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, 400, "请求格式错误")
			return
		}
		if !create {
			req.ID = auth.Role(c.Param("id"))
		}
		action := "access.role.update"
		if create {
			action = "access.role.create"
		}
		s.accessResult(c, action, string(req.ID), s.auth.PutRole(req, create))
	}
}
func (s *Server) handleRoleDelete(c *gin.Context) {
	s = s.forRequest(c)
	s.accessResult(c, "access.role.delete", c.Param("id"), s.auth.DeleteRole(auth.Role(c.Param("id"))))
}

func (s *Server) scopeOptions() gin.H {
	businesses := map[string]bool{"common": true, "cyan": true, "gold": true, "orange": true, "red": true, "educhain": true, "cui": true, "learning": true, "study": true, "distribution": true, "python": true, "middleware": true, "platform": true, "unassigned": true}
	namespaces := []string{}
	if s.cache != nil && s.cache.Namespaces != nil {
		vs, _ := s.cache.Namespaces.List(labels.Everything())
		for _, v := range vs {
			namespaces = append(namespaces, v.Name)
		}
	}
	if s.cat != nil {
		for _, e := range s.cat.List() {
			businesses[s.business(e.Namespace, e.Kind, e.Name)] = true
		}
	}
	bs := []string{}
	for b := range businesses {
		bs = append(bs, b)
	}
	sort.Strings(bs)
	sort.Strings(namespaces)
	globals := []string{}
	for _, p := range auth.Capabilities() {
		if auth.GlobalOnly(p.ID) {
			globals = append(globals, p.ID)
		}
	}
	return gin.H{"businesses": bs, "namespaces": namespaces, "globalPermissions": globals}
}
