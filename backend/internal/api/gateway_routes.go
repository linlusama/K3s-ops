package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/jobstore"
	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"
)

const gatewayManager = "gateway-console"
const gatewayOwnerLabel = "k3s-ops.io/route-manager"

var gatewayChanges sync.Mutex // Serialize conflict checks and writes from this console.
var gatewayRequestID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{15,99}$`)

type gatewayPath struct {
	Path     string `json:"path"`
	PathType string `json:"pathType"`
	Service  string `json:"service"`
	Port     string `json:"port"`
}
type gatewaySpec struct {
	Name      string        `json:"name"`
	Business  string        `json:"business"`
	Class     string        `json:"class"`
	Host      string        `json:"host"`
	TLSSecret string        `json:"tlsSecret"`
	Paths     []gatewayPath `json:"paths"`
	UID       string        `json:"uid"`
	Version   string        `json:"version"`
	Reason    string        `json:"reason"`
}
type gatewayRequest struct {
	Action string      `json:"action"`
	Spec   gatewaySpec `json:"spec"`
}
type gatewayPlan struct {
	Fingerprint string         `json:"fingerprint"`
	Manifest    string         `json:"manifest"`
	Before      string         `json:"before"`
	Warnings    []string       `json:"warnings"`
	Request     gatewayRequest `json:"request"`
	JenkinsJob  string         `json:"jenkinsJob,omitempty"`
	desired     *netv1.Ingress
	previous    *netv1.Ingress
	pipeline    *gatewayPipelineChange
}
type gatewayService struct {
	Name     string   `json:"name"`
	Business string   `json:"business"`
	Ports    []string `json:"ports"`
	Ready    int      `json:"ready"`
	Total    int      `json:"total"`
}
type gatewayRow struct {
	Name           string        `json:"name"`
	Business       string        `json:"business"`
	Class          string        `json:"class"`
	Hosts          []string      `json:"hosts"`
	Rules          []ingressRule `json:"rules"`
	TLS            bool          `json:"tls"`
	Addresses      []string      `json:"addresses"`
	Editable       bool          `json:"editable"`
	Deletable      bool          `json:"deletable"`
	ReadOnlyReason string        `json:"readOnlyReason,omitempty"`
	JenkinsJob     string        `json:"jenkinsJob,omitempty"`
	Source         string        `json:"source"`
	Spec           gatewaySpec   `json:"spec"`
}
type gatewayOptions struct {
	Routes      []gatewayRow     `json:"routes"`
	Services    []gatewayService `json:"services"`
	Classes     []string         `json:"classes"`
	TLSSecrets  []string         `json:"tlsSecrets"`
	Frozen      bool             `json:"frozen"`
	Writable    bool             `json:"writable"`
	WriteReason string           `json:"writeReason"`
}
type gatewayError struct {
	status  int
	message string
}

func (e *gatewayError) Error() string             { return e.message }
func gatewayErr(status int, message string) error { return &gatewayError{status, message} }
func gatewayFail(c *gin.Context, err error) {
	status := 503
	if e, ok := err.(*gatewayError); ok {
		status = e.status
	}
	Fail(c, status, "%s", err)
}
func gatewayHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (s *Server) gatewayBusiness(ns string, svc *corev1.Service) string {
	group := ""
	for _, owner := range s.serviceWorkloads(ns, svc.Spec.Selector) {
		kind, name := splitTarget(owner)
		b := s.business(ns, kind, name)
		if group != "" && group != b {
			return "unassigned"
		}
		group = b
	}
	if group == "" {
		return "unassigned"
	}
	return group
}
func gatewayEditable(i *netv1.Ingress) bool {
	return gatewayShapeReason(i) == ""
}
func (s *Server) handleGatewayRoutes(c *gin.Context) {
	view := s.forRequest(c)
	ns := c.Param("ns")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	services, err := s.clientset.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		gatewayFail(c, gatewayErr(503, "无法读取命名空间内的 Service"))
		return
	}
	ings, err := s.clientset.NetworkingV1().Ingresses(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		gatewayFail(c, gatewayErr(503, "无法读取 Ingress"))
		return
	}
	classes, err := s.clientset.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		gatewayFail(c, gatewayErr(503, "无法读取 Ingress 控制器"))
		return
	}
	out := gatewayOptions{Routes: []gatewayRow{}, Services: []gatewayService{}, Classes: []string{}, TLSSecrets: []string{}, Frozen: s.reg.NamespaceFrozen(ns)}
	env, registered := s.reg.EnvironmentByID(s.reg.ResolveNamespace(ns))
	if !registered || string(env.Kind) == "system" {
		out.WriteReason = "仅业务环境支持在这里管理入口"
	} else if out.Frozen {
		out.WriteReason = "当前环境已冻结"
	} else if s.auth.Can(actor(c), "ingress.write") {
		out.Writable = true
		for _, verb := range []string{"create", "update", "delete"} {
			review, e := s.clientset.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authv1.ResourceAttributes{Namespace: ns, Group: "networking.k8s.io", Resource: "ingresses", Verb: verb}}}, metav1.CreateOptions{})
			if e != nil || !review.Status.Allowed {
				out.Writable = false
				out.WriteReason = "平台尚未获得此命名空间的 Ingress 管理权限"
				break
			}
		}
	}
	serviceGroups := map[string]string{}
	for _, v := range services.Items {
		if view.scope != nil && !view.scope.allowed("service", ns, v.Name) {
			continue
		}
		group := s.gatewayBusiness(ns, &v)
		serviceGroups[v.Name] = group
		if v.Spec.Type == corev1.ServiceTypeExternalName || v.Spec.ClusterIP == corev1.ClusterIPNone || len(v.Spec.Selector) == 0 {
			continue
		}
		ports := []string{}
		for _, p := range v.Spec.Ports {
			if p.Protocol == "" || p.Protocol == corev1.ProtocolTCP {
				ports = append(ports, strconv.Itoa(int(p.Port)))
				if p.Name != "" {
					ports = append(ports, p.Name)
				}
			}
		}
		if len(ports) == 0 {
			continue
		}
		ready, total := endpointHealth(s.cache.PodsIn(ns), &v)
		out.Services = append(out.Services, gatewayService{v.Name, group, ports, ready, total})
	}
	for _, v := range ings.Items {
		if view.scope != nil && !view.scope.allowed("ingress", ns, v.Name) {
			// Live reads can precede the informer. Every existing backend must
			// already be an authorized Service; a known console route may also
			// remain visible after its backend was deleted.
			knownConsole := gatewayDeletable(&v) && view.scope.grant.Allows(v.Namespace, v.Labels["k3s-ops.io/business"])
			visible := v.Spec.DefaultBackend == nil
			count := 0
			for _, r := range v.Spec.Rules {
				if r.HTTP != nil {
					for _, p := range r.HTTP.Paths {
						if p.Backend.Service != nil {
							count++
							if _, exists := serviceGroups[p.Backend.Service.Name]; !exists {
								if !knownConsole {
									visible = false
									continue
								}
								if _, e := s.clientset.CoreV1().Services(ns).Get(ctx, p.Backend.Service.Name, metav1.GetOptions{}); !apierrors.IsNotFound(e) {
									visible = false
								}
							}
						} else {
							visible = false
						}
					}
				}
			}
			if !visible || count == 0 {
				continue
			}
		}
		row := gatewayRow{Name: v.Name, Hosts: []string{}, Rules: []ingressRule{}, Addresses: []string{}, TLS: len(v.Spec.TLS) > 0, Editable: gatewayEditable(&v), Deletable: gatewayDeletable(&v), ReadOnlyReason: gatewayShapeReason(&v), Source: "外部脚本 / 手工配置"}
		if v.Spec.IngressClassName != nil {
			row.Class = *v.Spec.IngressClassName
		} else {
			row.Class = v.Annotations["kubernetes.io/ingress.class"]
		}
		if v.Labels[gatewayOwnerLabel] == gatewayManager {
			row.Source = "网关路由页面"
		}
		if v.Labels["k3s-ops.io/deployment-id"] != "" {
			row.Source = "应用发布流水线"
		}
		row.Spec = gatewaySpec{Name: v.Name, Class: row.Class, UID: string(v.UID), Version: v.ResourceVersion, Paths: []gatewayPath{}}
		groups := map[string]bool{}
		for _, r := range v.Spec.Rules {
			row.Hosts = append(row.Hosts, r.Host)
			if row.Spec.Host == "" {
				row.Spec.Host = r.Host
			}
			if r.HTTP == nil {
				continue
			}
			for _, p := range r.HTTP.Paths {
				if p.Backend.Service == nil {
					continue
				}
				port := p.Backend.Service.Port.Name
				if port == "" {
					port = strconv.Itoa(int(p.Backend.Service.Port.Number))
				}
				pt := "ImplementationSpecific"
				if p.PathType != nil {
					pt = string(*p.PathType)
				}
				row.Rules = append(row.Rules, ingressRule{r.Host, p.Path, p.Backend.Service.Name, port})
				row.Spec.Paths = append(row.Spec.Paths, gatewayPath{p.Path, pt, p.Backend.Service.Name, port})
				if b := serviceGroups[p.Backend.Service.Name]; b != "" {
					groups[b] = true
				}
			}
		}
		row.Business = "unassigned"
		if len(groups) == 1 {
			for g := range groups {
				row.Business = g
			}
		}
		if len(groups) == 0 && row.Editable && v.Labels["k3s-ops.io/business"] != "" {
			row.Business = v.Labels["k3s-ops.io/business"]
		}
		row.Spec.Business = row.Business
		if row.Editable && row.Business == "unassigned" {
			row.Editable = false
			row.Deletable = false
			row.ReadOnlyReason = "后端服务尚未明确业务归属，请先在服务台账中登记"
		}
		if row.Editable && v.Labels["k3s-ops.io/business"] != "" && v.Labels["k3s-ops.io/business"] != row.Business {
			row.Editable = false
			row.Deletable = false
			row.ReadOnlyReason = "路由标记与后端业务归属不一致，请先核对台账与标签"
		}
		if row.Editable && v.Labels["k3s-ops.io/deployment-id"] != "" {
			_, job, err := s.gatewayPipelineTarget(ns, row.Business, &v)
			if err != nil {
				row.Editable = false
				row.ReadOnlyReason = err.Error()
			} else {
				row.JenkinsJob = job
				if !s.auth.Can(actor(c), "jenkins.read") || !s.auth.Can(actor(c), "jenkins.trigger") {
					row.Editable = false
					row.ReadOnlyReason = "编辑应用入口需要 Jenkins 查看与发布权限，以同步发布配置"
				}
			}
		}
		if len(v.Spec.TLS) == 1 {
			row.Spec.TLSSecret = v.Spec.TLS[0].SecretName
		}
		for _, a := range v.Status.LoadBalancer.Ingress {
			if a.IP != "" {
				row.Addresses = append(row.Addresses, a.IP)
			} else if a.Hostname != "" {
				row.Addresses = append(row.Addresses, a.Hostname)
			}
		}
		out.Routes = append(out.Routes, row)
	}
	for _, v := range classes.Items {
		out.Classes = append(out.Classes, v.Name)
	}
	secrets, err := s.clientset.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		gatewayFail(c, gatewayErr(503, "无法读取 TLS 证书名称"))
		return
	}
	for _, v := range secrets.Items {
		if v.Type == corev1.SecretTypeTLS && (view.scope == nil || view.scope.allowed("secret", ns, v.Name)) {
			out.TLSSecrets = append(out.TLSSecrets, v.Name)
		}
	}
	sort.Strings(out.Classes)
	sort.Strings(out.TLSSecrets)
	sort.Slice(out.Routes, func(i, j int) bool { return out.Routes[i].Name < out.Routes[j].Name })
	sort.Slice(out.Services, func(i, j int) bool { return out.Services[i].Name < out.Services[j].Name })
	s.OK(c, out)
}

// A live Service must still select authorized live workloads when the plan is executed.
func (s *Server) gatewayServiceIdentity(ctx context.Context, ns string, svc *corev1.Service, business string) error {
	selector := labels.SelectorFromSet(svc.Spec.Selector)
	deployments, err := s.clientset.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对后端工作负载归属")
	}
	statefulsets, err := s.clientset.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对后端工作负载归属")
	}
	daemonsets, err := s.clientset.AppsV1().DaemonSets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return gatewayErr(503, "无法核对后端工作负载归属")
	}
	matched := 0
	check := func(kind, name string, podLabels map[string]string) bool {
		if !selector.Matches(labels.Set(podLabels)) {
			return true
		}
		matched++
		return s.business(ns, kind, name) == business
	}
	for _, v := range deployments.Items {
		if !check("deployment", v.Name, v.Spec.Template.Labels) {
			return gatewayErr(403, "后端 Service 包含其他业务的工作负载")
		}
	}
	for _, v := range statefulsets.Items {
		if !check("statefulset", v.Name, v.Spec.Template.Labels) {
			return gatewayErr(403, "后端 Service 包含其他业务的工作负载")
		}
	}
	for _, v := range daemonsets.Items {
		if !check("daemonset", v.Name, v.Spec.Template.Labels) {
			return gatewayErr(403, "后端 Service 包含其他业务的工作负载")
		}
	}
	if matched == 0 {
		return gatewayErr(409, "Service 未关联业务工作负载，请先核对选择器与服务台账")
	}
	return nil
}

func (s *Server) planGatewayRoute(ctx context.Context, c *gin.Context, ns string, req gatewayRequest) (*gatewayPlan, error) {
	view := s.forRequest(c)
	grant := s.accessScope(c)
	spec := req.Spec
	if !grant.Allows(ns, spec.Business) {
		return nil, gatewayErr(403, "业务或命名空间不在授权范围内")
	}
	if req.Action != "create" && req.Action != "update" && req.Action != "delete" {
		return nil, gatewayErr(400, "无效的路由操作")
	}
	if len(validation.IsDNS1123Subdomain(spec.Name)) > 0 || strings.TrimSpace(spec.Reason) == "" || len(spec.Reason) > 500 {
		return nil, gatewayErr(400, "路由名称须为合法资源名，并填写变更原因（最多 500 字节）")
	}
	if s.reg.NamespaceFrozen(ns) {
		return nil, gatewayErr(409, "该环境已冻结，无法修改路由")
	}
	env, ok := s.reg.EnvironmentByID(s.reg.ResolveNamespace(ns))
	if !ok || string(env.Kind) == "system" {
		return nil, gatewayErr(409, "仅支持已登记的业务环境")
	}
	namespace, err := s.clientset.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil || namespace.DeletionTimestamp != nil {
		return nil, gatewayErr(409, "命名空间不可用")
	}
	old, err := s.clientset.NetworkingV1().Ingresses(ns).Get(ctx, spec.Name, metav1.GetOptions{})
	if req.Action == "create" {
		if err == nil {
			return nil, gatewayErr(409, "同名 Ingress 已存在")
		}
		if !apierrors.IsNotFound(err) {
			return nil, gatewayErr(503, "无法核对当前 Ingress")
		}
		old = nil
		if spec.UID != "" || spec.Version != "" {
			return nil, gatewayErr(400, "新建路由不能带有历史版本")
		}
	} else {
		if err != nil {
			return nil, gatewayErr(409, "Ingress 已不存在或不可读取，请刷新")
		}
		if err := s.authorizeExistingGateway(ctx, c, ns, req, old); err != nil {
			return nil, err
		}
		if string(old.UID) != spec.UID || old.ResourceVersion != spec.Version {
			return nil, gatewayErr(409, "路由已被其他操作修改，请关闭编辑窗口并刷新后重试")
		}
	}
	plan := &gatewayPlan{Request: req, Warnings: []string{}, previous: old}
	dependencies := map[string]string{"namespace": string(namespace.UID)}
	if old != nil {
		dependencies["ingress"] = string(old.UID) + "/" + old.ResourceVersion
		plan.Before = gatewayManifest(old)
	}
	if req.Action == "delete" {
		plan.Manifest = "删除 Ingress " + ns + "/" + spec.Name
		plan.Warnings = append(plan.Warnings, "删除后，这条 Ingress 的外部访问入口将移除；Service 与 Pod 保留。")
	} else {
		if spec.Host != strings.ToLower(spec.Host) || net.ParseIP(spec.Host) != nil || len(validation.IsDNS1123Subdomain(spec.Host)) > 0 || !strings.Contains(spec.Host, ".") {
			return nil, gatewayErr(400, "填写不带协议、端口或路径的完整小写域名，例如 api.dev.example.com")
		}
		class, err := s.clientset.NetworkingV1().IngressClasses().Get(ctx, spec.Class, metav1.GetOptions{})
		if err != nil {
			return nil, gatewayErr(409, "所选 Ingress 控制器不可用")
		}
		dependencies["class"] = string(class.UID) + "/" + class.ResourceVersion
		if len(spec.Paths) == 0 || len(spec.Paths) > 20 {
			return nil, gatewayErr(400, "至少配置一条路径，最多 20 条")
		}
		paths := []netv1.HTTPIngressPath{}
		for k, p := range spec.Paths {
			if !strings.HasPrefix(p.Path, "/") || strings.ContainsAny(p.Path, "?# \\\t\r\n") || strings.Contains(p.Path, "//") || strings.Contains(p.Path, "/../") || len(p.Path) > 500 || (p.PathType != "Prefix" && p.PathType != "Exact") {
				return nil, gatewayErr(400, "路径必须以 / 开头，匹配方式为前缀或精确，且不能包含查询串或空白")
			}
			for j := 0; j < k; j++ {
				if ingressPathsOverlap(p.Path, spec.Paths[j].Path) {
					return nil, gatewayErr(409, "同一域名内的路径不能重复或互相覆盖，请合并到网关统一处理")
				}
			}
			if view.scope != nil && !view.scope.allowed("service", ns, p.Service) {
				return nil, gatewayErr(403, "后端 Service 不在授权范围内")
			}
			svc, err := s.clientset.CoreV1().Services(ns).Get(ctx, p.Service, metav1.GetOptions{})
			if err != nil {
				return nil, gatewayErr(409, "后端 Service 不存在或不可读取")
			}
			if svc.Spec.Type == corev1.ServiceTypeExternalName || svc.Spec.ClusterIP == corev1.ClusterIPNone || len(svc.Spec.Selector) == 0 {
				return nil, gatewayErr(400, "请选择关联业务 Pod 的普通 Service")
			}
			if err = s.gatewayServiceIdentity(ctx, ns, svc, spec.Business); err != nil {
				return nil, err
			}
			dependencies["service/"+p.Service] = string(svc.UID) + "/" + svc.ResourceVersion + "/" + gatewayHash(svc.Spec)
			backend := netv1.ServiceBackendPort{}
			found := false
			for _, v := range svc.Spec.Ports {
				if v.Protocol != "" && v.Protocol != corev1.ProtocolTCP {
					continue
				}
				if p.Port == strconv.Itoa(int(v.Port)) {
					backend.Number = v.Port
					found = true
				} else if p.Port == v.Name && v.Name != "" {
					backend.Name = v.Name
					found = true
				}
			}
			if !found {
				return nil, gatewayErr(400, "所选端口不属于该 Service 的 TCP 服务端口")
			}
			pt := netv1.PathType(p.PathType)
			paths = append(paths, netv1.HTTPIngressPath{Path: p.Path, PathType: &pt, Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: p.Service, Port: backend}}})
			ready, _ := endpointHealth(s.cache.PodsIn(ns), svc)
			if ready == 0 {
				plan.Warnings = append(plan.Warnings, "Service "+p.Service+" 当前没有就绪 Pod，规则保存后仍需排查后端健康状态。")
			}
		}
		all, err := s.clientset.NetworkingV1().Ingresses("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, gatewayErr(503, "无法核对全群路由冲突")
		}
		for _, v := range all.Items {
			if v.Namespace == ns && v.Name == spec.Name {
				continue
			}
			otherClass := v.Annotations["kubernetes.io/ingress.class"]
			if v.Spec.IngressClassName != nil {
				otherClass = *v.Spec.IngressClassName
			}
			if otherClass != "" && otherClass != spec.Class {
				continue
			}
			for _, r := range v.Spec.Rules {
				if r.HTTP == nil || !(ingressHostsOverlap(spec.Host, r.Host) || ingressHostsOverlap(r.Host, spec.Host)) {
					continue
				}
				for _, p := range r.HTTP.Paths {
					for _, want := range spec.Paths {
						if ingressPathsOverlap(want.Path, p.Path) {
							return nil, gatewayErr(409, "域名与路径已被现有规则占用，请更换，避免影响已有业务")
						}
					}
				}
			}
		}
		desired := &netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: ns, Labels: map[string]string{}}}
		if old != nil {
			desired = old.DeepCopy()
		}
		if desired.Labels == nil {
			desired.Labels = map[string]string{}
		}
		desired.Labels[gatewayOwnerLabel] = gatewayManager
		desired.Labels["k3s-ops.io/business"] = spec.Business
		if desired.Annotations["kubernetes.io/ingress.class"] != "" {
			desired.Annotations["kubernetes.io/ingress.class"] = spec.Class
		}
		desired.Spec = netv1.IngressSpec{IngressClassName: &spec.Class, Rules: []netv1.IngressRule{{Host: spec.Host, IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: paths}}}}}
		if spec.TLSSecret != "" {
			if view.scope != nil && !view.scope.allowed("secret", ns, spec.TLSSecret) {
				return nil, gatewayErr(403, "TLS Secret 不在业务授权范围内，请联系管理员绑定证书")
			}
			sec, err := s.clientset.CoreV1().Secrets(ns).Get(ctx, spec.TLSSecret, metav1.GetOptions{})
			if err != nil || sec.Type != corev1.SecretTypeTLS {
				return nil, gatewayErr(409, "同命名空间 TLS Secret 不可用")
			}
			pair, err := tls.X509KeyPair(sec.Data["tls.crt"], sec.Data["tls.key"])
			if err != nil || len(pair.Certificate) == 0 {
				return nil, gatewayErr(409, "TLS 证书与私钥不匹配")
			}
			cert, err := x509.ParseCertificate(pair.Certificate[0])
			if err != nil || cert.VerifyHostname(spec.Host) != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
				return nil, gatewayErr(409, "TLS 证书不覆盖所选域名或已过期")
			}
			dependencies["tls"] = string(sec.UID) + "/" + sec.ResourceVersion + "/" + gatewayHash(sec.Data)
			desired.Spec.TLS = []netv1.IngressTLS{{Hosts: []string{spec.Host}, SecretName: spec.TLSSecret}}
		}
		plan.desired = desired
		plan.Manifest = gatewayManifest(desired)
		plan.Warnings = append(plan.Warnings, "路径原样转发，不自动去掉路径前缀；网关负责内部路由。", "保存只核对 Kubernetes 规则；域名 DNS / hosts、控制器监听端口和外部连通性需另行确认。")
	}
	if err := s.planGatewayPipeline(c, ns, plan, dependencies); err != nil {
		return nil, err
	}
	plan.Fingerprint = gatewayHash(struct {
		Request      gatewayRequest
		Dependencies map[string]string
	}{req, dependencies})
	return plan, nil
}
func gatewayManifest(v *netv1.Ingress) string {
	annotations := map[string]string{}
	for key, value := range v.Annotations {
		if key != "kubectl.kubernetes.io/last-applied-configuration" {
			annotations[key] = value
		}
	}
	obj := map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": map[string]any{"name": v.Name, "namespace": v.Namespace, "labels": v.Labels, "annotations": annotations}, "spec": v.Spec}
	b, _ := yaml.Marshal(obj)
	return string(b)
}
func (s *Server) gatewayDryRun(ctx context.Context, ns string, p *gatewayPlan) error {
	api := s.clientset.NetworkingV1().Ingresses(ns)
	var err error
	switch p.Request.Action {
	case "create":
		_, err = api.Create(ctx, p.desired, metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
	case "update":
		_, err = api.Update(ctx, p.desired, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})
	case "delete":
		uid, rv := p.previous.UID, p.previous.ResourceVersion
		err = api.Delete(ctx, p.previous.Name, metav1.DeleteOptions{DryRun: []string{metav1.DryRunAll}, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	}
	if err != nil {
		return gatewayErr(409, "Kubernetes 预检未通过，请核对路由格式、资源版本与平台 Ingress 写入权限")
	}
	return nil
}
func (s *Server) handleGatewayRoutePlan(c *gin.Context) {
	var req gatewayRequest
	if c.ShouldBindJSON(&req) != nil {
		Fail(c, 400, "路由参数格式无效")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	p, err := s.planGatewayRoute(ctx, c, c.Param("ns"), req)
	if err == nil {
		err = s.gatewayDryRun(ctx, c.Param("ns"), p)
	}
	if err != nil {
		gatewayFail(c, err)
		return
	}
	s.OK(c, p)
}
func (s *Server) handleGatewayRouteChange(c *gin.Context) {
	var req struct {
		gatewayRequest
		Fingerprint string `json:"fingerprint"`
		RequestID   string `json:"requestId"`
	}
	if c.ShouldBindJSON(&req) != nil || !gatewayRequestID.MatchString(req.RequestID) || req.Fingerprint == "" {
		Fail(c, 400, "需要预览指纹与有效请求标识")
		return
	}
	gatewayChanges.Lock()
	defer gatewayChanges.Unlock()
	if s.deployment != nil {
		s.deployment.mu.Lock()
		defer s.deployment.mu.Unlock()
	}
	id := "ingress-" + req.RequestID
	if j, ok := s.jobs.Get(id); ok {
		if j.Actor != actor(c) || j.Namespace != c.Param("ns") || j.Params["fingerprint"] != req.Fingerprint || j.Params["requestHash"] != gatewayHash(req.gatewayRequest) || !s.forRequest(c).allowedTask(j) {
			Fail(c, 409, "该请求标识已用于另一项变更")
			return
		}
		s.OK(c, gin.H{"jobId": id})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := s.planGatewayRoute(ctx, c, c.Param("ns"), req.gatewayRequest)
	if err != nil {
		gatewayFail(c, err)
		return
	}
	if p.Fingerprint != req.Fingerprint {
		Fail(c, 409, "资源或配置已变化，请重新预览后提交")
		return
	}
	if err = s.gatewayDryRun(ctx, c.Param("ns"), p); err != nil {
		gatewayFail(c, err)
		return
	}
	j := &jobstore.Job{ID: id, Type: "ingress-change", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: c.Param("ns"), Target: "ingress/" + req.Spec.Name, Reason: req.Spec.Reason, Params: map[string]any{"business": req.Spec.Business, "action": req.Action, "host": req.Spec.Host, "fingerprint": req.Fingerprint, "requestHash": gatewayHash(req.gatewayRequest)}, Stages: []jobstore.Stage{{Name: "apply"}, {Name: "verify"}}}
	if p.previous != nil {
		j.PrevSnapshot = map[string]any{"ingressSpec": p.previous.Spec}
	}
	if p.desired != nil {
		j.Params["desiredIngressSpec"] = p.desired.Spec
	}
	if p.pipeline != nil {
		j.Params["jenkinsJob"] = p.pipeline.job
		j.Stages = append([]jobstore.Stage{{Name: "同步发布配置"}}, j.Stages...)
	}
	if err = s.jobs.Create(j); err != nil {
		Fail(c, 500, "无法保存变更任务，尚未修改路由")
		return
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "ingress." + req.Action, Namespace: j.Namespace, Target: j.Target, JobID: id, Summary: req.Spec.Reason, Result: "accepted", SourceIP: audit.ClientIP(c.Request)})
	s.jobs.SetState(id, jobstore.StateExecuting, "")
	pipelineSnapshot := ""
	if p.pipeline != nil {
		s.jobs.StartStage(id, "同步发布配置")
		if err = s.backupGatewayPipeline(id, p.pipeline); err != nil {
			s.jobs.EndStage(id, "同步发布配置", false, jobstore.StateFailedExecute, "原发布配置备份失败，尚未修改任何资源")
			s.jobs.SetState(id, jobstore.StateFailedExecute, "原发布配置备份失败，尚未修改任何资源")
			s.OK(c, gin.H{"jobId": id})
			return
		}
		if err = s.jenkins.Idle(p.pipeline.job); err != nil {
			s.jobs.EndStage(id, "同步发布配置", false, jobstore.StateFailedPreflight, "Jenkins 有新的排队或构建任务，尚未修改发布配置与路由")
			s.jobs.SetState(id, jobstore.StateFailedPreflight, "Jenkins 有新的排队或构建任务，尚未修改发布配置与路由")
			s.OK(c, gin.H{"jobId": id})
			return
		}
		pipelineSnapshot, err = s.jenkins.UpdatePipelineConfigSnapshot(p.pipeline.job, p.pipeline.previous, p.pipeline.next)
		if err != nil {
			s.jobs.EndStage(id, "同步发布配置", false, jobstore.StateFailedExecute, "流水线同步未确认，未提交集群路由变更；请核对 Jenkins 配置与备份")
			s.jobs.SetState(id, jobstore.StatePartial, "流水线同步未确认，未提交集群路由变更："+err.Error())
			s.OK(c, gin.H{"jobId": id})
			return
		}
		s.jobs.EndStage(id, "同步发布配置", true, "", "已同步原 Jenkins 流水线，未触发构建")
	}
	s.jobs.StartStage(id, "apply")
	api := s.clientset.NetworkingV1().Ingresses(j.Namespace)
	if p.desired != nil {
		if p.desired.Annotations == nil {
			p.desired.Annotations = map[string]string{}
		}
		p.desired.Annotations["k3s-ops.io/route-change"] = id
	}
	switch req.Action {
	case "create":
		_, err = api.Create(ctx, p.desired, metav1.CreateOptions{})
	case "update":
		_, err = api.Update(ctx, p.desired, metav1.UpdateOptions{})
	case "delete":
		uid, rv := types.UID(req.Spec.UID), req.Spec.Version
		err = api.Delete(ctx, req.Spec.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
	}
	writeErr := err
	applyDetail := "已提交 Kubernetes 写入请求"
	if err != nil {
		applyDetail = "写入请求返回异常，正在读回核对结果"
	}
	s.jobs.EndStage(id, "apply", err == nil, jobstore.StateFailedExecute, applyDetail)
	s.jobs.SetState(id, jobstore.StateVerifying, "")
	s.jobs.StartStage(id, "verify")
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer verifyCancel()
	got, readErr := api.Get(verifyCtx, req.Spec.Name, metav1.GetOptions{})
	verified := req.Action == "delete" && apierrors.IsNotFound(readErr) || req.Action != "delete" && readErr == nil && got.Annotations["k3s-ops.io/route-change"] == id && gatewayHash(got.Spec) == gatewayHash(p.desired.Spec)
	result := "规则已保存并读回核对；域名解析与外部访问尚未检测"
	if req.Action == "delete" {
		result = "Ingress 已删除，Service 与 Pod 保留"
	}
	if verified {
		s.jobs.EndStage(id, "verify", true, "", "读回结果与变更一致")
		s.jobs.SetState(id, jobstore.StateSucceeded, result)
	} else {
		state := jobstore.StatePartial
		result = "变更结果未能确认，请刷新路由列表核对后再操作"
		if apierrors.IsConflict(writeErr) || apierrors.IsForbidden(writeErr) || apierrors.IsInvalid(writeErr) || apierrors.IsAlreadyExists(writeErr) {
			state = jobstore.StateFailedExecute
			result = "Kubernetes 拒绝变更，路由未更新，请刷新后重新预览"
			if p.pipeline != nil {
				restoreErr := s.jenkins.Idle(p.pipeline.job)
				if restoreErr == nil {
					restoreErr = s.jenkins.UpdatePipelineConfig(p.pipeline.job, pipelineSnapshot, p.pipeline.previous)
				}
				if restoreErr == nil {
					result += "；发布配置已回退到变更前"
				} else {
					state = jobstore.StatePartial
					result += "；发布配置无法安全自动回退，请核对 Jenkins 与私有备份"
				}
			}
		}
		if p.pipeline != nil && state == jobstore.StatePartial {
			result += "；流水线配置同步已提交，集群状态需核对"
		}
		s.jobs.EndStage(id, "verify", false, jobstore.StateFailedVerify, result)
		s.jobs.SetState(id, state, result)
	}
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "ingress.verify", Namespace: j.Namespace, Target: j.Target, JobID: id, Result: fmt.Sprintf("verified=%t", verified)})
	s.OK(c, gin.H{"jobId": id})
}
