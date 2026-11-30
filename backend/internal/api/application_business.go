package api

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/registry"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type applicationBusiness struct {
	Namespace        string   `json:"namespace"`
	Kind             string   `json:"kind"`
	Name             string   `json:"name"`
	Business         string   `json:"business"`
	ExplicitBusiness string   `json:"explicitBusiness"`
	Revision         string   `json:"revision"`
	Groups           []string `json:"groups"`
	entry            catalog.Entry
	uid              types.UID
}

func (s *Server) applicationBusinessState(ctx context.Context, c *gin.Context) (applicationBusiness, error) {
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	out := applicationBusiness{Namespace: ns, Kind: kind, Name: name}
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || (kind != "deployment" && kind != "statefulset") {
		return out, gatewayErr(400, "应用目标无效")
	}
	if e, ok := s.reg.EnvironmentByID(s.reg.ResolveNamespace(ns)); ok && e.Kind == registry.KindSystem {
		return out, gatewayErr(403, "系统域资源请在服务台账中维护")
	}
	var err error
	if kind == "deployment" {
		d, e := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		err = e
		if e == nil {
			out.uid = d.UID
		}
	} else {
		d, e := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		err = e
		if e == nil {
			out.uid = d.UID
		}
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return out, gatewayErr(503, "无法读取应用，请稍后重试")
	}
	registered := false
	groups := map[string]bool{}
	for _, id := range []string{"common", "cyan", "gold", "orange", "red", "educhain", "cui", "learning", "study", "distribution", "python", "middleware", "platform", "unassigned"} {
		groups[id] = true
	}
	for _, entry := range s.cat.List() {
		if entry.Namespace == ns && entry.Kind == kind && entry.Name == name {
			registered = true
		}
		if entry.BusinessGroup != "" {
			groups[entry.BusinessGroup] = true
		}
	}
	if apierrors.IsNotFound(err) && !registered {
		return out, gatewayErr(404, "应用不存在或尚未完成登记，请刷新后重试")
	}
	out.entry = s.cat.Lookup(ns, kind, name)
	out.Business = s.business(ns, kind, name)
	out.ExplicitBusiness = out.entry.BusinessGroup
	out.Revision = gatewayHash([]any{out.entry, out.uid})
	for id := range groups {
		out.Groups = append(out.Groups, id)
	}
	sort.Strings(out.Groups)
	return out, nil
}

func (s *Server) handleApplicationBusiness(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	state, err := s.applicationBusinessState(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, state)
}

func (s *Server) handleApplicationBusinessUpdate(c *gin.Context) {
	var req struct {
		Business string `json:"business"`
		Revision string `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil || len(req.Business) > 100 || strings.TrimSpace(req.Business) != req.Business {
		Fail(c, 400, "业务分组格式无效")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	state, err := s.applicationBusinessState(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if req.Revision == "" || state.Revision != req.Revision {
		Fail(c, 409, "应用归属已变化，请重新读取后再保存")
		return
	}
	allowed := req.Business == ""
	for _, id := range state.Groups {
		if id == req.Business {
			allowed = true
		}
	}
	if !allowed {
		Fail(c, 400, "请选择已有业务分组")
		return
	}
	for _, j := range s.jobs.List(10000) {
		if !j.State.Terminal() && j.Namespace == state.Namespace && j.Target == state.Kind+"/"+state.Name {
			Fail(c, 409, "应用有进行中的变更，请等待结束后调整分组")
			return
		}
	}
	next := state.entry
	next.BusinessGroup = req.Business
	if err = s.cat.CompareAndSwap(state.entry, &next); err != nil {
		Fail(c, 409, "分组未保存：%s", err)
		return
	}
	state.entry = next
	state.ExplicitBusiness = req.Business
	before := state.Business
	state.Business = s.business(state.Namespace, state.Kind, state.Name)
	state.Revision = gatewayHash([]any{next, state.uid})
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "application.business", Namespace: state.Namespace, Target: state.Kind + "/" + state.Name, Summary: before + " → " + state.Business, Result: "ok", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, state)
}
