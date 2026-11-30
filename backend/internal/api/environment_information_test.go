package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/registry"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func informationState(t *testing.T, s *Server, token, path string) environmentInformation {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "GET", path, "", 200)
	var result struct{ Data environmentInformation }
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}
func TestEnvironmentAndNamespaceInformationEditing(t *testing.T) {
	s, limited, _ := deploymentFixture(t)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	path := "/clusters/test/environments/test/information"
	state := informationState(t, s, admin, path)
	scopeCall(t, s.Router(), limited, "GET", path, "", 403)
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]any{"displayName": "业务联调", "owner": "研发组", "description": "业务说明", "revision": state.Revision, "id": "renamed", "namespaces": []string{"elsewhere"}}), 200)
	e, _ := s.reg.EnvironmentByID("test")
	if e.Name != "业务联调" || e.Owner != "研发组" || e.Description != "业务说明" || s.reg.ResolveNamespace("test-b") != "test" || s.reg.ResolveNamespace("elsewhere") != registry.UnassignedID {
		t.Fatal("identity or namespace mapping changed", e)
	}
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"displayName": "旧页面", "revision": state.Revision}), 409)
	nsPath := "/clusters/test/namespace-information/test-b"
	ns := informationState(t, s, admin, nsPath)
	scopeCall(t, s.Router(), limited, "PUT", nsPath, managementJSON(map[string]string{"displayName": "越权", "environmentId": "test", "revision": ns.Revision}), 403)
	scopeCall(t, s.Router(), admin, "PUT", nsPath, managementJSON(map[string]string{"displayName": "业务 B", "owner": "测试组", "description": "测试工作负载", "environmentId": "test", "revision": ns.Revision}), 200)
	body := scopeCall(t, s.Router(), admin, "GET", "/namespaces?environmentId=test", "", 200)
	if !strings.Contains(body, "业务 B") || !strings.Contains(body, "测试组") || !strings.Contains(body, "业务联调") {
		t.Fatal("edited metadata missing from namespace list", body)
	}
	if s.reg.ResolveNamespace("test-b") != "test" {
		t.Fatal("metadata edit changed environment")
	}
	for _, a := range s.clientset.(*fake.Clientset).Actions() {
		if a.GetVerb() != "get" {
			t.Fatal("information edit changed Kubernetes", a.GetVerb())
		}
	}
}
func TestNamespaceAssignmentAndBusyProtection(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	s.clientset.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default", UID: "namespace-default"}}, metav1.CreateOptions{})
	path := "/clusters/test/namespace-information/default"
	state := informationState(t, s, admin, path)
	s.jobs.Create(&jobstore.Job{ID: "busy-namespace", Type: "application-create", Namespace: "default", Target: "deployment/app"})
	request := managementJSON(map[string]string{"displayName": "默认工具", "environmentId": "test", "revision": state.Revision})
	scopeCall(t, s.Router(), admin, "PUT", path, request, 409)
	if s.reg.ResolveNamespace("default") != registry.UnassignedID {
		t.Fatal("busy namespace moved")
	}
	s.jobs.SetState("busy-namespace", jobstore.StateSucceeded, "")
	scopeCall(t, s.Router(), admin, "PUT", path, request, 200)
	if s.reg.ResolveNamespace("default") != "test" || s.reg.NamespaceMetadata("default").DisplayName != "默认工具" {
		t.Fatal("assignment not saved")
	}
	state = informationState(t, s, admin, path)
	scopeCall(t, s.Router(), admin, "PUT", path, managementJSON(map[string]string{"displayName": "默认工具", "environmentId": "missing", "revision": state.Revision}), 400)
	scopeCall(t, s.Router(), admin, "GET", "/clusters/test/namespace-information/missing", "", 404)
	protected := informationState(t, s, admin, "/clusters/test/namespace-information/kube-system")
	if !protected.AssignmentLocked {
		t.Fatal("system namespace assignment editable")
	}
	scopeCall(t, s.Router(), admin, "PUT", "/clusters/test/namespace-information/kube-system", managementJSON(map[string]string{"environmentId": "test", "revision": protected.Revision}), 400)
}
