package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

func (s *Server) validateDeploymentNetwork(ctx context.Context, spec appdeploy.Spec) (int, error) {
	if appdeploy.External(spec) && appdeploy.AccessService(spec) != spec.Name {
		_, err := s.clientset.CoreV1().Services(spec.Namespace).Get(ctx, appdeploy.AccessService(spec), metav1.GetOptions{})
		if err == nil {
			return 409, fmt.Errorf("同名访问 Service 已存在，请更换应用名称")
		}
		if !apierrors.IsNotFound(err) {
			return 503, fmt.Errorf("无法核对访问 Service")
		}
	}
	if !appdeploy.HasIngress(spec) {
		return 200, nil
	}
	if _, err := s.clientset.NetworkingV1().IngressClasses().Get(ctx, spec.IngressClass, metav1.GetOptions{}); err != nil {
		return 409, fmt.Errorf("选定的 Ingress 控制器不可用")
	}
	items, err := s.clientset.NetworkingV1().Ingresses("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return 503, fmt.Errorf("无法核对已有 Ingress 路由")
	}
	for _, ing := range items.Items {
		if ing.Namespace == spec.Namespace && ing.Name == spec.Name {
			return 409, fmt.Errorf("同名 Ingress 已存在，请更换应用名称")
		}
		for _, r := range ing.Spec.Rules {
			if r.HTTP == nil || !ingressHostsOverlap(appdeploy.IngressHost(spec), r.Host) {
				continue
			}
			for _, p := range r.HTTP.Paths {
				if ingressPathsOverlap(appdeploy.IngressPath(spec), p.Path) {
					return 409, fmt.Errorf("域名与路径已被现有路由使用，请更换，避免影响已有业务")
				}
			}
		}
	}
	return 200, nil
}
func ingressHostsOverlap(a, b string) bool {
	if a == b || b == "" {
		return true
	}
	if strings.HasPrefix(b, "*.") {
		tail := strings.TrimPrefix(b, "*.")
		return strings.HasSuffix(a, "."+tail) && strings.Count(a, ".") == strings.Count(tail, ".")+1
	}
	return false
}
func ingressPathsOverlap(a, b string) bool {
	a = strings.TrimRight(a, "/")
	b = strings.TrimRight(b, "/")
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// The workload can be ready while networking is missing. Verify both before reporting success.
func (s *Server) verifyApplicationNetwork(ctx context.Context, j *jobstore.Job) (bool, string) {
	raw, exists := j.Params["network"]
	if !exists {
		return true, ""
	} // Existing tasks retain their original verification contract.
	b, _ := json.Marshal(raw)
	var n appdeploy.Network
	if json.Unmarshal(b, &n) != nil {
		return false, "访问配置不可读"
	}
	if n.Service == "" {
		return true, ""
	}
	_, name := splitTarget(j.Target)
	endpoints := []appdeploy.Endpoint{{Kind: "internal", Address: fmt.Sprintf("%s.%s.svc.cluster.local:%d", n.Service, j.Namespace, n.Port), Note: "集群内访问；流量由 Service 分发到就绪副本"}}
	checkSvc := func(service string, headless, nodePort bool) (*corev1.Service, bool) {
		v, err := s.clientset.CoreV1().Services(j.Namespace).Get(ctx, service, metav1.GetOptions{})
		if err != nil || v.Labels["k3s-ops.io/deployment-id"] != n.ManagedID || len(v.Spec.Selector) != 1 || v.Spec.Selector["k3s-ops.io/deployment-id"] != n.ManagedID || len(v.Spec.Ports) != 1 {
			return nil, false
		}
		p := v.Spec.Ports[0]
		if p.Port != n.Port || p.TargetPort.IntVal != n.Port || headless != (v.Spec.ClusterIP == corev1.ClusterIPNone) || nodePort != (v.Spec.Type == corev1.ServiceTypeNodePort) || nodePort && p.NodePort == 0 {
			return nil, false
		}
		return v, true
	}
	if n.Headless {
		if _, ok := checkSvc(name, true, false); !ok {
			return false, "StatefulSet 无头 Service 尚未匹配"
		}
	}
	v, ok := checkSvc(n.Service, n.Headless && n.Service == name, n.NodePort)
	if !ok {
		return false, "访问 Service 尚未匹配预期配置"
	}
	if n.NodePort {
		entryIP := s.nodePortEntryIP()
		if entryIP == "" {
			return false, "尚未找到可用的 NodePort 节点地址"
		}
		endpoints = append(endpoints, appdeploy.Endpoint{Kind: "nodeport", Address: "http://" + net.JoinHostPort(entryIP, strconv.Itoa(int(v.Spec.Ports[0].NodePort))), Note: "节点 IP 与集群实际分配端口；访问需要对应网络可达"})
	}
	if n.Ingress {
		ing, err := s.clientset.NetworkingV1().Ingresses(j.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || ing.Labels["k3s-ops.io/deployment-id"] != n.ManagedID || ing.Spec.IngressClassName == nil || *ing.Spec.IngressClassName != n.Class || len(ing.Spec.Rules) != 1 || ing.Spec.Rules[0].Host != n.Host || ing.Spec.Rules[0].HTTP == nil || len(ing.Spec.Rules[0].HTTP.Paths) != 1 {
			return false, "Ingress 尚未匹配预期配置"
		}
		p := ing.Spec.Rules[0].HTTP.Paths[0]
		if p.Path != n.Path || p.PathType == nil || string(*p.PathType) != "Prefix" || p.Backend.Service == nil || p.Backend.Service.Name != n.Service || p.Backend.Service.Port.Number != n.Port {
			return false, "Ingress 路由尚未匹配预期配置"
		}
		if n.TLSSecret != "" {
			if len(ing.Spec.TLS) != 1 || ing.Spec.TLS[0].SecretName != n.TLSSecret || len(ing.Spec.TLS[0].Hosts) != 1 || ing.Spec.TLS[0].Hosts[0] != n.Host {
				return false, "Ingress TLS 尚未匹配预期配置"
			}
		} else if len(ing.Spec.TLS) != 0 {
			return false, "Ingress TLS 与计划不一致"
		}
		addresses := []string{}
		for _, a := range ing.Status.LoadBalancer.Ingress {
			if a.IP != "" {
				addresses = append(addresses, a.IP)
			} else if a.Hostname != "" {
				addresses = append(addresses, a.Hostname)
			}
		}
		note := "规则已创建；需配置 DNS 或 hosts，平台未验证域名解析与外部连通性"
		if len(addresses) > 0 {
			note += "。控制器入口：" + strings.Join(addresses, "、")
		}
		endpoints = append(endpoints, appdeploy.Endpoint{Kind: "ingress", Address: appdeploy.IngressURL(n.Host, n.Path, n.TLSSecret != ""), Note: note})
	}
	if err := s.jobs.Mutate(j.ID, func(v *jobstore.Job) error { v.Params["accessEndpoints"] = endpoints; return nil }); err != nil {
		return false, "访问地址保存失败"
	}
	return true, ""
}

func (s *Server) nodePortEntryIP() string {
	c := s.cache
	if s.scope != nil {
		c = s.scope.root.cache
	}
	if c == nil || c.Nodes == nil {
		return ""
	}
	nodes, _ := c.Nodes.List(labels.Everything())
	return nodePortIP(nodes)
}
