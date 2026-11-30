package api

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"
)

const appNodePortLabel = "k3s-ops.io/nodeport-mapping"

var appNodePortListOptions = metav1.ListOptions{LabelSelector: appNodePortLabel + "=true"}

type nodePortInput struct {
	WorkloadUID string `json:"workloadUID"`
	TargetPort  int32  `json:"targetPort"`
	Protocol    string `json:"protocol"`
}

type nodePortMapping struct {
	Service    string `json:"service"`
	ServiceUID string `json:"serviceUID"`
	TargetPort int32  `json:"targetPort"`
	NodePort   int32  `json:"nodePort"`
	Protocol   string `json:"protocol"`
	Address    string `json:"address"`
}

type nodePortSuggestion struct {
	Container string `json:"container"`
	Name      string `json:"name,omitempty"`
	Port      int32  `json:"port"`
	Transport string `json:"transport"`
}

func nodePortTransport(protocol string) corev1.Protocol {
	switch protocol {
	case "http", "https", "tcp":
		return corev1.ProtocolTCP
	case "udp":
		return corev1.ProtocolUDP
	default:
		return ""
	}
}

func nodePortAddress(host string, port int32, protocol string) string {
	if host == "" || port == 0 {
		return ""
	}
	address := net.JoinHostPort(host, strconv.Itoa(int(port)))
	if protocol == "http" || protocol == "https" {
		return protocol + "://" + address + "/"
	}
	return address
}

func nodePortOwner(kind, name string, uid types.UID) metav1.OwnerReference {
	ownerKind := "Deployment"
	if kind == "statefulset" {
		ownerKind = "StatefulSet"
	}
	return metav1.OwnerReference{APIVersion: "apps/v1", Kind: ownerKind, Name: name, UID: uid}
}

func mappedServicePort(svc *corev1.Service) (corev1.ServicePort, bool) {
	if svc.Labels[appNodePortLabel] != "true" || svc.Spec.Type != corev1.ServiceTypeNodePort || len(svc.Spec.Ports) != 1 {
		return corev1.ServicePort{}, false
	}
	p := svc.Spec.Ports[0]
	transport := nodePortTransport(p.Name)
	return p, transport != "" && p.Protocol == transport && p.TargetPort.Type == intstr.Int && p.TargetPort.IntVal == p.Port &&
		p.NodePort != 0 && len(svc.Spec.Selector) != 0
}

func ownedNodePort(svc *corev1.Service, owner metav1.OwnerReference) (corev1.ServicePort, bool) {
	p, valid := mappedServicePort(svc)
	if !valid || len(svc.OwnerReferences) != 1 {
		return p, false
	}
	o := svc.OwnerReferences[0]
	return p, o.UID == owner.UID && o.Name == owner.Name && o.Kind == owner.Kind && o.APIVersion == owner.APIVersion
}

func nodePortMappingFor(svc *corev1.Service, p corev1.ServicePort, host string) nodePortMapping {
	return nodePortMapping{svc.Name, string(svc.UID), p.Port, p.NodePort, strings.ToUpper(p.Name), nodePortAddress(host, p.NodePort, p.Name)}
}

// Services can only express exact label matches. Preserve every constraint in
// the workload selector so this Service selects only the intended Pods.
func nodePortSelector(w *environmentWorkload) map[string]string {
	if w.Selector == nil {
		return nil
	}
	matches := map[string]string{}
	maps.Copy(matches, w.Selector.MatchLabels)
	for _, expr := range w.Selector.MatchExpressions {
		if expr.Operator != metav1.LabelSelectorOpIn || len(expr.Values) != 1 {
			return nil
		}
		if value, exists := matches[expr.Key]; exists && value != expr.Values[0] {
			return nil
		}
		matches[expr.Key] = expr.Values[0]
	}
	if len(matches) == 0 || !labels.SelectorFromSet(matches).Matches(labels.Set(w.Template.Labels)) {
		return nil
	}
	return matches
}

func (s *Server) nodePortWorkload(ctx context.Context, c *gin.Context) (*environmentWorkload, error) {
	ns, kind, name := c.Param("ns"), strings.ToLower(c.Param("kind")), c.Param("name")
	if kind != "deployment" && kind != "statefulset" {
		return nil, gatewayErr(http.StatusBadRequest, "端口映射支持 Deployment 和 StatefulSet")
	}
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, gatewayErr(http.StatusBadRequest, "应用标识无效")
	}
	w, err := s.environmentWorkload(ctx, ns, kind, name)
	switch {
	case apierrors.IsNotFound(err):
		return nil, gatewayErr(http.StatusNotFound, "当前环境的工作负载不存在")
	case err != nil:
		return nil, gatewayErr(http.StatusServiceUnavailable, "无法读取当前环境的工作负载")
	}
	entry := s.cat.Lookup(ns, kind, name)
	if !s.accessScope(c).AllowsApplication(ns, catalogBusiness(entry, name), classifyApplication(&w.Template, w.Labels, entry)) {
		return nil, gatewayErr(http.StatusForbidden, "当前角色无权操作此应用")
	}
	return w, nil
}

