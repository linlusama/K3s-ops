package api

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"k3s-ops/backend/internal/search"
)

// handleSearch GET /api/v1/search?q=
func (s *Server) handleSearch(c *gin.Context) {
	nodes := search.NodeAddresses(s.cache)
	s = s.forRequest(c)
	q := search.NormalizeQuery(c.Query("q"))
	if utf8.RuneCountInString(q) < 2 {
		Fail(c, http.StatusBadRequest, "搜索词至少 2 个字符")
		return
	}
	if utf8.RuneCountInString(q) > 256 {
		Fail(c, http.StatusBadRequest, "搜索词最多 256 个字符")
		return
	}
	resp := search.Search(s.cache, q, nodes...)
	filtered := make([]search.Result, 0, len(resp.Results))
	for _, v := range resp.Results {
		page := strings.TrimPrefix(strings.SplitN(v.Target, "?", 2)[0], "/")
		if s.auth.Can(actor(c), "page."+page) {
			filtered = append(filtered, v)
		}
	}
	resp.Results = filtered
	resp.Total = len(filtered)
	search.SortResults(resp.Results)
	s.OK(c, resp)
}
