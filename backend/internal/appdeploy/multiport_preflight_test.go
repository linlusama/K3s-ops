package appdeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestManagedMavenRefreshPreservesMultipleServicePorts(t *testing.T) {
	for _, mode := range []string{"image", "dockerfile", "maven21"} {
		t.Run(mode, func(t *testing.T) {
			s := spec()
			target := Target{Kubeconfig: "/private/cluster"}
			if mode != "image" {
				s = gitSpec()
				s.BuildTemplate = mode
				target.Build = buildTarget()
			}
			plan, err := Render(s, target)
			if err != nil {
				t.Fatal(err)
			}
			raw := ConfigXML(plan)
			script, _ := PipelineScript(raw)
			script = strings.Replace(script, mavenJarCheck, "", 1)
			hits := managedNetworkFile.FindAllStringSubmatch(script, -1)
			if len(hits) == 0 {
				t.Fatal("fixture is missing network resources")
			}
			for _, hit := range hits {
				data, err := base64.StdEncoding.DecodeString(hit[2])
				if err != nil {
					t.Fatal(err)
				}
				var svc corev1.Service
				if err := json.Unmarshal(data, &svc); err != nil || svc.Kind != "Service" {
					continue
				}
				svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{Name: "executor", Port: 9999, TargetPort: intstr.FromInt32(9999), Protocol: corev1.ProtocolTCP})
				data, err = json.Marshal(svc)
				if err != nil {
					t.Fatal(err)
				}
				script = strings.Replace(script, hit[2], base64.StdEncoding.EncodeToString(data), 1)
			}
			raw, err = replacePipelineScript(raw, script)
			if err != nil {
				t.Fatal(err)
			}
			before, err := ReadManagedNetwork(raw, s)
			if err != nil {
				t.Fatal(err)
			}
			// The network editor must still refuse to flatten custom networking.
			if _, err := ReadPublishSettings(raw, s); err == nil {
				t.Fatal("custom network editor protection was removed")
			}
			next, err := UpgradeManagedMavenBuild(raw, s)
			if err != nil {
				t.Fatal("valid multiport application cannot pass release preflight:", err)
			}
			after, err := ReadManagedNetwork(next, s)
			if err != nil {
				t.Fatal(err)
			}
			if len(before) != len(after) {
				t.Fatal("network resources changed")
			}
			for i := range before {
				if !bytes.Equal(before[i].JSON, after[i].JSON) {
					t.Fatal("service or ingress was rewritten")
				}
			}
			updated, _ := PipelineScript(next)
			if mode == "maven21" {
				if !strings.Contains(updated, "K3SOPS_JAR_ENTRYPOINT_CHECK") || strings.Replace(updated, mavenJarCheck, "", 1) != script {
					t.Fatal("Maven refresh changed more than its artifact check")
				}
			} else if next != raw {
				t.Fatal("image-only or Dockerfile workflow changed during Maven preflight")
			}
			foreign := s
			foreign.Business = "foreign"
			if _, err := UpgradeManagedMavenBuild(raw, foreign); err == nil {
				t.Fatal("foreign ownership was accepted")
			}
		})
	}
}

// Optional production fixtures are read only and never submit builds or mutate Kubernetes.
func TestLiveRecommendMultiportReleasePreflight(t *testing.T) {
	folder := os.Getenv("K3SOPS_MULTIPORT_FIXTURES")
	if folder == "" {
		t.Skip("live fixtures not configured")
	}
	for _, name := range []string{"recommend-offline", "recommend-online", "observatory"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(folder, name+".job.before.xml"))
			if err != nil {
				t.Fatal(err)
			}
			spec := Spec{Namespace: "dev", Kind: "deployment", Name: name, Business: "common"}
			next, err := UpgradeManagedMavenBuild(string(raw), spec)
			if err != nil {
				t.Fatal(err)
			}
			if next != string(raw) {
				t.Fatal("live image-only pipeline was modified")
			}
		})
	}
}
