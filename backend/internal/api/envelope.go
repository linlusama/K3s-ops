// Package api HTTP 层：路由、中间件、统一响应信封。
// 信封结构：{ data, meta:{clusterId, stale, lastSyncAt, servedAt} }——
// stale 时前端保留旧数据并标记"数据可能过期"，而不是报错清空（设计文档 §7.1）。
package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Meta 响应元信息。
type Meta struct {
	ClusterID  string    `json:"clusterId"`
	Stale      bool      `json:"stale"`
	LastSyncAt time.Time `json:"lastSyncAt"`
	ServedAt   time.Time `json:"servedAt"`
}

// ErrorBody 错误响应（machine-readable code + 可读原因）。
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code               int      `json:"code"`
	Message            string   `json:"message"`
	MissingEnvironment []string `json:"missingEnvironment,omitempty"`
}

// OK 输出成功信封。
func (s *Server) OK(c *gin.Context, data any) {
	s.setAuditTask(c, data)
	snap := s.state.Snapshot()
	c.JSON(http.StatusOK, gin.H{
		"data": data,
		"meta": Meta{
			ClusterID:  s.cfg.ClusterID,
			Stale:      snap.Stale,
			LastSyncAt: snap.LastSyncAt,
			ServedAt:   time.Now(),
		},
	})
}

// Fail 输出错误。
func Fail(c *gin.Context, status int, format string, args ...any) {
	c.JSON(status, ErrorBody{Error: ErrorDetail{
		Code:    status,
		Message: fmt.Sprintf(format, args...),
	}})
}
