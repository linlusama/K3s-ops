package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRuntimePublishEditsPersistAndDeferNetworkUntilRelease(t *testing.T) {
	s, token, upstream, spec := publishConfigurationFixture(t, true)
	state := readPublishFixture(t, s, token)
	req := applicationPublishInput{Settings: state.Settings, Reason: "调整运行参数与端口", RequestID: "runtime-settings-save-123"}
	req.Settings.Runtime.Replicas = 2
	req.Settings.Runtime.Port = 9090
	req.Settings.Runtime.CPURequest = "0.25"
	req.Settings.Runtime.MemoryLimit = "1Gi"
	req.Settings.Runtime.ReadinessMode = "http"
	req.Settings.Runtime.ReadinessPath = "/ready"
	req.Settings.Runtime.Env = append(req.Settings.Runtime.Env, appdeploy.Env{Name: "FEATURE_FLAG", Source: "value", Value: "private-new-value"})
	p := publishPreview(t, s, token, req)
	if !p.RuntimeChanged || p.ApplyNetwork || !p.NetworkChanged {
		t.Fatal("runtime and port update must be deferred together", p)
	}
	req.Fingerprint = p.Fingerprint
	j := publishSubmit(t, s, token, req)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j)
	}
	b, _ := json.Marshal(j)
	if strings.Contains(string(b), "private-new-value") {
		t.Fatal("environment value leaked into task history")
	}
	live, err := s.clientset.AppsV1().Deployments(spec.Namespace).Get(context.Background(), spec.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if *live.Spec.Replicas != 1 || live.Spec.Template.Spec.Containers[0].Ports[0].ContainerPort != 8080 {
		t.Fatal("saving silently changed running pods")
	}
	upstream.mu.Lock()
	next := upstream.raw
	upstream.mu.Unlock()
	read, err := appdeploy.ReadPublishSettings(next, spec)
	if err != nil {
		t.Fatal(err)
	}
	if read.Runtime.Port != 9090 || read.Runtime.Replicas != 2 || read.Runtime.CPURequest != "250m" {
		t.Fatal("new runtime values were not persisted", read.Runtime)
	}
	readback := readPublishFixture(t, s, token)
	if !readback.RuntimePending || readback.Settings.Runtime.Port != 9090 {
		t.Fatal("saved draft did not roundtrip or was not marked pending", readback)
	}
}
func TestRuntimeEnvReadPermissionAndInvalidReferencesFailClosed(t *testing.T) {
	s, token, _, _ := publishConfigurationFixture(t, false)
	state := readPublishFixture(t, s, token)
	perms := []string{"page.applications", "page.operations", "applications.configure", "jenkins.read", "jenkins.trigger"}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "发布配置管理员", Permissions: perms, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	body := scopeCall(t, s.Router(), token, "GET", publishConfigPath, "", 200)
	if strings.Contains(body, `"value":"test"`) {
		t.Fatal("inline environment value leaked without read permission")
	}
	var response struct {
		Data applicationPublishConfiguration
	}
	_ = json.Unmarshal([]byte(body), &response)
	if response.Data.EnvValuesReadable {
		t.Fatal("missing permission not reflected")
	}
	req := applicationPublishInput{Settings: response.Data.Settings, Reason: "仅修改副本数量"}
	req.Settings.Runtime.Replicas = 2
	p := publishPreview(t, s, token, req)
	if p.After.Runtime.Env[0].Value != "" {
		t.Fatal("preview revealed environment value")
	}
	req.Settings.Runtime.Env = append(req.Settings.Runtime.Env, appdeploy.Env{Name: "NEW", Source: "value", Value: "secret"})
	raw, _ := json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(raw), 403)
	state.Settings.Runtime.Port = 70000
	raw, _ = json.Marshal(applicationPublishInput{Settings: state.Settings, Reason: "无效参数"})
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(raw), 403)
}
