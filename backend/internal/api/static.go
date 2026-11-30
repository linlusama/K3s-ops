package api

import (
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/webfs"
)

// mountStatic 挂载前端 SPA：优先 --static-dir，其次内嵌资源。
// /api 与 /healthz 不参与 SPA 回退；index.html 不缓存，assets/ 长缓存。
//
// 注意：index.html 必须直接回写字节，不能交给 http.FileServer——
// FileServer 对 * /index.html 的请求会 301 到 ./，与 SPA 回退组合成无限重定向循环。
func (s *Server) mountStatic(r *gin.Engine) {
	var fsys fs.FS
	if s.cfg.StaticDir != "" {
		if st, err := os.Stat(s.cfg.StaticDir); err == nil && st.IsDir() {
			fsys = os.DirFS(s.cfg.StaticDir)
		}
	}
	if fsys == nil {
		fsys = webfs.Embedded()
	}
	if _, err := fs.Stat(fsys, "index.html"); err != nil {
		return // 无前端资源（纯 API 模式）
	}

	fileServer := http.FileServer(http.FS(fsys))
	serveIndex := func(c *gin.Context) {
		data, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			Fail(c, http.StatusInternalServerError, "读取 index.html 失败")
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	}

	r.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/api") || p == "/healthz" {
			Fail(c, http.StatusNotFound, "路由不存在: %s", p)
			return
		}
		name := strings.TrimPrefix(p, "/")
		if name == "" || name == "index.html" {
			serveIndex(c)
			return
		}
		if st, err := fs.Stat(fsys, name); err == nil && !st.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				c.Header("Cache-Control", "public, max-age=86400")
			} else {
				c.Header("Cache-Control", "no-cache")
			}
			c.Request.URL.Path = "/" + name
			fileServer.ServeHTTP(c.Writer, c.Request)
			return
		}
		// SPA 回退：前端路由（/overview 等）返回 index.html
		serveIndex(c)
	})
}
