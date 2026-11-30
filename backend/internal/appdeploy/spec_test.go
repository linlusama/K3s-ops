package appdeploy

import (
	"encoding/json"
	"encoding/xml"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
	"strings"
	"testing"
)

func spec() Spec {
	return Spec{Name: "cyan-report", Business: "cyan", Environment: "test-b", Namespace: "test-b", Kind: "deployment", Image: "registry.test/cyan/report:v1-test-b", Replicas: 2, Port: 8080, Service: true, CPURequest: "100m", CPULimit: "500m", MemoryRequest: "128Mi", MemoryLimit: "512Mi", Reason: "新增报表服务", Env: []Env{{Name: "APP_ENV", Source: "value", Value: "test-b"}, {Name: "DB_PASSWORD", Source: "secret", Resource: "cyan-db", Key: "password"}}}
}
func TestTypedManifestsAndSandboxedPipeline(t *testing.T) {
	s := spec()
	s.Env[0].Value = "''' ${danger()} \n $(touch /tmp/no)"
	p, err := Render(s, Target{NamespaceCAUID: "cluster-uid", NamespaceUID: "namespace-uid", Kubeconfig: "/var/lib/jenkins/.kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Jenkinsfile, s.Env[0].Value) || strings.Contains(p.Jenkinsfile, "${danger()}") {
		t.Fatal("raw variable value interpolated into Groovy")
	}
	first := strings.Split(p.Manifest, "---\n")[0]
	b, _ := yaml.YAMLToJSON([]byte(first))
	var d appsv1.Deployment
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if *d.Spec.Replicas != 2 || d.Spec.Template.Spec.Containers[0].Env[0].Value != s.Env[0].Value || d.Spec.Template.Spec.Containers[0].Env[1].ValueFrom.SecretKeyRef.Key != "password" {
		t.Fatal("manifest data not preserved")
	}
	if d.Spec.Template.Spec.AutomountServiceAccountToken == nil || *d.Spec.Template.Spec.AutomountServiceAccountToken {
		t.Fatal("service account token mounted")
	}
	config := ConfigXML(p)
	var v struct {
		Definition struct {
			Script  string `xml:"script"`
			Sandbox bool   `xml:"sandbox"`
		} `xml:"definition"`
	}
	if err := xml.Unmarshal([]byte(config), &v); err != nil {
		t.Fatal(err)
	}
	if !v.Definition.Sandbox || v.Definition.Script != p.Jenkinsfile {
		t.Fatal("sandbox/script mismatch")
	}
	for _, term := range []string{"ParametersDefinitionProperty", "IMAGE_REFERENCE", "CREATE_ONLY", "CHECK_ONLY", "RELEASE_ID", "cluster-uid", "--dry-run=server", "rollout status"} {
		if !strings.Contains(config, term) {
			t.Fatalf("missing %s", term)
		}
	}
	if p.Job != "COURSEAPP/TEST-B-CYAN-REPORT-BE-K8S" {
		t.Fatal(p.Job)
	}
}
func TestStatefulSetHasHeadlessServiceAndIndependentClaims(t *testing.T) {
	s := spec()
	s.Kind = "statefulset"
	s.StorageGi = 10
	p, err := Render(s, Target{NamespaceCAUID: "cluster-uid", NamespaceUID: "ns-uid", Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	var ss appsv1.StatefulSet
	b, _ := yaml.YAMLToJSON([]byte(strings.Split(p.Manifest, "---\n")[0]))
	json.Unmarshal(b, &ss)
	if len(ss.Spec.VolumeClaimTemplates) != 1 || ss.Spec.Template.Spec.Containers[0].VolumeMounts[0].MountPath != "/data" || !strings.Contains(p.Manifest, "clusterIP: None") {
		t.Fatal(p.Manifest)
	}
}
func TestInvalidInputCannotBecomeExecutableScript(t *testing.T) {
	for _, change := range []func(*Spec){func(s *Spec) { s.Name = "x;touch" }, func(s *Spec) { s.Namespace = "test-b/other" }, func(s *Spec) { s.Image = "nginx:latest" }, func(s *Spec) { s.Image = "registry:5000/app" }, func(s *Spec) { s.Image = "a:v1'\n" }, func(s *Spec) { s.Image = "a@sha256:bad" }, func(s *Spec) { s.Replicas = 21 }, func(s *Spec) { s.CPULimit = "1m" }, func(s *Spec) { s.MemoryRequest = "invalid" }, func(s *Spec) { s.Env = append(s.Env, s.Env[0]) }, func(s *Spec) { s.Kind = "pod" }, func(s *Spec) { s.Service = true; s.Port = 0 }} {
		s := spec()
		change(&s)
		if err := Validate(s); err == nil {
			t.Fatalf("accepted invalid spec: %+v", s)
		}
	}
}
