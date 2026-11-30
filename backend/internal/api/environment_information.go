package api

import (
	"context"
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/registry"
	"k3s-ops/backend/internal/releases"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type informationOption struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Disabled bool   `json:"disabled,omitempty"`
}
type environmentInformation struct {
	registry.Metadata
	ID               string              `json:"id"`
	Kind             string              `json:"kind"`
	Namespaces       []string            `json:"namespaces,omitempty"`
	EnvironmentID    string              `json:"environmentId"`
	AssignmentLocked bool                `json:"assignmentLocked"`
	Options          []informationOption `json:"environments,omitempty"`
	Revision         string              `json:"revision"`
	registryRevision string
}

func (s *Server) environmentInformation(c *gin.Context, namespace bool) (environmentInformation, error) {
	out := environmentInformation{}
	envs, metadata, revision := s.reg.InformationSnapshot()
	out.registryRevision = revision
	out.Revision = revision
	if !namespace {
		for _, e := range envs {
			if e.ID == c.Param("envId") {
				out.ID = e.ID
				out.Kind = string(e.Kind)
				out.Metadata = registry.Metadata{DisplayName: e.Name, Owner: e.Owner, Description: e.Description}
				out.Namespaces = e.Namespaces
				return out, nil
			}
		}
		return out, gatewayErr(404, "环境不存在，请刷新列表")
	}
	ns := c.Param("ns")
	if len(validation.IsDNS1123Label(ns)) > 0 {
		return out, gatewayErr(400, "命名空间标识无效")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	obj, err := s.clientset.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return out, gatewayErr(404, "命名空间不存在，请刷新列表")
	}
	if err != nil {
		return out, gatewayErr(503, "无法核对命名空间，请稍后重试")
	}
	if obj.DeletionTimestamp != nil {
		return out, gatewayErr(409, "命名空间正在删除，暂不能编辑")
	}
	out.ID = ns
	out.Kind = "namespace"
	out.Metadata = metadata[ns]
	out.Revision = gatewayHash([]any{revision, obj.UID})
	out.AssignmentLocked = ns == "kube-system" || ns == "kube-public" || ns == "kube-node-lease"
	out.Options = []informationOption{{ID: "", Name: "独立命名空间 · 未登记环境"}}
	for _, e := range envs {
		belongs := false
		for _, v := range e.Namespaces {
			if v == ns {
				belongs = true
				out.EnvironmentID = e.ID
				if e.Kind == registry.KindSystem {
					out.AssignmentLocked = true
				}
			}
		}
		if e.Kind == registry.KindBusiness || belongs {
			out.Options = append(out.Options, informationOption{ID: e.ID, Name: e.Name, Disabled: e.State == registry.StateFrozen || e.Kind == registry.KindSystem})
		}
	}
	return out, nil
}
func (s *Server) handleEnvironmentInformation(c *gin.Context) { s.readEnvironmentInformation(c, false) }
func (s *Server) handleNamespaceInformation(c *gin.Context)   { s.readEnvironmentInformation(c, true) }
func (s *Server) readEnvironmentInformation(c *gin.Context, namespace bool) {
	state, err := s.environmentInformation(c, namespace)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, state)
}
func (s *Server) handleEnvironmentInformationUpdate(c *gin.Context) {
	s.saveEnvironmentInformation(c, false)
}
func (s *Server) handleNamespaceInformationUpdate(c *gin.Context) {
	s.saveEnvironmentInformation(c, true)
}
func (s *Server) saveEnvironmentInformation(c *gin.Context, namespace bool) {
	var req struct {
		registry.Metadata
		EnvironmentID *string `json:"environmentId"`
		Revision      string  `json:"revision"`
	}
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "信息格式无效")
		return
	}
	if err := registry.ValidateMetadata(req.Metadata, !namespace); err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	state, err := s.environmentInformation(c, namespace)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if req.Revision == "" || req.Revision != state.Revision {
		Fail(c, 409, "信息已变化，请重新读取后再保存")
		return
	}
	if namespace {
		if req.EnvironmentID == nil {
			Fail(c, 400, "请选择环境归属")
			return
		}
		if *req.EnvironmentID != state.EnvironmentID {
			if state.AssignmentLocked {
				Fail(c, 400, "系统命名空间的环境归属不可调整")
				return
			}
			if s.jobs != nil {
				for _, j := range s.jobs.List(10000) {
					if j.Namespace == state.ID && !j.State.Terminal() {
						Fail(c, 409, "命名空间有进行中的变更，请等待完成后调整归属")
						return
					}
				}
			}
			if s.releases != nil {
				for _, r := range s.releases.List() {
					if !releases.Active(r) {
						continue
					}
					busy := r.Namespace == state.ID
					for _, target := range r.Before {
						busy = busy || target.Namespace == state.ID
					}
					if busy {
						Fail(c, 409, "命名空间仍有发布任务，请等待完成后调整归属")
						return
					}
				}
			}
		}
		err = s.reg.UpdateNamespaceInfo(state.ID, req.Metadata, *req.EnvironmentID, state.registryRevision)
	} else {
		err = s.reg.UpdateEnvironmentInfo(state.ID, req.Metadata, state.registryRevision)
	}
	if errors.Is(err, registry.ErrConflict) {
		Fail(c, 409, "信息已变化，请重新读取后再保存")
		return
	}
	if errors.Is(err, registry.ErrPersistence) {
		Fail(c, 503, "信息暂未保存，请稍后重试")
		return
	}
	if err != nil {
		Fail(c, 400, "%s", err)
		return
	}
	kind := "environment"
	action := "environment.information"
	summary := "更新显示名称、负责人和说明"
	if namespace {
		kind = "namespace"
		action = "namespace.information"
		summary += "；环境=" + state.EnvironmentID + " → " + *req.EnvironmentID
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: action, Namespace: func() string {
		if namespace {
			return state.ID
		}
		return ""
	}(), Target: kind + "/" + state.ID, Summary: summary, Result: "ok", SourceIP: audit.ClientIP(c.Request)})
	s.OK(c, gin.H{"saved": true, "id": state.ID})
}
