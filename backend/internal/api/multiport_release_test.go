package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestManagedReleaseAcceptsMultiportServiceWithoutRewritingNetwork(t *testing.T) {
	for _, bound := range []bool{false, true} {
		t.Run(map[bool]string{false: "image-only", true: "nacos-bound"}[bound], func(t *testing.T) {
			var s *Server
			var j *configurationFixtureState
			var entry catalog.Entry
			spec := newApplicationSpec()
			if bound {
				s, j, _, entry = oldNacosPipelineFixture(t)
				spec = boundNacosSpec()
			} else {
				s, _, j, _ = configurationFixture(t, true)
				entry = catalog.Entry{Namespace: spec.Namespace, Kind: spec.Kind, Name: spec.Name, BusinessGroup: spec.Business, JenkinsJob: appdeploy.JobPath(spec)}
			}
			script, err := appdeploy.PipelineScript(j.raw)
			if err != nil {
				t.Fatal(err)
			}
			pattern := regexp.MustCompile("writeFile file:'network-0\\.b64', text:'([^']+)'")
			hit := pattern.FindStringSubmatch(script)
			if len(hit) != 2 {
				t.Fatal("missing service fixture")
			}
			data, err := base64.StdEncoding.DecodeString(hit[1])
			if err != nil {
				t.Fatal(err)
			}
			var service corev1.Service
			if err = json.Unmarshal(data, &service); err != nil {
				t.Fatal(err)
			}
			service.Spec.Ports = append(service.Spec.Ports, corev1.ServicePort{Name: "executor", Port: 9999, TargetPort: intstr.FromInt32(9999), Protocol: corev1.ProtocolTCP})
			data, err = json.Marshal(service)
			if err != nil {
				t.Fatal(err)
			}
			j.raw = strings.Replace(j.raw, hit[1], base64.StdEncoding.EncodeToString(data), 1)
			before, err := appdeploy.ReadManagedNetwork(j.raw, spec)
			if err != nil {
				t.Fatal(err)
			}
			workload, err := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.prepareManagedRelease(context.Background(), entry, entry.JenkinsJob, false); err != nil {
				t.Fatal(err)
			}
			after, err := appdeploy.ReadManagedNetwork(j.raw, spec)
			if err != nil {
				t.Fatal(err)
			}
			if len(before) != len(after) {
				t.Fatal("network resources changed")
			}
			for i := range before {
				if !bytes.Equal(before[i].JSON, after[i].JSON) {
					t.Fatal("network resource was rewritten")
				}
			}
			live, err := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(workload.Spec, live.Spec) || j.builds != 0 {
				t.Fatal("preflight changed a workload or triggered a build")
			}
		})
	}
}
