package appdeploy

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"strings"
	"testing"
)

func TestResourceEditValidatesUnitsAndRetainsOtherResourceKinds(t *testing.T) {
	original := corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("512Mi"), corev1.ResourceEphemeralStorage: resource.MustParse("1Gi")}, Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi"), "example.com/device": resource.MustParse("1")}}
	next, err := ApplyContainerResources(original, ContainerResources{CPURequest: "100m", CPULimit: "1", MemoryRequest: "512Mi", MemoryLimit: "2Gi"})
	if err != nil || next.Limits.Memory().String() != "2Gi" || next.Requests.StorageEphemeral().String() != "1Gi" || next.Limits.Name("example.com/device", resource.DecimalSI).String() != "1" {
		t.Fatal(next, err)
	}
	if original.Limits.Memory().String() != "1Gi" {
		t.Fatal("modified original")
	}
	for _, bad := range []ContainerResources{{CPURequest: "0.0001"}, {CPULimit: "33"}, {MemoryLimit: "65Gi"}, {MemoryLimit: "1m"}, {MemoryRequest: "2Gi", MemoryLimit: "1Gi"}, {CPURequest: "2", CPULimit: "1"}, {MemoryLimit: "-1Gi"}, {MemoryLimit: "2g"}} {
		if _, err := ApplyContainerResources(original, bad); err == nil {
			t.Fatalf("unsafe resource values accepted: %+v", bad)
		}
	}
}
func TestManagedResourceEditRetainsPendingEnvironmentAndFutureReleaseDefaults(t *testing.T) {
	spec, pipeline := publishFixture(t)
	raw, _ := ReadManagedManifest(pipeline, spec)
	settings, _ := ReadRuntimeSettings(raw)
	settings.Env = append(settings.Env, Env{Name: "PENDING_VALUE", Source: "value", Value: "keep-pending"})
	settings.Port = 9090
	pending, err := UpdateRuntimeManifest(raw, spec, *settings)
	if err != nil {
		t.Fatal(err)
	}
	_, pod, _ := readRuntimeDoc(raw)
	next, err := UpdateManagedResources(pending, spec, []ContainerResources{{Container: pod.Containers[0].Name, CPURequest: "100m", CPULimit: "1", MemoryRequest: "512Mi", MemoryLimit: "2Gi"}})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := ReadRuntimeSettings(next)
	if result.MemoryLimit != "2Gi" || result.Port != 9090 || !strings.Contains(string(next), "keep-pending") || !strings.Contains(string(next), "memoryLimit") {
		t.Fatal("pending settings or owned resource field lost", string(next))
	}
	updated, err := ReplaceManagedManifest(pipeline, spec, next)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadManagedManifest(updated, spec)
	if err != nil || Hash(manifest) != Hash(next) {
		t.Fatal("future Jenkins deployment differs", err)
	}
}
