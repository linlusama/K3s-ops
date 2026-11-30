package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/pipelinelayout"
	"k3s-ops/backend/internal/releases"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func gatewayShapeReason(i *netv1.Ingress) string {
	if len(i.OwnerReferences) > 0 {
		return "此规则由其他控制器管理，请从对应控制器修改"
	}
	if i.Spec.DefaultBackend != nil || len(i.Spec.Rules) != 1 || i.Spec.Rules[0].HTTP == nil || len(i.Spec.Rules[0].HTTP.Paths) == 0 {
		return "当前表单支持单域名的 HTTP 路径规则，复杂规则需从原入口维护"
	}
	if len(i.Spec.TLS) > 1 {
		return "此规则使用多组 TLS 证书，需从原入口维护"
	}
	if len(i.Spec.TLS) == 1 {
		for _, host := range i.Spec.TLS[0].Hosts {
			if host != i.Spec.Rules[0].Host {
				return "TLS 关联了其他域名，需从原入口维护"
			}
		}
	}
	for _, path := range i.Spec.Rules[0].HTTP.Paths {
		if path.Backend.Service == nil || path.PathType == nil || (*path.PathType != netv1.PathTypeExact && *path.PathType != netv1.PathTypePrefix) {
			return "当前表单支持 Service 后端的前缀与精确匹配规则"
		}
	}
	return ""
}

func gatewayDeletable(i *netv1.Ingress) bool {
	return gatewayEditable(i) && i.Labels[gatewayOwnerLabel] == gatewayManager && i.Labels["k3s-ops.io/deployment-id"] == ""
}

func (s *Server) gatewayPipelineTarget(ns, business string, i *netv1.Ingress) (appdeploy.Spec, string, error) {
	marker := i.Labels["k3s-ops.io/deployment-id"]
	for _, entry := range s.cat.List() {
		if entry.Namespace != ns || entry.Name != i.Name || entry.BusinessGroup != business || (entry.Kind != "deployment" && entry.Kind != "statefulset") {
			continue
		}
		spec := appdeploy.Spec{Namespace: ns, Name: entry.Name, Kind: entry.Kind, Business: business}
		job := normalizeJobPath(entry.JenkinsJob)
		if marker == appdeploy.Hash([]string{ns, entry.Kind, entry.Name, business})[:24] && pipelinelayout.Allowed(business, ns, job) {
			return spec, job, nil
		}
	}
	return appdeploy.Spec{}, "", fmt.Errorf("应用入口尚未关联可同步的托管流水线，请先核对业务台账")
}

// Validate existing targets too: an update cannot take over another business's
// route merely by replacing its backend with an authorized Service.
func (s *Server) authorizeExistingGateway(ctx context.Context, c *gin.Context, ns string, req gatewayRequest, old *netv1.Ingress) error {
	if reason := gatewayShapeReason(old); reason != "" {
		return gatewayErr(409, reason)
	}
	if req.Action == "delete" && !gatewayDeletable(old) {
		return gatewayErr(409, "此入口可编辑；删除需先调整原应用或外部发布配置，避免下次发布重新创建")
	}
	if declared := old.Labels["k3s-ops.io/business"]; declared != "" && declared != req.Spec.Business {
		return gatewayErr(403, "不能修改其他业务的路由")
	}
	view := s.forRequest(c)
	for _, path := range old.Spec.Rules[0].HTTP.Paths {
		name := path.Backend.Service.Name
		svc, err := s.clientset.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) && old.Labels[gatewayOwnerLabel] == gatewayManager && old.Labels["k3s-ops.io/business"] == req.Spec.Business {
			continue
		}
		if err != nil {
			return gatewayErr(409, "原后端 Service 不可读取，无法确认路由归属")
		}
		if view.scope != nil && !view.scope.allowed("service", ns, name) {
			return gatewayErr(403, "现有路由包含未授权的后端服务")
		}
		if err := s.gatewayServiceIdentity(ctx, ns, svc, req.Spec.Business); err != nil {
			return err
		}
	}
	return nil
}

type gatewayPipelineChange struct {
	job      string
	previous string
	next     string
}

func (s *Server) planGatewayPipeline(c *gin.Context, ns string, p *gatewayPlan, dependencies map[string]string) error {
	if p.previous == nil || p.previous.Labels["k3s-ops.io/deployment-id"] == "" {
		return nil
	}
	if p.Request.Action != "update" {
		return gatewayErr(409, "应用流水线生成的入口暂仅支持编辑")
	}
	if !s.auth.Can(actor(c), "jenkins.read") || !s.auth.Can(actor(c), "jenkins.trigger") {
		return gatewayErr(403, "编辑应用入口还需要 Jenkins 查看与发布权限，用于同步发布配置")
	}
	spec, job, err := s.gatewayPipelineTarget(ns, p.Request.Spec.Business, p.previous)
	if err != nil {
		return gatewayErr(409, err.Error())
	}
	if s.jobs != nil {
		for _, active := range s.jobs.List(10000) {
			if !active.State.Terminal() && active.Params["jenkinsJob"] == job {
				return gatewayErr(409, "该应用有进行中的发布或配置任务，请等待完成后再编辑入口")
			}
		}
	}
	if s.releases != nil {
		for _, active := range s.releases.List() {
			if active.Job == job && releases.Active(active) {
				return gatewayErr(409, "该应用有尚未完成的发布验证，请等待完成后再编辑入口")
			}
		}
	}
	if err := s.jenkins.Idle(job); err != nil {
		return gatewayErr(409, "请等待此应用的 Jenkins 构建或排队任务结束后再编辑入口")
	}
	raw, exists, err := s.jenkins.Config(job)
	if err != nil || !exists {
		return gatewayErr(503, "无法读取应用关联的 Jenkins 流水线")
	}
	// The payload contains only the Ingress coordinates, never workload env or Secret contents.
	annotations := map[string]string{}
	for key, value := range p.desired.Annotations {
		if key != "kubectl.kubernetes.io/last-applied-configuration" && key != "k3s-ops.io/route-change" {
			annotations[key] = value
		}
	}
	manifest, _ := json.Marshal(map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": map[string]any{"name": p.desired.Name, "namespace": ns, "labels": p.desired.Labels, "annotations": annotations}, "spec": p.desired.Spec})
	next, err := appdeploy.ReplaceManagedIngress(raw, spec, manifest)
	if err != nil {
		return gatewayErr(409, err.Error())
	}
	script, err := appdeploy.PipelineScript(next)
	if err != nil {
		return gatewayErr(409, err.Error())
	}
	if err := s.jenkins.ValidatePipeline(script); err != nil {
		return gatewayErr(409, "同步后的 Jenkins 流水线校验未通过")
	}
	dependencies["jenkins-config"] = gatewayHash(raw)
	dependencies["jenkins-job"] = job
	p.pipeline = &gatewayPipelineChange{job: job, previous: raw, next: next}
	p.JenkinsJob = job
	p.Warnings = append(p.Warnings, "将同步应用流水线中的这条 Ingress 配置，后续发布继续使用；本次不触发构建，也不重启 Pod。")
	return nil
}

func (s *Server) backupGatewayPipeline(id string, p *gatewayPipelineChange) error {
	dir := filepath.Join(s.cfg.DataDir, "gateway-route-backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, id+".xml"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(p.previous)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}
