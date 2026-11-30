package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type publishNetworkChange struct {
	Action    string
	Kind      string
	Name      string
	Namespace string
	Before    json.RawMessage
	Desired   json.RawMessage
}

func (s *Server) planPublishNetwork(ctx context.Context, state applicationPublishConfiguration, settings appdeploy.PublishSettings, resources []appdeploy.NetworkResource) ([]publishNetworkChange, error) {
	spec := settings.Apply(state.spec)
	if appdeploy.HasIngress(spec) {
		if _, err := s.clientset.NetworkingV1().IngressClasses().Get(ctx, spec.IngressClass, metav1.GetOptions{}); err != nil {
			return nil, fmt.Errorf("选定的 Ingress 控制器不可用")
		}
		all, err := s.clientset.NetworkingV1().Ingresses("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("无法核对已有域名规则")
		}
		for _, v := range all.Items {
			if v.Namespace == spec.Namespace && v.Name == spec.Name {
				continue
			}
			for _, rule := range v.Spec.Rules {
				if rule.HTTP == nil || !ingressHostsOverlap(appdeploy.IngressHost(spec), rule.Host) {
					continue
				}
				for _, path := range rule.HTTP.Paths {
					if ingressPathsOverlap(appdeploy.IngressPath(spec), path.Path) {
						return nil, fmt.Errorf("域名与路径已被其他入口使用")
					}
				}
			}
		}
		if settings.TLSSecret != "" {
			sec, e := s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, settings.TLSSecret, metav1.GetOptions{})
			if e != nil || sec.Type != corev1.SecretTypeTLS {
				return nil, fmt.Errorf("同命名空间 TLS Secret 不可用")
			}
			pair, e := tls.X509KeyPair(sec.Data["tls.crt"], sec.Data["tls.key"])
			if e != nil || len(pair.Certificate) == 0 {
				return nil, fmt.Errorf("TLS 证书与私钥不匹配")
			}
			cert, e := x509.ParseCertificate(pair.Certificate[0])
			if e != nil || cert.VerifyHostname(appdeploy.IngressHost(spec)) != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
				return nil, fmt.Errorf("TLS 证书不覆盖所选域名或已过期")
			}
		}
	}
	old, err := appdeploy.ReadManagedNetwork(state.state.rawConfig, state.spec)
	if err != nil {
		return nil, err
	}
	desired := map[string]appdeploy.NetworkResource{}
	keys := map[string]bool{}
	for _, r := range resources {
		key := r.Kind + "/" + r.Name
		desired[key] = r
		keys[key] = true
	}
	for _, r := range old {
		keys[r.Kind+"/"+r.Name] = true
	}
	sorted := []string{}
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	changes := []publishNetworkChange{}
	owner := appdeploy.Hash([]string{spec.Namespace, spec.Kind, spec.Name, spec.Business})[:24]
	valid := func(v metav1.Object) bool {
		labels := v.GetLabels()
		return labels["k3s-ops.io/deployment-id"] == owner && labels["k3s-ops.io/business"] == spec.Business && labels["app.kubernetes.io/managed-by"] == "k3s-ops" && len(v.GetOwnerReferences()) == 0
	}
	for _, key := range sorted {
		kind, name := splitTarget(key)
		r, wanted := desired[key]
		change := publishNetworkChange{Action: "create", Kind: kind, Name: name, Namespace: spec.Namespace}
		if kind == "service" {
			current, e := s.clientset.CoreV1().Services(spec.Namespace).Get(ctx, name, metav1.GetOptions{})
			if e != nil && !apierrors.IsNotFound(e) {
				return nil, fmt.Errorf("无法读取 Service/%s", name)
			}
			if e == nil {
				if !valid(current) || len(current.Spec.Selector) != 1 || current.Spec.Selector["k3s-ops.io/deployment-id"] != owner || len(current.Spec.Ports) != 1 || current.Spec.Ports[0].Port != spec.Port || (current.Spec.Type != "" && current.Spec.Type != corev1.ServiceTypeClusterIP && current.Spec.Type != corev1.ServiceTypeNodePort) {
					return nil, fmt.Errorf("Service/%s 的归属或结构已变化，未修改", name)
				}
				change.Before, _ = json.Marshal(current)
				change.Action = "update"
			}
			if !wanted {
				if e != nil {
					continue
				}
				if current.Spec.ClusterIP == corev1.ClusterIPNone {
					return nil, fmt.Errorf("不能移除 StatefulSet 的无头 Service")
				}
				change.Action = "delete"
			} else {
				var next corev1.Service
				_ = json.Unmarshal(r.JSON, &next)
				if next.Spec.Type == "" {
					next.Spec.Type = corev1.ServiceTypeClusterIP
				}
				if e == nil {
					if (current.Spec.ClusterIP == corev1.ClusterIPNone) != (next.Spec.ClusterIP == corev1.ClusterIPNone) {
						return nil, fmt.Errorf("不能改变已有 Service 的无头属性")
					}
					merged := current.DeepCopy()
					merged.Spec.Type = next.Spec.Type
					merged.Spec.Ports[0].Port = next.Spec.Ports[0].Port
					merged.Spec.Ports[0].TargetPort = next.Spec.Ports[0].TargetPort
					if next.Spec.Type != corev1.ServiceTypeNodePort {
						merged.Spec.Ports[0].NodePort = 0
						merged.Spec.ExternalTrafficPolicy = ""
						merged.Spec.HealthCheckNodePort = 0
					}
					next = *merged
				}
				change.Desired, _ = json.Marshal(next)
			}
		} else {
			current, e := s.clientset.NetworkingV1().Ingresses(spec.Namespace).Get(ctx, name, metav1.GetOptions{})
			if e != nil && !apierrors.IsNotFound(e) {
				return nil, fmt.Errorf("无法读取 Ingress/%s", name)
			}
			if e == nil {
				if !valid(current) || gatewayShapeReason(current) != "" || len(current.Spec.Rules[0].HTTP.Paths) != 1 {
					return nil, fmt.Errorf("Ingress/%s 的归属或结构已变化，请从网关路由页面维护", name)
				}
				change.Before, _ = json.Marshal(current)
				change.Action = "update"
			}
			if !wanted {
				if e != nil {
					continue
				}
				change.Action = "delete"
			} else {
				var next netv1.Ingress
				_ = json.Unmarshal(r.JSON, &next)
				if e == nil {
					merged := current.DeepCopy()
					merged.Spec = next.Spec
					if merged.Annotations["kubernetes.io/ingress.class"] != "" {
						merged.Annotations["kubernetes.io/ingress.class"] = settings.IngressClass
					}
					next = *merged
				}
				change.Desired, _ = json.Marshal(next)
			}
		}
		changes = append(changes, change)
	}
	// Creates and updates precede removal of obsolete managed endpoints.
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].Action != "delete" && changes[j].Action == "delete" })
	return changes, nil
}

