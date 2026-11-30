package appdeploy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestJavaBuildProvidesTracingIdentityAndSecretReferences(t *testing.T) {
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "true")
	for _, version := range []string{"maven8", "maven17", "maven21"} {
		s := gitSpec()
		s.BuildTemplate = version
		p, err := Render(s, Target{Kubeconfig: "credential:kube-test-b", Build: buildTarget()})
		if err != nil {
			t.Fatal(err)
		}
		var d appsv1.Deployment
		raw, err := yaml.YAMLToJSON([]byte(strings.Split(p.Manifest, "---\n")[0]))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		env := map[string]corev1.EnvVar{}
		for _, v := range d.Spec.Template.Spec.Containers[0].Env {
			if _, duplicate := env[v.Name]; duplicate {
				t.Fatal("duplicate environment variable", v.Name)
			}
			env[v.Name] = v
		}
		if env["SW_AGENT_NAME"].Value != "test-b-cyan-report" || env["SW_AGENT_INSTANCE_NAME"].ValueFrom.FieldRef.FieldPath != "metadata.name" {
			t.Fatal("service or instance identity missing")
		}
		if env["SW_AGENT_AUTHENTICATION"].Value != "" || env["SW_AGENT_AUTHENTICATION"].ValueFrom.SecretKeyRef.Name != "skywalking-agent-auth" || env["SW_AGENT_COLLECTOR_BACKEND_SERVICES"].ValueFrom.ConfigMapKeyRef.Name != "skywalking-agent-config" {
			t.Fatal("tracing connection is not provided by Kubernetes references")
		}
		if env["DB_PASSWORD"].ValueFrom.SecretKeyRef.Name != "cyan-db" || env["APP_ENV"].Value != "test-b" {
			t.Fatal("business environment was changed")
		}
		if !strings.Contains(p.Jenkinsfile, "K3SOPS_JAVA8_RUNTIME_IMAGE") || !strings.Contains(p.Jenkinsfile, "K3SOPS_JAVA21_RUNTIME_IMAGE") {
			t.Fatal("generated pipeline cannot select agent-enabled runtime images")
		}
		if d.Spec.Template.Spec.Affinity != nil || len(d.Spec.Template.Spec.Tolerations) != 0 {
			t.Fatal("agent injection added a scheduling policy")
		}
	}
}

func TestTracingInjectionIsOptional(t *testing.T) {
	s := Spec{Source: "git", BuildTemplate: "maven21", Namespace: "dev", Name: "shopapp-gateway"}
	pod := corev1.PodSpec{Containers: []corev1.Container{{Name: s.Name}}}
	before := pod.DeepCopy()
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "")
	configureSkywalkingEnvironment(&pod, s)
	if !reflect.DeepEqual(before, &pod) {
		t.Fatal("tracing was enabled without operator configuration")
	}
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "true")
	for _, change := range []func(*Spec){func(s *Spec) { s.Source = "image" }, func(s *Spec) { s.BuildTemplate = "dockerfile" }} {
		other := s
		change(&other)
		pod := corev1.PodSpec{Containers: []corev1.Container{{Name: other.Name}}}
		before := pod.DeepCopy()
		configureSkywalkingEnvironment(&pod, other)
		if !reflect.DeepEqual(before, &pod) {
			t.Fatal("non-Java or unrelated environment modified")
		}
	}
}
