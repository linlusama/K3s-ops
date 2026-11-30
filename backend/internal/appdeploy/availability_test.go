package appdeploy

import (
	"encoding/json"
	appsv1 "k8s.io/api/apps/v1"
	"testing"
)

func TestGeneratedJavaRolloutRequiresBusinessPortReadinessAndKeepsOldReplica(t *testing.T) {
	s := gitSpec()
	s.BuildTemplate = "maven21"
	s.ReadinessPath = ""
	plan, err := Render(s, Target{Kubeconfig: "credential:kube-java", Build: buildTarget()})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ReadManagedManifest(ConfigXML(plan), s)
	if err != nil {
		t.Fatal(err)
	}
	var d appsv1.Deployment
	if json.Unmarshal(raw, &d) != nil {
		t.Fatal("invalid workload")
	}
	c := d.Spec.Template.Spec.Containers[0]
	if d.Spec.Strategy.Type != appsv1.RollingUpdateDeploymentStrategyType || d.Spec.Strategy.RollingUpdate.MaxUnavailable.IntVal != 0 || d.Spec.Strategy.RollingUpdate.MaxSurge.IntVal != 1 || d.Spec.MinReadySeconds < 30 {
		t.Fatal("generated update can remove serving replicas early")
	}
	if c.ReadinessProbe.HTTPGet.Path != "/readyz" || c.ReadinessProbe.HTTPGet.Port.IntVal != s.Port || c.StartupProbe == nil || c.Lifecycle.PreStop == nil || *d.Spec.Template.Spec.TerminationGracePeriodSeconds < 60 {
		t.Fatal("incomplete readiness/termination flow")
	}
	flags := map[string]string{}
	for _, e := range c.Env {
		flags[e.Name] = e.Value
	}
	if flags["MANAGEMENT_ENDPOINT_HEALTH_PROBES_ADD_ADDITIONAL_PATHS"] != "true" || flags["SERVER_SHUTDOWN"] != "graceful" {
		t.Fatal("readiness path or graceful shutdown was not configured")
	}
}
