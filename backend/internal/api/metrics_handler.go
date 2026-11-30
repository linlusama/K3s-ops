package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/tsdb"
)

var rangeWindows = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
}

// handleMetricsHistory GET /clusters/{cid}/metrics/history?scope=cluster|node:<name>&range=24h
// 返回多条序列（cpuUsed/cpuReq/cpuCap/memUsed/memReq/memCap[/disk*]）。
func (s *Server) handleMetricsHistory(c *gin.Context) {
	s = s.forRequest(c)
	scope := c.DefaultQuery("scope", "cluster")
	rng := c.DefaultQuery("range", "24h")
	w, ok := rangeWindows[rng]
	if !ok {
		Fail(c, http.StatusBadRequest, "range 取值 1h|6h|24h|7d")
		return
	}
	seriesNames := []string{"cpuUsed", "cpuReq", "cpuCap", "memUsed", "memReq", "memCap"}
	if scope != "cluster" {
		seriesNames = append(seriesNames, "diskRootAvail", "diskDataAvail")
	}
	out := make([]tsdb.Series, 0, len(seriesNames))
	for _, name := range seriesNames {
		pts, err := s.tsdb.Query(scope, name, w)
		if err != nil {
			Fail(c, http.StatusBadRequest, "%s", err.Error())
			return
		}
		if pts == nil {
			pts = []tsdb.Point{}
		}
		out = append(out, tsdb.Series{Name: name, Points: pts})
	}
	s.OK(c, gin.H{"scope": scope, "range": rng, "series": out})
}

// handleAlerts GET /clusters/{cid}/alerts —— 活动告警 + 最近恢复。
func (s *Server) handleAlerts(c *gin.Context) {
	s = s.forRequest(c)
	s.OK(c, gin.H{
		"firing":           s.alerts.Firing(),
		"recentlyResolved": s.alerts.RecentlyResolved(),
	})
}
