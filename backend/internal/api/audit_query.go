package api

import (
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
)

func (s *Server) allowedAudit(e audit.Entry) bool {
	if s.scope == nil {
		return true
	}
	grant := s.scope.grant
	if e.Namespace == "" || !grant.AllowsNamespace(e.Namespace) {
		return false
	}
	if e.Business != "" {
		return grant.Allows(e.Namespace, e.Business)
	}
	// Historical records predate ownership snapshots. Resolve only resources that
	// are still in the viewer's current scope; never expose an entire namespace.
	kind, name := splitTarget(e.Target)
	if e.JobID != "" {
		if s.releases != nil {
			if r, ok := s.releases.Get(e.JobID); ok {
				return s.allowedRelease(r)
			}
		}
		if s.jobs != nil {
			if j, ok := s.jobs.Get(e.JobID); ok {
				return s.allowedTask(j)
			}
		}
	}
	return s.scope.allowed(kind, e.Namespace, name)
}

func (s *Server) handleAuditQuery(c *gin.Context) {
	s = s.forRequest(c)
	if s.audit == nil {
		Fail(c, 503, "操作审计服务尚未就绪")
		return
	}
	f := audit.Filter{Actor: c.Query("actor"), Action: c.Query("action"), Target: c.Query("target"), Query: c.Query("q"), Category: c.Query("category"), Result: c.Query("result"), Namespace: c.Query("namespace"), Business: c.Query("business"), Event: c.Query("event"), Page: 1, Size: 200, Allow: s.allowedAudit}
	for _, value := range []string{f.Actor, f.Action, f.Target, f.Query, f.Category, f.Result, f.Namespace, f.Business, f.Event} {
		if len(value) > 500 {
			Fail(c, 400, "审计筛选条件过长")
			return
		}
	}
	if f.Result != "" && f.Result != "success" && f.Result != "submitted" && f.Result != "denied" && f.Result != "failed" {
		Fail(c, 400, "操作结果筛选无效")
		return
	}
	if f.Event != "" && f.Event != "operation" && f.Event != "execution" {
		Fail(c, 400, "记录类型筛选无效")
		return
	}
	for key, dest := range map[string]*time.Time{"start": &f.Start, "end": &f.End} {
		if value := c.Query(key); value != "" {
			v, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				Fail(c, 400, "时间筛选需使用带时区的日期时间")
				return
			}
			*dest = v
		}
	}
	if !f.Start.IsZero() && !f.End.IsZero() && f.Start.After(f.End) {
		Fail(c, 400, "开始时间不能晚于结束时间")
		return
	}
	if id := c.Query("environment"); id != "" {
		env, ok := s.reg.EnvironmentByID(id)
		if !ok {
			Fail(c, 400, "环境不存在或不在授权范围内")
			return
		}
		f.Namespaces = append([]string{}, env.Namespaces...)
	}
	paged := c.Query("page") != ""
	if paged {
		for key, dest := range map[string]*int{"page": &f.Page, "pageSize": &f.Size} {
			value := c.Query(key)
			if value == "" {
				if key == "pageSize" {
					f.Size = 20
				}
				continue
			}
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || key == "page" && n > 10000 || key == "pageSize" && n > 100 {
				Fail(c, 400, "分页参数无效")
				return
			}
			*dest = n
		}
	} else {
		if n, err := strconv.Atoi(c.Query("limit")); err == nil && n > 0 && n <= 1000 {
			f.Size = n
		}
	}
	// Reject unauthorized explicit filters instead of confusing them with no data.
	if s.scope != nil && ((f.Namespace != "" && !s.scope.grant.AllowsNamespace(f.Namespace)) || (f.Business != "" && !s.scope.grant.AllowsBusiness(f.Business))) {
		Fail(c, 403, "审计范围超出当前账号授权")
		return
	}
	f.Query = strings.TrimSpace(f.Query)
	page, err := s.audit.Search(f)
	if err != nil {
		Fail(c, 503, "审计记录暂时无法读取，请稍后重试")
		return
	}
	c.Header("Cache-Control", "no-store")
	if paged {
		s.OK(c, page)
	} else {
		s.OK(c, page.Entries)
	}
}