func (s *Server) nodePortWriteBlock(w *environmentWorkload) error {
	if s.reg.NamespaceFrozen(w.Namespace) {
		return gatewayErr(http.StatusConflict, "当前环境已冻结")
	}
	if w.Terminating || s.applicationMigrationActive(w.Namespace, w.Kind, w.Name) {
		return gatewayErr(http.StatusConflict, "应用正在删除或迁移，请等待任务结束")
	}
	if s.jobs != nil {
		for _, j := range s.jobs.List(10000) {
			if j.Type == "application-delete" && !j.State.Terminal() && j.Namespace == w.Namespace && j.Target == w.Kind+"/"+w.Name {
				return gatewayErr(http.StatusConflict, "应用正在删除，请等待任务结束")
			}
		}
	}
	return nil
}

func (s *Server) handleNodePortMappings(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 12*time.Second)
	defer cancel()
	w, err := s.nodePortWorkload(ctx, c)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	services, err := s.clientset.CoreV1().Services(w.Namespace).List(ctx, appNodePortListOptions)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "无法读取应用端口映射")
		return
	}
	items := []nodePortMapping{}
	owner := nodePortOwner(w.Kind, w.Name, types.UID(w.UID))
	host := s.nodePortEntryIP()
	for i := range services.Items {
		svc := &services.Items[i]
		if p, ok := ownedNodePort(svc, owner); ok {
			items = append(items, nodePortMappingFor(svc, p, host))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].TargetPort != items[j].TargetPort {
			return items[i].TargetPort < items[j].TargetPort
		}
		return items[i].Protocol < items[j].Protocol
	})
	ports := []nodePortSuggestion{}
	for _, container := range w.Template.Spec.Containers {
		for _, port := range container.Ports {
			transport := port.Protocol
			if transport == "" {
				transport = corev1.ProtocolTCP
			}
			if transport == corev1.ProtocolTCP || transport == corev1.ProtocolUDP {
				ports = append(ports, nodePortSuggestion{container.Name, port.Name, port.ContainerPort, string(transport)})
			}
		}
	}
	entry := s.cat.Lookup(w.Namespace, w.Kind, w.Name)
	editable := s.auth.Can(actor(c), "applications.configure") &&
		s.auth.ScopeForAccess(actor(c), []string{"applications"}, "applications.configure").
			AllowsApplication(w.Namespace, catalogBusiness(entry, w.Name), classifyApplication(&w.Template, w.Labels, entry))
	reason, createReason := "", ""
	if !editable {
		reason = "当前角色只有查看权限"
	} else if err := s.nodePortWriteBlock(w); err != nil {
		editable = false
		reason = err.Error()
	}
	if nodePortSelector(w) == nil {
		createReason = "此应用的 Pod 选择器无法安全用于 Service"
	}
	s.OK(c, gin.H{"workloadUID": w.UID, "items": items, "ports": ports, "editable": editable, "reason": reason, "createReason": createReason})
}

