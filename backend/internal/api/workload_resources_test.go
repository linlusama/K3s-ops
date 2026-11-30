package api

import (
	"context"
	"encoding/json"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"strings"
	"testing"
	"time"
)

const resourcesPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/resources"

func TestManagedResourcePlanKeepsPendingEnvironmentAndPortOutOfCurrentPods(t *testing.T) {
	s, _, upstream, spec := publishConfigurationFixture(t, true)
	s.environmentWriter = func(string) (kubernetes.Interface, error) { return s.clientset, nil }
	live, _ := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
	live.ResourceVersion = "100"
	s.clientset.AppsV1().Deployments(spec.Namespace).Update(context.Background(), live, metav1.UpdateOptions{})
	upstream.mu.Lock()
	raw := upstream.raw
	upstream.mu.Unlock()
	settings, err := appdeploy.ReadPublishSettings(raw, spec)
	if err != nil {
		t.Fatal(err)
	}
	settings.Runtime.Port = 9090
	settings.Runtime.Env = append(settings.Runtime.Env, appdeploy.Env{Name: "PENDING_ONLY", Source: "value", Value: "not-live-yet"})
	next, _, err := appdeploy.ReplacePublishSettings(raw, spec, settings)
	if err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	upstream.raw = next
	upstream.mu.Unlock()
	state, code, err := s.readWorkloadResources(context.Background(), "admin", spec.Namespace, spec.Kind, spec.Name)
	if err != nil || code != 200 || !state.Editable {
		t.Fatal(state.Reason, code, err)
	}
	values := append([]appdeploy.ContainerResources{}, state.Containers...)
	values[0].MemoryLimit = "2Gi"
	p, code, err := s.planWorkloadResources(context.Background(), "admin", spec.Namespace, spec.Kind, spec.Name, resourceInput{Revision: state.Revision, Resources: values, Reason: "仅增加内存上限", RequestID: "managed-resource-plan-123"})
	if err != nil || code != 200 {
		t.Fatal(code, err)
	}
	c := p.template.Spec.Containers[0]
	if c.Ports[0].ContainerPort != 8080 || strings.Contains(environmentJSON(c.Env), "PENDING_ONLY") || c.Resources.Limits.Memory().String() != "2Gi" || p.annotations != nil {
		t.Fatal("unrelated pending runtime settings were applied or marked applied")
	}
	saved, err := appdeploy.ReadPublishSettings(p.next, spec)
	if err != nil || saved.Runtime.MemoryLimit != "2Gi" || saved.Runtime.Port != 9090 || !strings.Contains(environmentJSON(saved.Runtime.Env), "PENDING_ONLY") {
		t.Fatal("future release settings were lost", err)
	}
}

func resourceFixtureInput(t *testing.T, s *Server, token string) resourceInput {
	t.Helper()
	var v struct{ Data workloadResources }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", resourcesPath, "", 200)), &v)
	if !v.Data.Editable {
		t.Fatal(v.Data.Reason)
	}
	return resourceInput{Revision: v.Data.Revision, Resources: []appdeploy.ContainerResources{{Container: "app", CPURequest: "100m", CPULimit: "1", MemoryRequest: "512Mi", MemoryLimit: "2Gi"}}, Reason: "增加容器内存上限", RequestID: "resource-selftest-123"}
}

