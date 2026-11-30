package appdeploy

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"strings"
)

// These defaults apply to newly rendered stateless applications. Existing
// workloads retain their selected strategy until explicitly reconciled.
func configureDeploymentAvailability(d *appsv1.Deployment, s Spec) {
	zero, one := intstr.FromInt32(0), intstr.FromInt32(1)
	d.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &zero, MaxSurge: &one}}
	d.Spec.MinReadySeconds = 30
	pod := &d.Spec.Template.Spec
	if !FromGit(s) || len(pod.Containers) != 1 {
		return
	}
	java := strings.HasPrefix(s.BuildTemplate, "maven")
	node := s.BuildTemplate == "node"
	if !java && !node {
		return
	}
	grace := int64(90)
	if node {
		grace = 45
	}
	pod.TerminationGracePeriodSeconds = &grace
	c := &pod.Containers[0]
	c.Lifecycle = &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"sh", "-c", "sleep 10"}}}}
	if node {
		// Keep the hook open while Nginx drains. Returning immediately after
		// QUIT would let the kubelet send TERM and interrupt active requests.
		c.Lifecycle.PreStop.Exec.Command = []string{"sh", "-c", "sleep 5; if command -v nginx >/dev/null 2>&1; then nginx -s quit; while [ \"$(cat /proc/1/comm 2>/dev/null)\" = nginx ]; do sleep 1; done; fi"}
	}
	if !java {
		return
	}
	add := func(name, value string) {
		for _, e := range c.Env {
			if e.Name == name {
				return
			}
		}
		c.Env = append(c.Env, corev1.EnvVar{Name: name, Value: value})
	}
	add("SERVER_SHUTDOWN", "graceful")
	add("SPRING_LIFECYCLE_TIMEOUT_PER_SHUTDOWN_PHASE", "30s")
	// JVM properties also work in older Dubbo deployments with different binders.
	optionsPresent := false
	for i := range c.Env {
		if c.Env[i].Name == "JAVA_TOOL_OPTIONS" {
			optionsPresent = true
			if c.Env[i].ValueFrom == nil && !strings.Contains(c.Env[i].Value, "-Ddubbo.service.shutdown.wait=") {
				c.Env[i].Value = strings.TrimSpace(c.Env[i].Value + " -Ddubbo.service.shutdown.wait=30000")
			}
		}
	}
	if !optionsPresent {
		add("JAVA_TOOL_OPTIONS", "-Ddubbo.service.shutdown.wait=30000")
	}
	if s.BuildTemplate != "maven21" || s.Port < 1 {
		return
	}
	add("MANAGEMENT_ENDPOINT_HEALTH_PROBES_ENABLED", "true")
	add("MANAGEMENT_ENDPOINT_HEALTH_PROBES_ADD_ADDITIONAL_PATHS", "true")
	// /readyz shares the business listener even when management runs separately.
	// The application must include Actuator; an absent endpoint must stay unready.
	if s.ReadinessPath == "" {
		c.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intPort(s.Port)}}, PeriodSeconds: 5, TimeoutSeconds: 3, FailureThreshold: 3}
	}
	if c.ReadinessProbe != nil {
		c.StartupProbe = c.ReadinessProbe.DeepCopy()
		c.StartupProbe.InitialDelaySeconds = 0
		c.StartupProbe.FailureThreshold = 120
	}
}
