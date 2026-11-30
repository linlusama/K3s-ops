package appdeploy

import (
	"encoding/json"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	"strings"
	"testing"
)

func TestAccessResourcesShareOneSelectorAndAllocateNodePortOnServer(t *testing.T) {
	for _, kind := range []string{"deployment", "statefulset"} {
		for _, mode := range []string{"internal", "nodeport", "ingress", "both"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				s := spec()
				s.Kind = kind
				s.Exposure = mode
				if HasIngress(s) {
					s.IngressClass = "traefik"
				}
				p, err := Render(s, Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "credential:deploy-test-b"})
				if err != nil {
					t.Fatal(err)
				}
				resources := NetworkResources(s)
				want := 1
				if kind == "statefulset" && External(s) {
					want++
				}
				if HasIngress(s) {
					want++
				}
				if len(resources) != want {
					t.Fatalf("resources %d want %d", len(resources), want)
				}
				for _, r := range resources {
					if r.Kind == "service" {
						var v corev1.Service
						json.Unmarshal(r.JSON, &v)
						if len(v.Spec.Selector) != 1 || v.Spec.Selector["k3s-ops.io/deployment-id"] != managedID(s) {
							t.Fatal("service does not select the application replicas")
						}
						headless := kind == "statefulset" && r.Name == s.Name
						if headless != (v.Spec.ClusterIP == corev1.ClusterIPNone) {
							t.Fatal("lost governing headless service")
						}
						if (v.Spec.Type == corev1.ServiceTypeNodePort) != (HasNodePort(s) && !headless) || v.Spec.Ports[0].NodePort != 0 {
							t.Fatal("incorrect NodePort allocation")
						}
					} else {
						var v netv1.Ingress
						json.Unmarshal(r.JSON, &v)
						if v.Spec.Rules[0].Host != "cyan-report.test-b.local" || v.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name != AccessService(s) {
							t.Fatal("ingress targets wrong service")
						}
					}
					if !strings.Contains(p.Jenkinsfile, "get '"+r.Kind+"' '"+r.Name+"'") {
						t.Fatal("network ownership guard missing")
					}
				}
				if HasNodePort(s) && !strings.Contains(p.Manifest, "type: NodePort") {
					t.Fatal(p.Manifest)
				}
			})
		}
	}
}
func TestExposureRejectsInvalidOrHiddenConfiguration(t *testing.T) {
	for _, change := range []func(*Spec){
		func(s *Spec) { s.Exposure = "unknown" }, func(s *Spec) { s.Service = false }, func(s *Spec) { s.Port = 0 },
		func(s *Spec) { s.IngressHost = "http://example.org/x" }, func(s *Spec) { s.IngressHost = "*.example.org" }, func(s *Spec) { s.IngressClass = "" }, func(s *Spec) { s.IngressHost = "192.0.2.10" },
		func(s *Spec) { s.IngressPath = "//example.org" }, func(s *Spec) { s.IngressPath = "/?x=y" }, func(s *Spec) { s.IngressPath = "/a#b" }, func(s *Spec) { s.TLSSecret = "foo/bar" },
		func(s *Spec) { s.Exposure = "internal" },
	} {
		s := spec()
		s.Exposure = "both"
		s.IngressClass = "traefik"
		change(&s)
		if Validate(s) == nil {
			t.Fatalf("accepted %+v", s)
		}
	}
}
