package appdeploy

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type Endpoint struct {
	Kind    string `json:"kind"`
	Address string `json:"address"`
	Note    string `json:"note"`
	Pending bool   `json:"pending,omitempty"`
}

// Network contains only public resource coordinates, never container settings or secrets.
type Network struct {
	Service   string `json:"service"`
	Port      int32  `json:"port"`
	NodePort  bool   `json:"nodePort"`
	Ingress   bool   `json:"ingress"`
	Host      string `json:"host,omitempty"`
	Path      string `json:"path,omitempty"`
	Class     string `json:"class,omitempty"`
	TLSSecret string `json:"tlsSecret,omitempty"`
	Headless  bool   `json:"headless"`
	ManagedID string `json:"managedId"`
}

type NetworkResource struct {
	Kind, Name string
	JSON       []byte
}

func HasNodePort(s Spec) bool { return s.Exposure == "nodeport" || s.Exposure == "both" }
func HasIngress(s Spec) bool  { return s.Exposure == "ingress" || s.Exposure == "both" }
func External(s Spec) bool    { return HasNodePort(s) || HasIngress(s) }
func IngressHost(s Spec) string {
	if s.IngressHost != "" {
		return s.IngressHost
	}
	return s.Name + "." + s.Namespace + ".local"
}
func IngressPath(s Spec) string {
	if s.IngressPath != "" {
		return s.IngressPath
	}
	return "/"
}
func AccessService(s Spec) string {
	if s.Kind == "statefulset" && External(s) {
		return s.Name + "-access"
	}
	return s.Name
}
func NetworkPlan(s Spec) Network {
	n := Network{Port: s.Port, NodePort: HasNodePort(s), Ingress: HasIngress(s), Headless: s.Kind == "statefulset", ManagedID: managedID(s)}
	if s.Service || n.Headless {
		n.Service = AccessService(s)
	}
	if n.Ingress {
		n.Host = IngressHost(s)
		n.Path = IngressPath(s)
		n.Class = s.IngressClass
		n.TLSSecret = s.TLSSecret
	}
	return n
}
func validateExposure(s Spec) error {
	switch s.Exposure {
	case "", "internal", "nodeport", "ingress", "both":
	default:
		return fmt.Errorf("访问方式无效")
	}
	if External(s) && (!s.Service || s.Port < 1) {
		return fmt.Errorf("对外访问需要创建 Service 并指定容器端口")
	}
	if HasIngress(s) {
		if len(validation.IsDNS1123Subdomain(IngressHost(s))) > 0 || !strings.Contains(IngressHost(s), ".") || net.ParseIP(IngressHost(s)) != nil {
			return fmt.Errorf("Ingress 域名无效，请填写不含协议、端口和路径的完整域名")
		}
		if len(validation.IsDNS1123Subdomain(s.IngressClass)) > 0 {
			return fmt.Errorf("请选择可用的 Ingress 控制器")
		}
		p := IngressPath(s)
		u, err := url.ParseRequestURI(p)
		if err != nil || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || len(p) > 200 || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(p, "?#\\\r\n\t ") {
			return fmt.Errorf("Ingress 路径需以 / 开头，不含查询参数、空格或片段，最多 200 字符")
		}
		if s.TLSSecret != "" && len(validation.IsDNS1123Subdomain(s.TLSSecret)) > 0 {
			return fmt.Errorf("TLS Secret 名称无效")
		}
	} else if s.IngressHost != "" || s.IngressPath != "" || s.IngressClass != "" || s.TLSSecret != "" {
		return fmt.Errorf("当前访问方式不使用 Ingress，请清除域名与证书设置")
	}
	return nil
}

func NetworkResources(s Spec) []NetworkResource {
	items := []NetworkResource{}
	if !s.Service && s.Kind != "statefulset" {
		return items
	}
	tags := map[string]string{"app.kubernetes.io/name": s.Name, "app.kubernetes.io/managed-by": "k3s-ops", "k3s-ops.io/business": s.Business, "k3s-ops.io/deployment-id": managedID(s)}
	if s.ApplicationType != "" {
		tags[ApplicationTypeLabel] = s.ApplicationType
	}
	selector := map[string]string{"k3s-ops.io/deployment-id": managedID(s)}
	add := func(kind, name string, v any) {
		b, _ := json.Marshal(v)
		items = append(items, NetworkResource{kind, name, b})
	}
	svc := func(name string, headless, nodePort bool) {
		v := &corev1.Service{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}, ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: s.Namespace, Labels: tags}, Spec: corev1.ServiceSpec{Selector: selector, Ports: []corev1.ServicePort{{Name: "http", Port: s.Port, TargetPort: intPort(s.Port)}}}}
		if headless {
			v.Spec.ClusterIP = corev1.ClusterIPNone
		}
		if nodePort {
			v.Spec.Type = corev1.ServiceTypeNodePort
		} // Allocation belongs to the API server; never guess or reserve a port in the UI.
		add("service", name, v)
	}
	svc(s.Name, s.Kind == "statefulset", s.Kind != "statefulset" && HasNodePort(s))
	if s.Kind == "statefulset" && External(s) {
		svc(AccessService(s), false, HasNodePort(s))
	}
	if HasIngress(s) {
		pathType := netv1.PathTypePrefix
		v := &netv1.Ingress{TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"}, ObjectMeta: metav1.ObjectMeta{Name: s.Name, Namespace: s.Namespace, Labels: tags}, Spec: netv1.IngressSpec{IngressClassName: &s.IngressClass, Rules: []netv1.IngressRule{{Host: IngressHost(s), IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Path: IngressPath(s), PathType: &pathType, Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: AccessService(s), Port: netv1.ServiceBackendPort{Number: s.Port}}}}}}}}}}}
		if s.TLSSecret != "" {
			v.Spec.TLS = []netv1.IngressTLS{{Hosts: []string{IngressHost(s)}, SecretName: s.TLSSecret}}
		}
		add("ingress", s.Name, v)
	}
	return items
}

func IngressURL(host, path string, tls bool) string {
	scheme := "http"
	if tls {
		scheme = "https"
	}
	return (&url.URL{Scheme: scheme, Host: host, Path: path}).String()
}
func PreviewEndpoints(s Spec) []Endpoint {
	result := []Endpoint{}
	n := NetworkPlan(s)
	if n.Service == "" {
		return result
	}
	result = append(result, Endpoint{Kind: "internal", Address: fmt.Sprintf("%s.%s.svc.cluster.local:%d", n.Service, s.Namespace, n.Port), Note: "集群内访问；所有就绪副本共用此入口"})
	if n.NodePort {
		result = append(result, Endpoint{Kind: "nodeport", Address: "节点 IP : 自动分配端口", Note: "部署后读取集群实际分配的端口，展示完整地址", Pending: true})
	}
	if n.Ingress {
		result = append(result, Endpoint{Kind: "ingress", Address: IngressURL(n.Host, n.Path, n.TLSSecret != ""), Note: "域名需通过 DNS 或 hosts 解析到 Ingress 控制器；路径原样转发"})
	}
	return result
}
