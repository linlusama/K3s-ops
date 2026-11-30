package appdeploy

import (
	"encoding/json"
	netv1 "k8s.io/api/networking/v1"
	"strings"
	"testing"
)

func TestIngressTemplateUpdatePreservesApplicationAndOtherJobSettings(t *testing.T) {
	s := spec()
	s.Exposure = "both"
	s.IngressHost = "original.example.com"
	s.IngressClass = "traefik"
	p, err := Render(s, Target{Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(ConfigXML(p), `version="1.0"`, `version="1.1"`, 1)
	raw = strings.Replace(raw, "</flow-definition>", "<custom>保留设置</custom></flow-definition>", 1)
	old, err := ReadManagedIngress(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	var ingress netv1.Ingress
	_ = json.Unmarshal(old, &ingress)
	ingress.Spec.Rules[0].Host = "edited.example.com"
	ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Port.Number = 9090
	updated, _ := json.Marshal(ingress)
	next, err := ReplaceManagedIngress(raw, s, updated)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next, "<custom>保留设置</custom>") {
		t.Fatal("other Jenkins settings lost")
	}
	beforeWorkload, _ := ReadManagedManifest(raw, s)
	afterWorkload, _ := ReadManagedManifest(next, s)
	if string(beforeWorkload) != string(afterWorkload) {
		t.Fatal("workload or Nacos settings modified")
	}
	actual, err := ReadManagedIngress(next, s)
	if err != nil || string(actual) != string(updated) {
		t.Fatal("updated Ingress not preserved", err)
	}
	beforeScript, _ := PipelineScript(raw)
	afterScript, _ := PipelineScript(next)
	strip := func(script string) string {
		return managedNetworkFile.ReplaceAllStringFunc(script, func(file string) string {
			if strings.Contains(file, "network-1.b64") {
				return "INGRESS"
			}
			return file
		})
	}
	if strip(beforeScript) != strip(afterScript) {
		t.Fatal("Service, build or other pipeline code changed")
	}
	ingress.Namespace = "foreign"
	foreign, _ := json.Marshal(ingress)
	if _, err := ReplaceManagedIngress(raw, s, foreign); err == nil {
		t.Fatal("foreign namespace accepted")
	}
	foreignSpec := s
	foreignSpec.Business = "gold"
	if _, err := ReadManagedIngress(raw, foreignSpec); err == nil {
		t.Fatal("foreign business accepted")
	}
	withoutIngress := spec()
	plain, _ := Render(withoutIngress, Target{Kubeconfig: "/kube/config"})
	if _, err := ReadManagedIngress(ConfigXML(plain), withoutIngress); err == nil {
		t.Fatal("missing Ingress template accepted")
	}
}
