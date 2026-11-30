package api

import (
	"context"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/frontendapi"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type frontendBackendWorkload struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Ready       int32  `json:"ready"`
	Desired     int32  `json:"desired"`
}
type frontendBackendTarget struct {
	Namespace string                    `json:"namespace"`
	Service   string                    `json:"service"`
	Port      int32                     `json:"port"`
	Workloads []frontendBackendWorkload `json:"workloads"`
}
type frontendBackendRow struct {
	frontendSourceRoute
	Status      string                 `json:"status"`
	RequestURLs []string               `json:"requestURLs"`
	Target      *frontendBackendTarget `json:"target,omitempty"`
}

func frontendApplication(name string, template *corev1.PodTemplateSpec) bool {
	if kind := template.Labels["k3s-ops.io/application-type"]; kind != "" {
		return kind == "frontend"
	}
	name = strings.ToLower(name)
	if svcGroup(name) == "frontend" || strings.HasSuffix(name, "-ui") || template.Labels["app.kubernetes.io/component"] == "frontend" {
		return true
	}
	for _, c := range template.Spec.Containers {
		if strings.Contains(strings.ToLower(c.Image), "nginx") {
			return true
		}
	}
	return false
}

func publicAPIEnvironment(name string) bool {
	name = strings.ToUpper(name)
	for _, secret := range []string{"SECRET", "PASSWORD", "TOKEN", "CREDENTIAL", "PRIVATE", "KEY"} {
		if strings.Contains(name, secret) {
			return false
		}
	}
	return (strings.Contains(name, "API") || strings.Contains(name, "BACKEND")) && (strings.Contains(name, "URL") || strings.Contains(name, "BASE") || strings.Contains(name, "ADDR") || strings.Contains(name, "HOST"))
}

