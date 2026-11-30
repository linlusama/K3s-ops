package appdeploy

import (
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Operators enable injection after supplying an agent-enabled runtime image
// and the required Secret and ConfigMap in the target namespace.
func configureSkywalkingEnvironment(pod *corev1.PodSpec, s Spec) {
	if os.Getenv("K3SOPS_SKYWALKING_INJECT") != "true" || !FromGit(s) || !strings.HasPrefix(s.BuildTemplate, "maven") {
		return
	}
	c := &pod.Containers[0]
	set := func(v corev1.EnvVar) {
		for i := range c.Env {
			if c.Env[i].Name == v.Name {
				c.Env[i] = v
				return
			}
		}
		c.Env = append(c.Env, v)
	}
	for _, name := range []string{"SW_AGENT_ENABLED", "SW_AGENT_COLLECTOR_BACKEND_SERVICES", "SW_LOGGING_OUTPUT", "SW_LOGGING_LEVEL", "SW_AGENT_SAMPLE", "SW_AGENT_INSTANCE_NAME_MAX_LENGTH"} {
		set(corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "skywalking-agent-config"}, Key: name}}})
	}
	// Optional capture policy is separate from collector credentials. A missing
	// policy preserves the agent defaults; it can be enabled at publication time.
	optionalCapture := true
	for _, name := range []string{"SW_PLUGIN_TOMCAT_COLLECT_HTTP_PARAMS", "SW_PLUGIN_HTTP_HTTP_PARAMS_LENGTH_THRESHOLD", "SW_PLUGIN_DUBBO_COLLECT_PROVIDER_ARGUMENTS", "SW_PLUGIN_DUBBO_PROVIDER_ARGUMENTS_LENGTH_THRESHOLD", "SW_PLUGIN_FEIGN_COLLECT_REQUEST_BODY", "SW_PLUGIN_FEIGN_FILTER_LENGTH_LIMIT", "SW_PLUGIN_FEIGN_SUPPORTED_CONTENT_TYPES_PREFIX", "SW_MOUNT_FOLDERS", "SW_K3SOPS_CAPTURE_REQUEST_BODY"} {
		set(corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "skywalking-parameter-capture"}, Key: name, Optional: &optionalCapture}}})
	}
	// A directory mount remains valid when the optional ConfigMap is absent.
	// Never use an optional subPath file: it would prevent new Pods from starting.
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "skywalking-request-parameters", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "skywalking-request-parameters-plugin-1-0-1"}, Optional: &optionalCapture}}})
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: "skywalking-request-parameters", MountPath: "/opt/k3sops-skywalking-plugins", ReadOnly: true})
	set(corev1.EnvVar{Name: "SW_AGENT_AUTHENTICATION", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "skywalking-agent-auth"}, Key: "SW_AGENT_AUTHENTICATION"}}})
	set(corev1.EnvVar{Name: "SW_AGENT_NAME", Value: s.Namespace + "-" + s.Name})
	set(corev1.EnvVar{Name: "SW_AGENT_INSTANCE_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}})
}
