package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
)

// authMiddleware Bearer token 或 HttpOnly cookie 双通道校验。
// cookie 通道为 SSE EventSource 准备（其无法携带 Authorization 头）。
func (s *Server) authMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerToken(c.Request)
		if strings.HasPrefix(token, auth.PersonalTokenPrefix) {
			s.authenticateMCPPage(c)
			return
		}
		if token == "" {
			if ck, err := c.Request.Cookie(auth.CookieName); err == nil {
				token = ck.Value
			}
		}
		if token == "" {
			Fail(c, http.StatusUnauthorized, "未登录")
			c.Abort()
			return
		}
		user, ok := s.auth.Validate(token)
		if !ok {
			Fail(c, http.StatusUnauthorized, "会话无效或已过期")
			c.Abort()
			return
		}
		c.Set("user", user.Username)
		c.Set("authToken", token)
		c.Set("role", string(user.Role))
		c.Next()
	}
}

// requirePerm 权限点校验（RBAC，设计文档 §8.1）。
func (s *Server) requirePerm(p auth.Permission) gin.HandlerFunc {
	return func(c *gin.Context) {
		role := auth.Role(c.GetString("role"))
		if !s.auth.Can(c.GetString("user"), string(p)) {
			if s.audit != nil {
				s.audit.Record(audit.Entry{
					Actor: c.GetString("user"), Action: string(p), Target: c.Request.URL.Path,
					Summary: "权限不足（角色 " + string(role) + "）", Result: "denied",
					SourceIP: audit.ClientIP(c.Request),
				})
			}
			Fail(c, http.StatusForbidden, "权限不足：角色 %s 不具备 %s 权限", auth.RoleText(role), string(p))
			c.Abort()
			return
		}
		c.Next()
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}
