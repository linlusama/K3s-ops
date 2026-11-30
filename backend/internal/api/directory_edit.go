package api

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/catalog"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type directoryInformation struct {
	Namespace         string   `json:"namespace"`
	Kind              string   `json:"kind"`
	Name              string   `json:"name"`
	DisplayName       string   `json:"displayName"`
	Code              string   `json:"code"`
	Category          string   `json:"category"`
	Purpose           string   `json:"purpose"`
	Business          string   `json:"business"`
	ExplicitBusiness  string   `json:"explicitBusiness"`
	AutomaticBusiness string   `json:"automaticBusiness"`
	Groups            []string `json:"groups"`
	Revision          string   `json:"revision"`
	entry             catalog.Entry
	uid               string
}
type directoryInput struct {
	DisplayName string `json:"displayName"`
	Code        string `json:"code"`
	Category    string `json:"category"`
	Purpose     string `json:"purpose"`
	Business    string `json:"business"`
	Revision    string `json:"revision"`
}

func (s *Server) directoryInformation(ctx context.Context, c *gin.Context) (directoryInformation, error) {
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	out := directoryInformation{Namespace: ns, Kind: kind, Name: name, Groups: []string{}}
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || (kind != "deployment" && kind != "statefulset" && kind != "service") {
		return out, gatewayErr(400, "服务目录对象无效")
	}
	grant := s.accessScope(c)
	entry := s.cat.Lookup(ns, kind, name)
	if !grant.Allows(ns, catalogBusiness(entry, name)) {
		return out, gatewayErr(403, "此服务不在当前业务与名称空间授权范围内")
	}
	var object metav1.Object
	var err error
	switch kind {
	case "deployment":
		object, err = s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	case "statefulset":
		object, err = s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "service":
		object, err = s.clientset.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return out, gatewayErr(409, "服务对象已变化或暂不可读取，请刷新目录后重试")
	}
	if object.GetDeletionTimestamp() != nil || object.GetUID() == "" {
		return out, gatewayErr(409, "服务对象正在删除或标识不完整，请刷新目录")
	}
	// Shared Services require visibility of all backing workloads. Metadata cannot
	// become a shortcut around the resource's existing data scope.
	if kind == "service" && grant.Restricted() {
		view := s.forRequest(c)
		if view.scope == nil || !view.scope.allowed(kind, ns, name) {
			return out, gatewayErr(403, "共享服务的关联应用不在完整授权范围内")
		}
	}
	out.entry = entry
	out.uid = string(object.GetUID())
	out.DisplayName, out.Code, out.Category, out.Purpose = entry.DisplayName, entry.DirectoryCode, entry.DirectoryCategory, entry.DirectoryPurpose
	out.Business = catalogBusiness(entry, name)
	out.ExplicitBusiness = entry.BusinessGroup
	automatic := entry
	automatic.BusinessGroup = ""
	out.AutomaticBusiness = catalogBusiness(automatic, name)
	groups := map[string]bool{}
	for _, id := range []string{"common", "cyan", "gold", "orange", "red", "educhain", "cui", "learning", "study", "distribution", "python", "middleware", "platform", "unassigned"} {
		groups[id] = true
	}
	for _, e := range s.cat.List() {
		if e.BusinessGroup != "" {
			groups[e.BusinessGroup] = true
		}
	}
	for id := range groups {
		if grant.Allows(ns, id) {
			out.Groups = append(out.Groups, id)
		}
	}
	sort.Strings(out.Groups)
	out.Revision = gatewayHash([]any{entry, out.uid})
	return out, nil
}
func (s *Server) handleDirectoryRead(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	info, err := s.directoryInformation(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, info)
}
func (s *Server) handleDirectoryUpdate(c *gin.Context) {
	var req directoryInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if c.ShouldBindJSON(&req) != nil || req.Revision == "" {
		Fail(c, 400, "目录信息或版本无效，请重新读取后保存")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	state, err := s.directoryInformation(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if state.Revision != req.Revision {
		Fail(c, 409, "服务目录信息已变化，请重新读取后再保存")
		return
	}
	next := state.entry
	next.DisplayName, next.DirectoryCode, next.DirectoryCategory, next.DirectoryPurpose, next.BusinessGroup = req.DisplayName, req.Code, req.Category, req.Purpose, req.Business
	if err = catalog.ValidateDirectory(next); err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	if req.Business != strings.TrimSpace(req.Business) {
		Fail(c, 400, "业务分组无效")
		return
	}
	allowed := req.Business == ""
	for _, id := range state.Groups {
		if req.Business == id {
			allowed = true
		}
	}
	if !allowed || !s.accessScope(c).Allows(state.Namespace, catalogBusiness(next, state.Name)) {
		Fail(c, 403, "请选择当前账号授权范围内的业务分组")
		return
	}
	if state.entry.BusinessGroup != next.BusinessGroup && s.jobs != nil {
		for _, j := range s.jobs.List(10000) {
			if !j.State.Terminal() && j.Namespace == state.Namespace && j.Target == state.Kind+"/"+state.Name {
				Fail(c, 409, "应用有进行中的变更，请结束后再调整业务归属")
				return
			}
		}
	}
	if err = s.cat.CompareAndSwap(state.entry, &next); err != nil {
		Fail(c, 409, "目录未保存：%s", err)
		return
	}
	changed := []string{}
	for _, pair := range []struct{ label, before, after string }{{"展示名称", state.entry.DisplayName, next.DisplayName}, {"业务标识", state.entry.DirectoryCode, next.DirectoryCode}, {"服务类型", state.entry.DirectoryCategory, next.DirectoryCategory}, {"用途说明", state.entry.DirectoryPurpose, next.DirectoryPurpose}, {"业务归属", state.entry.BusinessGroup, next.BusinessGroup}} {
		if pair.before != pair.after {
			changed = append(changed, pair.label)
		}
	}
	if len(changed) > 0 {
		c.Set("auditSummary", "修改服务目录："+strings.Join(changed, "、"))
	} else {
		c.Set("auditSummary", "服务目录信息未发生变化")
	}
	state.DisplayName, state.Code, state.Category, state.Purpose, state.ExplicitBusiness = next.DisplayName, next.DirectoryCode, next.DirectoryCategory, next.DirectoryPurpose, next.BusinessGroup
	state.Business = catalogBusiness(next, state.Name)
	state.Revision = gatewayHash([]any{next, state.uid})
	s.OK(c, state)
}
