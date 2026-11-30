package api

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var applicationJavaCommand = regexp.MustCompile(`(?i)(^|[/\s])java([\s]|$)|\.jar([\s"']|$)`)
var frontendJobName = regexp.MustCompile(`(?i)(^|[-_/])FE([-_]|$)|(^|[-_/])FRONTEND([-_]|$)`)
var backendJobName = regexp.MustCompile(`(?i)(^|[-_/])BE([-_]|$)|(^|[-_/])BACKEND([-_]|$)`)

// Authorization is deliberately stricter than a display-name heuristic. In
// particular a Java service called "*-web" remains a backend application.
func classifyApplication(template *corev1.PodTemplateSpec, objectLabels map[string]string, entry catalog.Entry) string {
	declared := objectLabels["k3s-ops.io/application-type"]
	if template != nil {
		if value := template.Labels["k3s-ops.io/application-type"]; value != "" {
			if declared != "" && declared != value {
				return "unknown"
			}
			declared = value
		}
	}
	if declared != "" {
		if declared == "frontend" || declared == "backend" {
			return declared
		}
		return "unknown"
	}
	if template != nil {
		for _, container := range template.Spec.Containers {
			command := strings.Join(append(append([]string{}, container.Command...), container.Args...), " ")
			if applicationJavaCommand.MatchString(command) {
				return "backend"
			}
			for _, env := range container.Env {
				if strings.HasPrefix(env.Name, "SPRING_") || env.Name == "JAVA_TOOL_OPTIONS" || env.Name == "JAVA_OPTS" {
					return "backend"
				}
			}
		}
	}
	if entry.DirectoryCategory == "backend" || entry.DirectoryCategory == "api" || backendJobName.MatchString(entry.JenkinsJob) {
		return "backend"
	}
	if entry.DirectoryCategory == "frontend" || frontendJobName.MatchString(entry.JenkinsJob) {
		return "frontend"
	}
	if template != nil {
		if template.Labels["app.kubernetes.io/component"] == "frontend" {
			return "frontend"
		}
		for _, container := range template.Spec.Containers {
			if strings.Contains(strings.ToLower(container.Image), "nginx") {
				return "frontend"
			}
			if applicationJavaCommand.MatchString(strings.ToLower(container.Image)) {
				return "backend"
			}
			for _, mount := range container.VolumeMounts {
				if strings.HasPrefix(mount.MountPath, "/etc/nginx/") || mount.MountPath == "/usr/share/nginx/html" {
					return "frontend"
				}
			}
		}
	}
	return "unknown"
}

func (s *Server) applicationType(ns, kind, name string) string {
	if s.scope != nil && s.scope.root != s {
		return s.scope.root.applicationType(ns, kind, name)
	}
	entry := catalog.Entry{}
	if s.cat != nil {
		entry = s.cat.Lookup(ns, kind, name)
	}
	if s.cache != nil {
		switch strings.ToLower(kind) {
		case "deployment":
			if s.cache.Deployments != nil {
				if object, err := s.cache.Deployments.Deployments(ns).Get(name); err == nil {
					return classifyApplication(&object.Spec.Template, object.Labels, entry)
				}
			}
		case "statefulset":
			if s.cache.StatefulSets != nil {
				if object, err := s.cache.StatefulSets.StatefulSets(ns).Get(name); err == nil {
					return classifyApplication(&object.Spec.Template, object.Labels, entry)
				}
			}
		case "daemonset":
			if s.cache.DaemonSets != nil {
				if object, err := s.cache.DaemonSets.DaemonSets(ns).Get(name); err == nil {
					return classifyApplication(&object.Spec.Template, object.Labels, entry)
				}
			}
		}
	}
	return classifyApplication(nil, nil, entry)
}

func (s *Server) applicationActionAllowed(user, permission, ns, kind, name string) bool {
	return s.auth.Can(user, permission) && s.auth.ScopeFor(user, permission).AllowsApplication(ns, s.business(ns, kind, name), s.applicationType(ns, kind, name))
}

func (s *Server) freshApplicationType(ctx context.Context, ns, kind, name string) (string, error) {
	entry := s.cat.Lookup(ns, kind, name)
	if kind == "statefulset" {
		object, err := s.clientset.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "unknown", err
		}
		return classifyApplication(&object.Spec.Template, object.Labels, entry), nil
	}
	object, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "unknown", err
	}
	return classifyApplication(&object.Spec.Template, object.Labels, entry), nil
}

// A cached frontend label must not authorize a workload already changed to a
// backend. First publication uses the owned manifest rather than a job name.
func (s *Server) authorizeApplicationJob(ctx context.Context, user, job, permission string) bool {
	root := s
	if s.scope != nil {
		root = s.scope.root
	}
	grant := s.auth.ScopeFor(user, permission)
	entries := root.linkedTargets(normalizeJobPath(job))
	if len(entries) == 0 {
		return !grant.Restricted() && s.auth.Can(user, permission)
	}
	for _, entry := range entries {
		business := root.business(entry.Namespace, entry.Kind, entry.Name)
		if grant.Allows(entry.Namespace, business) {
			continue
		}
		if root.clientset == nil {
			return false
		}
		applicationType, err := root.freshApplicationType(ctx, entry.Namespace, entry.Kind, entry.Name)
		if apierrors.IsNotFound(err) && root.jenkins != nil {
			raw, exists, e := root.jenkins.Config(normalizeJobPath(job))
			if e != nil || !exists {
				return false
			}
			manifest, e := appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: entry.Namespace, Kind: entry.Kind, Name: entry.Name, Business: business})
			if e != nil {
				return false
			}
			if entry.Kind == "statefulset" {
				var object appsv1.StatefulSet
				if json.Unmarshal(manifest, &object) != nil {
					return false
				}
				applicationType = classifyApplication(&object.Spec.Template, object.Labels, entry)
			} else {
				var object appsv1.Deployment
				if json.Unmarshal(manifest, &object) != nil {
					return false
				}
				applicationType = classifyApplication(&object.Spec.Template, object.Labels, entry)
			}
			err = nil
		}
		if err != nil || !grant.AllowsApplication(entry.Namespace, business, applicationType) {
			return false
		}
	}
	return s.auth.Can(user, permission)
}
