package appdeploy

import (
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNetworkResourcesCarryExplicitApplicationType(t *testing.T) {
	for _, kind := range []string{"deployment", "statefulset"} {
		for _, applicationType := range []string{"frontend", "backend", ""} {
			t.Run(kind+"/"+applicationType, func(t *testing.T) {
				s := spec()
				s.Kind, s.ApplicationType, s.Service, s.Exposure = kind, applicationType, true, "both"
				s.Port, s.IngressClass = 80, "traefik"
				for _, resource := range NetworkResources(s) {
					var object struct {
						Metadata metav1.ObjectMeta `json:"metadata"`
					}
					if err := json.Unmarshal(resource.JSON, &object); err != nil {
						t.Fatal(err)
					}
					if object.Metadata.Labels[ApplicationTypeLabel] != applicationType {
						t.Fatalf("%s/%s lost type %q: %v", resource.Kind, resource.Name, applicationType, object.Metadata.Labels)
					}
				}
			})
		}
	}
}