func (s *Server) handleFrontendBackends(c *gin.Context) {
	s = s.forRequest(c)
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	if len(validation.IsDNS1123Label(ns)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 || (kind != "deployment" && kind != "statefulset") {
		Fail(c, 400, "应用目标无效")
		return
	}
	if s.scope != nil && !s.scope.allowed(kind, ns, name) {
		Fail(c, 403, "应用不在授权范围内")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	var template corev1.PodTemplateSpec
	var uid types.UID
	var err error
	if kind == "deployment" {
		d, e := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		err = e
		if e == nil {
			template = d.Spec.Template
			uid = d.UID
		}
	} else {
		d, e := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		err = e
		if e == nil {
			template = d.Spec.Template
			uid = d.UID
		}
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			Fail(c, 404, "应用尚未运行或已被删除")
		} else {
			Fail(c, 503, "应用运行配置暂时无法读取")
		}
		return
	}
	if expected := c.Query("uid"); expected != "" && expected != string(uid) {
		Fail(c, 409, "应用实例已被替换，请刷新详情后重试")
		return
	}
	if !frontendApplication(name, &template) {
		s.OK(c, gin.H{"applicable": false, "namespace": ns, "kind": kind, "name": name, "rows": []frontendBackendRow{}, "warnings": []string{}})
		return
	}
	if s.frontends == nil {
		Fail(c, 503, "前端接口检查尚未初始化")
		return
	}
	pods, e := s.clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(template.Labels).String()})
	if e != nil {
		Fail(c, 503, "无法核对当前应用实例")
		return
	}
	owned := []corev1.Pod{}
	for _, p := range pods.Items {
		if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning && s.ownedPod(ctx, &p, kind, uid) {
			owned = append(owned, p)
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].CreationTimestamp.After(owned[j].CreationTimestamp.Time) })
	var pod *corev1.Pod
	if len(owned) > 0 {
		pod = &owned[0]
	}
	// Read only ConfigMaps referenced by this authorized workload, never Secrets.
	maps := map[string]*corev1.ConfigMap{}
	readMap := func(name string) *corev1.ConfigMap {
		if v, ok := maps[name]; ok {
			return v
		}
		v, e := s.clientset.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
		if e != nil {
			maps[name] = nil
			return nil
		}
		maps[name] = v
		return v
	}
	declared := []frontendSourceRoute{}
	for _, v := range template.Spec.Volumes {
		if v.ConfigMap == nil {
			continue
		}
		cm := readMap(v.ConfigMap.Name)
		if cm == nil {
			continue
		}
		for key, value := range cm.Data {
			if !strings.Contains(value, "proxy_pass") {
				continue
			}
			routes, e := frontendapi.Parse(value, "ConfigMap "+cm.Name+" / "+key)
			if e == nil {
				for _, r := range routes {
					declared = append(declared, frontendSourceRoute{Route: r, Source: "ConfigMap " + cm.Name + " / " + key, Container: ""})
				}
			}
		}
	}
	environment := []frontendSourceRoute{}
	for _, container := range template.Spec.Containers {
		for _, env := range container.Env {
			if !publicAPIEnvironment(env.Name) {
				continue
			}
			value := env.Value
			source := "环境变量 " + env.Name
			if ref := env.ValueFrom; ref != nil {
				if ref.SecretKeyRef != nil {
					continue
				}
				if ref.ConfigMapKeyRef != nil {
					cm := readMap(ref.ConfigMapKeyRef.Name)
					if cm == nil {
						continue
					}
					value = cm.Data[ref.ConfigMapKeyRef.Key]
					source = "ConfigMap " + cm.Name + " / " + ref.ConfigMapKeyRef.Key
				} else {
					continue
				}
			}
			if safe := frontendapi.SafeURL(value); safe != "" {
				environment = append(environment, frontendSourceRoute{Route: frontendapi.Route{Path: "环境接口", Upstream: safe}, Container: container.Name, Source: source})
			}
		}
	}
	mapVersions := map[string]string{}
	for name, cm := range maps {
		if cm != nil {
			mapVersions[name] = cm.ResourceVersion
		}
	}
	key := gatewayHash([]any{ns, kind, name, uid, template, pod, mapVersions})
	snapshot, found := s.frontends.get(key, c.Query("fresh") == "1")
	if !found {
		select {
		case s.frontends.slots <- struct{}{}:
			defer func() { <-s.frontends.slots }()
		case <-ctx.Done():
			Fail(c, 503, "接口检查繁忙，请稍后重试")
			return
		}
		snapshot, found = s.frontends.get(key, c.Query("fresh") == "1")
		if !found {
			snapshot = frontendSnapshot{Routes: []frontendSourceRoute{}, Warnings: []string{}, CheckedAt: time.Now().UTC()}
			inspected := false
			if pod != nil && s.frontends.readNginx != nil {
				containers := []corev1.Container{}
				for _, c := range pod.Spec.Containers {
					if strings.Contains(strings.ToLower(c.Image+"/"+c.Name), "nginx") {
						containers = append(containers, c)
					}
				}
				if len(containers) == 0 && len(pod.Spec.Containers) > 0 {
					containers = pod.Spec.Containers[:1]
				}
				for _, container := range containers {
					current, readErr := s.clientset.CoreV1().Pods(ns).Get(ctx, pod.Name, metav1.GetOptions{})
					if readErr != nil || current.UID != pod.UID || !s.ownedPod(ctx, current, kind, uid) {
						continue
					}
					readCtx, stop := context.WithTimeout(ctx, 6*time.Second)
					raw, e := s.frontends.readNginx(readCtx, ns, pod.Name, container.Name)
					stop()
					if e != nil {
						continue
					}
					routes, e := frontendapi.Parse(raw, "Nginx 运行配置")
					if e != nil {
						snapshot.Warnings = append(snapshot.Warnings, "Nginx 配置暂无法完整解析，请核对运行配置。")
						continue
					}
					inspected = true
					for _, r := range routes {
						snapshot.Routes = append(snapshot.Routes, frontendSourceRoute{Route: r, Container: container.Name, Source: "Nginx 运行配置", Pod: pod.Name})
					}
				}
			}
			if !inspected {
				snapshot.Routes = append(snapshot.Routes, declared...)
				snapshot.Warnings = append(snapshot.Warnings, "当前未取得运行中的 Nginx 配置；挂载配置和环境变量仅代表部署声明。")
			} else if len(owned) > 1 {
				snapshot.Warnings = append(snapshot.Warnings, "代理规则采样自最新运行实例；滚动发布期间请留意不同副本的版本。")
			}
			if len(snapshot.Routes) == 0 && len(environment) == 0 && s.frontends.readAsset != nil && s.cache != nil && s.cache.Services != nil {
				services, _ := s.cache.Services.Services(ns).List(labels.Everything())
				sort.Slice(services, func(i, j int) bool {
					if (services[i].Name == name) != (services[j].Name == name) {
						return services[i].Name == name
					}
					return services[i].Name < services[j].Name
				})
				readStatic := false
				for _, svc := range services {
					if svc.Spec.Type == corev1.ServiceTypeExternalName || len(svc.Spec.Selector) == 0 || !labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(template.Labels)) {
						continue
					}
					if len(svc.Spec.Ports) == 0 {
						continue
					}
					port := svc.Spec.Ports[0].Port
					assetCtx, stop := context.WithTimeout(ctx, 6*time.Second)
					html, e := s.frontends.readAsset(assetCtx, ns, svc.Name, port, "/")
					if e == nil {
						readStatic = true
						snapshot.ExternalScripts = frontendapi.ExternalScripts(html)
						for _, r := range frontendapi.StaticRoutes(html, "首页内联配置") {
							snapshot.Routes = append(snapshot.Routes, frontendSourceRoute{Route: r, Source: "已发布页面配置"})
						}
						prefix := "/api/v1/namespaces/" + ns + "/services/http:" + svc.Name + ":" + strconv.Itoa(int(port)) + "/proxy/"
						for _, path := range frontendapi.ScriptAssets(html, prefix) {
							text, e := s.frontends.readAsset(assetCtx, ns, svc.Name, port, path)
							if e != nil && text == "" {
								continue
							}
							if e != nil {
								snapshot.Warnings = append(snapshot.Warnings, "部分静态资源较大，以下仅展示已读取配置中识别的接口。")
							}
							for _, r := range frontendapi.StaticRoutes(text, path) {
								snapshot.Routes = append(snapshot.Routes, frontendSourceRoute{Route: r, Source: "已发布静态配置"})
							}
						}
					}
					stop()
					if readStatic {
						break
					}
				}
				if !readStatic {
					snapshot.Warnings = append(snapshot.Warnings, "静态页面配置暂不可读取，请稍后刷新，或核对该应用的集成授权。")
				}
				if !inspected && len(snapshot.Routes) > 0 {
					snapshot.Warnings = []string{"接口来自已发布的页面资源；具体请求路径取决于客户端配置。"}
				}
			}
			snapshot.Routes = append(snapshot.Routes, environment...)
			s.frontends.put(key, snapshot)
		}
	}
	root := s
	if s.scope != nil {
		root = s.scope.root
	}
	frontendServices := []*corev1.Service{}
	if root.cache != nil && root.cache.Services != nil {
		services, _ := root.cache.Services.Services(ns).List(labels.Everything())
		for _, svc := range services {
			if len(svc.Spec.Selector) > 0 && labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(template.Labels)) {
				frontendServices = append(frontendServices, svc)
			}
		}
	}
	rows := []frontendBackendRow{}
	for _, r := range snapshot.Routes {
		row := frontendBackendRow{frontendSourceRoute: r, Status: "unresolved", RequestURLs: []string{}}
		if r.Upstream != "" {
			row.Status = "external"
			svc, port := root.frontendDestination(ns, r.Upstream)
			if svc != nil {
				if s.scope != nil && !s.scope.allowed("service", svc.Namespace, svc.Name) {
					row.Status = "restricted"
					row.Upstream = ""
					row.Rewrite = ""
				} else {
					row.Status = "linked"
					row.Target = root.frontendTarget(svc, port)
				}
			} else if s.scope != nil {
				u, _ := url.Parse(r.Upstream)
				if u != nil && (strings.Contains(u.Hostname(), ".svc") || !strings.Contains(u.Hostname(), ".")) {
					row.Status = "restricted"
					row.Upstream = ""
					row.Rewrite = ""
				}
			}
		}
		if strings.HasPrefix(r.Path, "/") && r.Match != "~" && r.Match != "~*" {
			for _, svc := range frontendServices {
				for _, p := range svc.Spec.Ports {
					if p.NodePort > 0 && root.nodePortEntryIP() != "" {
						row.RequestURLs = append(row.RequestURLs, "http://"+net.JoinHostPort(root.nodePortEntryIP(), strconv.Itoa(int(p.NodePort)))+r.Path)
					}
				}
			}
		}
		rows = append(rows, row)
	}
	s.OK(c, gin.H{"applicable": true, "namespace": ns, "kind": kind, "name": name, "uid": uid, "rows": rows, "externalScripts": snapshot.ExternalScripts, "warnings": snapshot.Warnings, "checkedAt": snapshot.CheckedAt.Format(time.RFC3339)})
}

