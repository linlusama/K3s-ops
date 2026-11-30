package api

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/gin-gonic/gin"
)

func mcpDownloads() []string {
	return []string{"ops-mcp-darwin-arm64.tar.gz", "ops-mcp-darwin-amd64.tar.gz", "ops-mcp-linux-amd64.tar.gz", "ops-mcp-linux-arm64.tar.gz", "ops-mcp-windows-amd64.zip", "SHA256SUMS"}
}
func (s *Server) registerMCPDownloads(r *gin.Engine) {
	r.GET("/mcp/downloads/:file", func(c *gin.Context) {
		name := c.Param("file")
		if s.cfg.MCPDistDir == "" || !slices.Contains(mcpDownloads(), name) {
			c.Status(404)
			return
		}
		path := filepath.Join(s.cfg.MCPDistDir, name)
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() {
			c.Status(404)
			return
		}
		c.FileAttachment(path, name)
	})
	r.GET("/mcp/ca.pem", func(c *gin.Context) {
		if s.cfg.MCPCAFile == "" {
			c.Status(404)
			return
		}
		info, e := os.Lstat(s.cfg.MCPCAFile)
		if e != nil || !info.Mode().IsRegular() {
			c.Status(404)
			return
		}
		c.Header("Content-Type", "application/x-pem-file")
		c.FileAttachment(s.cfg.MCPCAFile, "ops-ca.pem")
	})
}