func TestResourcePreflightRejectsQuotaAndLimitRangeWithoutUpdatingPods(t *testing.T) {
	for _, kind := range []string{"quota", "limit-range"} {
		t.Run(kind, func(t *testing.T) {
			s, token, client := environmentFixture(t)
			ctx := context.Background()
			if kind == "quota" {
				client.CoreV1().ResourceQuotas("test-b").Create(ctx, &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: "memory-budget"}, Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{"limits.memory": resource.MustParse("1536Mi")}}, Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{"limits.memory": resource.MustParse("1Gi")}}}, metav1.CreateOptions{})
			} else {
				client.CoreV1().LimitRanges("test-b").Create(ctx, &corev1.LimitRange{ObjectMeta: metav1.ObjectMeta{Name: "container-ceiling"}, Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{Type: corev1.LimitTypeContainer, Max: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}}}}}, metav1.CreateOptions{})
			}
			req := resourceFixtureInput(t, s, token)
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 409)
			for _, a := range client.Actions() {
				if a.GetVerb() != "get" && a.GetVerb() != "list" {
					t.Fatal("quota failure reached a write", a)
				}
			}
		})
	}
}
func TestResourcePreviewUsesEffectiveDefaultsRatherThanVerifyingAnImpossibleEmptyRequest(t *testing.T) {
	s, token, _ := environmentFixture(t)
	req := resourceFixtureInput(t, s, token)
	req.Resources[0].CPURequest = ""
	req.Resources[0].MemoryRequest = ""
	var response struct{ Data environmentPlan }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 200)), &response)
	foundCPU, foundMemory := false, false
	for _, d := range response.Data.Differences {
		if d.Name == "CPU 申请" && d.After == "1" {
			foundCPU = true
		}
		if d.Name == "内存申请" && d.After == "2Gi" {
			foundMemory = true
		}
	}
	if !foundCPU || !foundMemory || !strings.Contains(strings.Join(response.Data.Warnings, " "), "默认值补齐") {
		t.Fatal("preview hid effective resource requests", response.Data)
	}
}
func TestResourceChangeIsScopedIdempotentAndDoesNotExposeConfiguration(t *testing.T) {
	s, token, client := environmentFixture(t)
	text := scopeCall(t, s.Router(), token, "GET", resourcesPath, "", 200)
	if strings.Contains(text, "legacy-plain-secret") || strings.Contains(text, "variables") || strings.Contains(text, "PASSWORD") {
		t.Fatal("resource read exposed environment data")
	}
	req := resourceFixtureInput(t, s, token)
	var preview struct{ Data environmentPlan }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 200)), &preview)
	req.Fingerprint = preview.Data.Fingerprint
	path := strings.TrimSuffix(resourcesPath, "resources") + "resource-changes"
	scopeCall(t, s.Router(), token, "POST", path, environmentJSON(req), 200)
	deadline := time.Now().Add(3 * time.Second)
	var job *jobstore.Job
	for time.Now().Before(deadline) {
		job, _ = s.jobs.Get(req.RequestID)
		if job != nil && job.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job == nil || job.State != jobstore.StateSucceeded {
		t.Fatal(job)
	}
	scopeCall(t, s.Router(), token, "POST", path, environmentJSON(req), 200)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	c := d.Spec.Template.Spec.Containers[0]
	if c.Resources.Limits.Memory().String() != "2Gi" || len(c.EnvFrom) != 2 || c.Env[1].Value != "legacy-plain-secret" || *d.Spec.Replicas != 1 {
		t.Fatal("resources not applied or unrelated configuration changed")
	}
	role := auth.RoleDefinition{ID: "limited", Name: "resource reader", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}
	s.auth.PutRole(role, false)
	limited, _, _ := s.auth.Login("limited", "Test-password-123")
	scopeCall(t, s.Router(), limited, "GET", resourcesPath, "", 200)
	scopeCall(t, s.Router(), limited, "POST", path, environmentJSON(req), 403)
	scopeCall(t, s.Router(), limited, "GET", "/namespaces/test-a/workloads/deployment/cyan-new-api/resources", "", 403)
	scopeCall(t, s.Router(), limited, "GET", "/namespaces/test-b/workloads/deployment/gold-api/resources", "", 403)
	role.Permissions = append(role.Permissions, "applications.configure", "pods.restart", "jenkins.read", "jenkins.trigger")
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	var scoped struct{ Data workloadResources }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), limited, "GET", resourcesPath, "", 200)), &scoped)
	req.Revision = scoped.Data.Revision
	req.Resources[0].MemoryLimit = "3Gi"
	req.RequestID = "resource-scoped-write-123"
	scopeCall(t, s.Router(), limited, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), 200)
}
func TestResourcePreviewRejectsInvalidStaleAndFrozenRequests(t *testing.T) {
	for _, mode := range []string{"stale", "request-over-limit", "wrong-container", "duplicate", "frozen"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := environmentFixture(t)
			req := resourceFixtureInput(t, s, token)
			status := 400
			switch mode {
			case "stale":
				req.Revision = "stale"
				status = 409
			case "request-over-limit":
				req.Resources[0].MemoryRequest = "3Gi"
			case "wrong-container":
				req.Resources[0].Container = "foreign"
			case "duplicate":
				req.Resources = append(req.Resources, req.Resources[0])
			case "frozen":
				s.reg.SetState("test", "frozen")
				status = 403
			}
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", strings.TrimSuffix(resourcesPath, "resources")+"resource-plans", environmentJSON(req), status)
			for _, a := range client.Actions() {
				if a.GetVerb() != "get" && a.GetVerb() != "list" {
					t.Fatal("invalid preview attempted a mutation", a)
				}
			}
		})
	}
}