func (s *Server) frontendDestination(namespace, address string) (*corev1.Service, int32) {
	if s.cache == nil || s.cache.Services == nil {
		return nil, 0
	}
	u, e := url.Parse(address)
	if e != nil {
		return nil, 0
	}
	port := int64(80)
	if u.Scheme == "https" {
		port = 443
	}
	if u.Port() != "" {
		port, _ = strconv.ParseInt(u.Port(), 10, 32)
	}
	host := u.Hostname()
	parts := strings.Split(host, ".")
	if net.ParseIP(host) == nil {
		if len(parts) == 1 {
			if svc, e := s.cache.Services.Services(namespace).Get(host); e == nil {
				return svc, int32(port)
			}
		}
		if len(parts) >= 2 && (len(parts) == 2 || parts[2] == "svc") {
			if svc, e := s.cache.Services.Services(parts[1]).Get(parts[0]); e == nil {
				return svc, int32(port)
			}
		}
	}
	services, _ := s.cache.Services.List(labels.Everything())
	for _, svc := range services {
		if host == svc.Spec.ClusterIP {
			return svc, int32(port)
		}
	}
	nodeHost := false
	if s.cache.Nodes != nil {
		nodes, _ := s.cache.Nodes.List(labels.Everything())
		for _, node := range nodes {
			for _, a := range node.Status.Addresses {
				nodeHost = nodeHost || a.Address == host
			}
		}
	}
	if nodeHost {
		for _, svc := range services {
			for _, p := range svc.Spec.Ports {
				if p.NodePort > 0 && int64(p.NodePort) == port {
					return svc, p.Port
				}
			}
		}
	}
	return nil, 0
}