func (s *Server) handleNodePortCreate(c *gin.Context) {
	var req nodePortInput
	if err := c.ShouldBindJSON(&req); err != nil {
		Fail(c, http.StatusBadRequest, "请提供工作负载 UID、容器端口和协议")
		return
	}
	req.Protocol = strings.ToLower(strings.TrimSpace(req.Protocol))
	transport := nodePortTransport(req.Protocol)
	if req.WorkloadUID == "" || req.TargetPort < 1 || req.TargetPort > 65535 || transport == "" {
		Fail(c, http.StatusBadRequest, "容器端口须为 1–65535 的整数，协议支持 TCP、UDP、HTTP、HTTPS")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	w, err := s.nodePortWorkload(ctx, c)
	if err == nil && w.UID != req.WorkloadUID {
		err = gatewayErr(http.StatusConflict, "工作负载已更换，请刷新后再添加映射")
	}
	if err == nil {
		err = s.nodePortWriteBlock(w)
	}
	if err != nil {
		gatewayFail(c, err)
		return
	}
	selector := nodePortSelector(w)
	if selector == nil {
		Fail(c, http.StatusConflict, "此应用的 Pod 选择器无法安全用于 Service")
		return
	}
	services := s.clientset.CoreV1().Services(w.Namespace)
	owner := nodePortOwner(w.Kind, w.Name, types.UID(w.UID))
	existing, err := services.List(ctx, appNodePortListOptions)
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "无法核对现有端口映射")
		return
	}
	reply := func(svc *corev1.Service, p corev1.ServicePort) {
		if svc.DeletionTimestamp != nil || p.Name != req.Protocol || !maps.Equal(svc.Spec.Selector, selector) {
			Fail(c, http.StatusConflict, "此容器端口和传输协议已有映射，请先检查现有映射")
			return
		}
		c.Set("auditSummary", fmt.Sprintf("%s %d → NodePort %d", strings.ToUpper(p.Name), p.Port, p.NodePort))
		s.OK(c, nodePortMappingFor(svc, p, s.nodePortEntryIP()))
	}
	for i := range existing.Items {
		svc := &existing.Items[i]
		if port, ok := ownedNodePort(svc, owner); ok && port.Port == req.TargetPort && port.Protocol == transport {
			reply(svc, port)
			return
		}
	}
	ownership, err := s.readWorkloadServiceOwnership(ctx, w.Namespace, owner.UID)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if ownership.shared(labels.SelectorFromSet(selector)) {
		Fail(c, http.StatusConflict, "此应用的标签选择器也匹配其他工作负载或 Pod，无法单独暴露")
		return
	}
	name := "ops-nodeport-" + gatewayHash([]any{owner.UID, req.TargetPort, transport})[:24]
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: w.Namespace,
			Labels:          map[string]string{appNodePortLabel: "true", "app.kubernetes.io/managed-by": "k3s-ops"},
			OwnerReferences: []metav1.OwnerReference{owner},
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeNodePort, Selector: selector,
			Ports: []corev1.ServicePort{{Name: req.Protocol, Protocol: transport, Port: req.TargetPort, TargetPort: intstr.FromInt32(req.TargetPort)}},
		},
	}
	created, err := services.Create(ctx, svc, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		if found, getErr := services.Get(ctx, name, metav1.GetOptions{}); getErr == nil {
			if p, ok := ownedNodePort(found, owner); ok && p.Port == req.TargetPort && p.Protocol == transport {
				reply(found, p)
				return
			}
		}
		Fail(c, http.StatusConflict, "映射 Service 名称已被占用，请核对集群资源")
		return
	}
	if err != nil {
		if apierrors.IsInvalid(err) || apierrors.IsForbidden(err) {
			Fail(c, http.StatusConflict, "集群拒绝创建 NodePort，请检查命名空间权限、配额和可用端口")
			return
		}
		Fail(c, http.StatusServiceUnavailable, "暂时无法确认创建结果，请刷新端口映射")
		return
	}
	if p, ok := ownedNodePort(created, owner); ok {
		reply(created, p)
		return
	}
	Fail(c, http.StatusServiceUnavailable, "集群尚未返回有效的 NodePort，请刷新端口映射")
}

func (s *Server) handleNodePortDelete(c *gin.Context) {
	name, uid := c.Param("service"), types.UID(c.Query("uid"))
	if uid == "" || len(validation.IsDNS1035Label(name)) > 0 {
		Fail(c, http.StatusBadRequest, "请提供映射的 Service 名称和 UID")
		return
	}
	applicationManagement.Lock()
	defer applicationManagement.Unlock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	w, err := s.nodePortWorkload(ctx, c)
	if err == nil {
		err = s.nodePortWriteBlock(w)
	}
	if err != nil {
		gatewayFail(c, err)
		return
	}
	services := s.clientset.CoreV1().Services(w.Namespace)
	svc, err := services.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		s.OK(c, gin.H{"removed": true})
		return
	}
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "无法核对端口映射")
		return
	}
	p, ok := ownedNodePort(svc, nodePortOwner(w.Kind, w.Name, types.UID(w.UID)))
	if !ok || svc.UID != uid {
		Fail(c, http.StatusConflict, "映射已更换或不属于当前应用，请刷新列表")
		return
	}
	ingresses, err := s.clientset.NetworkingV1().Ingresses(w.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		Fail(c, http.StatusServiceUnavailable, "无法核对网关路由依赖")
		return
	}
	for i := range ingresses.Items {
		for _, backend := range ingressBackends(&ingresses.Items[i]) {
			if backend == name {
				Fail(c, http.StatusConflict, "网关路由 %s 正在使用此映射，请先调整路由", ingresses.Items[i].Name)
				return
			}
		}
	}
	err = services.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &svc.ResourceVersion}})
	if err != nil && !apierrors.IsNotFound(err) {
		if apierrors.IsConflict(err) {
			Fail(c, http.StatusConflict, "映射已更换，请刷新后重试")
		} else {
			Fail(c, http.StatusServiceUnavailable, "暂时无法确认关闭结果，请刷新端口映射")
		}
		return
	}
	c.Set("auditSummary", fmt.Sprintf("%s %d → NodePort %d", strings.ToUpper(p.Name), p.Port, p.NodePort))
	s.OK(c, gin.H{"removed": true})
}
