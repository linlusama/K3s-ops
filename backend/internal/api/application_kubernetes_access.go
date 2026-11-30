package api

import (
	"context"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type kubeconfigReference struct {
	Container string   `json:"container"`
	Source    string   `json:"source"`
	Resource  string   `json:"resource,omitempty"`
	Key       string   `json:"key,omitempty"`
	Paths     []string `json:"paths,omitempty"`
}

type applicationKubernetesAccess struct {
	ClusterID       string                `json:"clusterId"`
	Namespace       string                `json:"namespace"`
	Kind            string                `json:"kind"`
	Name            string                `json:"name"`
	ServiceAccount  string                `json:"serviceAccount"`
	Automount       *bool                 `json:"automount"`
	AutomountSource string                `json:"automountSource"`
	Kubeconfig      []kubeconfigReference `json:"kubeconfig"`
}

var kubeconfigFilePath = regexp.MustCompile(`^/[A-Za-z0-9_./-]{1,253}$`)

func kubeconfigPaths(value string) []string {
	var paths []string
	for _, item := range strings.Split(value, ":") {
		if kubeconfigFilePath.MatchString(item) && item == path.Clean(item) {
			paths = append(paths, item)
		}
	}
	return paths
}

func workloadKubeconfigReferences(pod corev1.PodSpec) []kubeconfigReference {
	refs := []kubeconfigReference{}
	volumes := make(map[string]corev1.Volume, len(pod.Volumes))
	for _, volume := range pod.Volumes {
		volumes[volume.Name] = volume
	}
	for _, container := range append(append([]corev1.Container{}, pod.InitContainers...), pod.Containers...) {
		var configuredPaths []string
		for _, env := range container.Env {
			if env.Name != "KUBECONFIG" {
				continue
			}
			ref := kubeconfigReference{Container: container.Name, Source: "environment", Paths: kubeconfigPaths(env.Value)}
			if from := env.ValueFrom; from != nil {
				switch {
				case from.SecretKeyRef != nil:
					ref.Source, ref.Resource, ref.Key = "secret-key", from.SecretKeyRef.Name, from.SecretKeyRef.Key
				case from.ConfigMapKeyRef != nil:
					ref.Source, ref.Resource, ref.Key = "configmap-key", from.ConfigMapKeyRef.Name, from.ConfigMapKeyRef.Key
				}
			}
			configuredPaths = append(configuredPaths, ref.Paths...)
			refs = append(refs, ref)
		}
		args := append(append([]string{}, container.Command...), container.Args...)
		for i, arg := range args {
			value, found := strings.CutPrefix(arg, "--kubeconfig=")
			if arg == "--kubeconfig" && i+1 < len(args) {
				value, found = args[i+1], true
			}
			if found {
				paths := kubeconfigPaths(value)
				configuredPaths = append(configuredPaths, paths...)
				refs = append(refs, kubeconfigReference{Container: container.Name, Source: "argument", Paths: paths})
			}
		}
		for _, mount := range container.VolumeMounts {
			mountPath := path.Clean(mount.MountPath)
			matched := strings.Contains(strings.ToLower(mountPath+"/"+mount.SubPath), "kubeconfig")
			for _, p := range configuredPaths {
				matched = matched || p == mountPath || strings.HasPrefix(p, strings.TrimSuffix(mountPath, "/")+"/")
			}
			if !matched {
				continue
			}
			volume := volumes[mount.Name]
			ref := kubeconfigReference{Container: container.Name, Source: "volume", Resource: mount.Name, Paths: kubeconfigPaths(mountPath)}
			switch {
			case volume.Secret != nil:
				ref.Source, ref.Resource = "secret-volume", volume.Secret.SecretName
			case volume.ConfigMap != nil:
				ref.Source, ref.Resource = "configmap-volume", volume.ConfigMap.Name
			}
			refs = append(refs, ref)
		}
	}
	return refs
}

func (s *Server) handleApplicationKubernetesAccess(c *gin.Context) {
	s = s.forRequest(c)
	ns, kind, name := c.Param("ns"), c.Param("kind"), c.Param("name")
	if len(validation.IsDNS1123Label(ns)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 || kind != "deployment" && kind != "statefulset" {
		Fail(c, http.StatusBadRequest, "应用标识无效")
		return
	}
	if s.clientset == nil {
		Fail(c, http.StatusServiceUnavailable, "集群暂不可用")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	workload, err := s.environmentWorkload(ctx, ns, kind, name)
	if err != nil {
		code := http.StatusServiceUnavailable
		if apierrors.IsNotFound(err) {
			code = http.StatusNotFound
		}
		Fail(c, code, "无法读取当前应用的 Kubernetes 访问配置")
		return
	}
	pod := workload.Template.Spec
	grant := s.auth.ScopeForAccess(actor(c), []string{"applications", "workloads"}, "config.read")
	if !grant.AllowsApplication(ns, s.business(ns, kind, name), classifyApplication(&workload.Template, workload.Labels, s.cat.Lookup(ns, kind, name))) {
		Fail(c, http.StatusForbidden, "当前应用不在配置读取授权范围内")
		return
	}
	account := pod.ServiceAccountName
	if account == "" {
		account = pod.DeprecatedServiceAccount
	}
	if account == "" {
		account = "default"
	}
	out := applicationKubernetesAccess{
		ClusterID: s.cfg.ClusterID, Namespace: ns, Kind: kind, Name: name, ServiceAccount: account,
		Automount: pod.AutomountServiceAccountToken, AutomountSource: "workload", Kubeconfig: workloadKubeconfigReferences(pod),
	}
	if out.Automount == nil {
		out.AutomountSource = "unavailable"
		if sa, err := s.clientset.CoreV1().ServiceAccounts(ns).Get(ctx, account, metav1.GetOptions{}); err == nil {
			out.Automount, out.AutomountSource = sa.AutomountServiceAccountToken, "serviceAccount"
			if out.Automount == nil {
				enabled := true
				out.Automount, out.AutomountSource = &enabled, "default"
			}
		}
	}
	c.Header("Cache-Control", "no-store")
	s.OK(c, out)
}