func (s *Server) frontendTarget(svc *corev1.Service, port int32) *frontendBackendTarget {
	t := &frontendBackendTarget{Namespace: svc.Namespace, Service: svc.Name, Port: port, Workloads: []frontendBackendWorkload{}}
	for _, key := range s.serviceWorkloads(svc.Namespace, svc.Spec.Selector) {
		kind, name, _ := strings.Cut(key, "/")
		entry := s.cat.Lookup(svc.Namespace, kind, name)
		display := entry.DisplayName
		if display == "" {
			display = name
		}
		w := frontendBackendWorkload{Kind: kind, Name: name, DisplayName: display}
		if kind == "deployment" && s.cache.Deployments != nil {
			if d, e := s.cache.Deployments.Deployments(svc.Namespace).Get(name); e == nil {
				w.Ready = d.Status.ReadyReplicas
				if d.Spec.Replicas != nil {
					w.Desired = *d.Spec.Replicas
				}
			}
		}
		if kind == "statefulset" && s.cache.StatefulSets != nil {
			if d, e := s.cache.StatefulSets.StatefulSets(svc.Namespace).Get(name); e == nil {
				w.Ready = d.Status.ReadyReplicas
				if d.Spec.Replicas != nil {
					w.Desired = *d.Spec.Replicas
				}
			}
		}
		t.Workloads = append(t.Workloads, w)
	}
	return t
}