func (s *Server) writePublishNetwork(ctx context.Context, changes []publishNetworkChange, dry bool) error {
	flags := []string(nil)
	if dry {
		flags = []string{metav1.DryRunAll}
	}
	for _, c := range changes {
		var err error
		if c.Kind == "service" {
			api := s.clientset.CoreV1().Services(c.Namespace)
			var desired, old corev1.Service
			_ = json.Unmarshal(c.Desired, &desired)
			_ = json.Unmarshal(c.Before, &old)
			switch c.Action {
			case "create":
				_, err = api.Create(ctx, &desired, metav1.CreateOptions{DryRun: flags})
			case "update":
				_, err = api.Update(ctx, &desired, metav1.UpdateOptions{DryRun: flags})
			case "delete":
				uid, rv := old.UID, old.ResourceVersion
				err = api.Delete(ctx, c.Name, metav1.DeleteOptions{DryRun: flags, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
			}
		} else {
			api := s.clientset.NetworkingV1().Ingresses(c.Namespace)
			var desired, old netv1.Ingress
			_ = json.Unmarshal(c.Desired, &desired)
			_ = json.Unmarshal(c.Before, &old)
			switch c.Action {
			case "create":
				_, err = api.Create(ctx, &desired, metav1.CreateOptions{DryRun: flags})
			case "update":
				_, err = api.Update(ctx, &desired, metav1.UpdateOptions{DryRun: flags})
			case "delete":
				uid, rv := old.UID, old.ResourceVersion
				err = api.Delete(ctx, c.Name, metav1.DeleteOptions{DryRun: flags, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
			}
		}
		if err != nil {
			return fmt.Errorf("%s/%s 写入未完成：%w", c.Kind, c.Name, err)
		}
	}
	return nil
}
func (s *Server) dryRunPublishNetwork(ctx context.Context, changes []publishNetworkChange) error {
	return s.writePublishNetwork(ctx, changes, true)
}
func (s *Server) applyPublishNetwork(ctx context.Context, changes []publishNetworkChange) error {
	return s.writePublishNetwork(ctx, changes, false)
}
func (s *Server) verifyPublishNetwork(ctx context.Context, changes []publishNetworkChange) error {
	for _, c := range changes {
		if c.Kind == "service" {
			got, err := s.clientset.CoreV1().Services(c.Namespace).Get(ctx, c.Name, metav1.GetOptions{})
			if c.Action == "delete" {
				if !apierrors.IsNotFound(err) {
					return fmt.Errorf("Service/%s 尚未删除", c.Name)
				}
				continue
			}
			if err != nil {
				return err
			}
			var desired corev1.Service
			_ = json.Unmarshal(c.Desired, &desired)
			if got.Spec.Type != desired.Spec.Type || appdeploy.Hash(got.Spec.Selector) != appdeploy.Hash(desired.Spec.Selector) || len(got.Spec.Ports) != 1 || got.Spec.Ports[0].Port != desired.Spec.Ports[0].Port || got.Spec.Ports[0].TargetPort != desired.Spec.Ports[0].TargetPort || got.Spec.Type == corev1.ServiceTypeNodePort && got.Spec.Ports[0].NodePort == 0 {
				return fmt.Errorf("Service/%s 尚未匹配预期配置", c.Name)
			}
			var old corev1.Service
			_ = json.Unmarshal(c.Before, &old)
			if old.UID != "" && got.UID != old.UID {
				return fmt.Errorf("Service 已被替换，请核对")
			}
		} else {
			got, err := s.clientset.NetworkingV1().Ingresses(c.Namespace).Get(ctx, c.Name, metav1.GetOptions{})
			if c.Action == "delete" {
				if !apierrors.IsNotFound(err) {
					return fmt.Errorf("Ingress/%s 尚未删除", c.Name)
				}
				continue
			}
			if err != nil {
				return err
			}
			var desired netv1.Ingress
			_ = json.Unmarshal(c.Desired, &desired)
			if appdeploy.Hash(got.Spec) != appdeploy.Hash(desired.Spec) {
				return fmt.Errorf("Ingress/%s 尚未匹配预期配置", c.Name)
			}
			if desired.UID != types.UID("") && got.UID != desired.UID {
				return fmt.Errorf("Ingress 已被替换，请核对")
			}
		}
	}
	return nil
}
