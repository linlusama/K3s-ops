package api

import (
	"errors"
	"math"
	"net/http"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/auth"
)

type loginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// handleLogin POST /api/v1/auth/login
func (s *Server) handleLogin(c *gin.Context) {
	s = s.forRequest(c)
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "请求体格式错误: %v", err)
		return
	}
	token, user, err := s.auth.Login(req.Username, req.Password)
	if err != nil {
		if errors.Is(err, auth.ErrSessionPersistence) {
			Fail(c, http.StatusServiceUnavailable, "会话暂时无法保存，请稍后重试")
			return
		}
		Fail(c, http.StatusUnauthorized, "%s", err.Error())
		return
	}
	c.Set("user", user.Username)
	// HttpOnly cookie：SSE 用；SameSite=Lax 内网同源场景足够
	s.setAuthCookie(c, token)
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"token": token, "username": user.Username,
			"displayName": user.DisplayName, "role": string(user.Role), "roles": user.RoleIDs(), "scope": s.auth.Scope(user.Username), "actionScopes": s.publicActionScopes(user.Username), "permissions": s.auth.Permissions(user.Username), "roleName": s.auth.UserRoleName(user.Username),
		},
	})
}

// handleLogout DELETE /api/v1/auth/logout
func (s *Server) handleLogout(c *gin.Context) {
	s = s.forRequest(c)
	token := bearerToken(c.Request)
	if token == "" {
		if ck, err := c.Request.Cookie(auth.CookieName); err == nil {
			token = ck.Value
		}
	}
	if token != "" {
		if err := s.auth.Logout(token); err != nil {
			Fail(c, http.StatusServiceUnavailable, "注销暂时无法保存，请重试退出")
			return
		}
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(auth.CookieName, "", -1, "/", "", false, true)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}

// handleMe GET /api/v1/auth/me
func (s *Server) handleMe(c *gin.Context) {
	s = s.forRequest(c)
	s.setAuthCookie(c, c.GetString("authToken"))
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"username": c.GetString("user"),
		"role":     c.GetString("role"), "roles": s.auth.UserRoles(actor(c)), "scope": s.auth.Scope(actor(c)), "actionScopes": s.publicActionScopes(actor(c)), "permissions": s.auth.Permissions(c.GetString("user")), "roleName": s.auth.UserRoleName(actor(c)),
	}})
}

func (s *Server) publicActionScopes(user string) map[string]*auth.DataScope {
	out := map[string]*auth.DataScope{}
	for _, permission := range []string{"jenkins.trigger", "jenkins.rollback", "job.control"} {
		out[permission] = s.auth.ScopeFor(user, permission)
	}
	return out
}

func (s *Server) setAuthCookie(c *gin.Context, token string) {
	if token == "" {
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(auth.CookieName, token, int(math.Ceil(s.auth.SessionTTL().Seconds())), "/", "", secureAutomation(s, c.Request), true)
}
