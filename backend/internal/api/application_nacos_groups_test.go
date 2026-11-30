package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/nacos"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func sharedNacosFixturePolicy(t *testing.T) {
	t.Helper()
	profiles := applicationNacosProfiles()
	p := profiles["test-b-cyan"]
	p.DiscoveryGroup = "SAMPLE_SHOP_GROUP"
	p.MetadataGroup = "K3SOPS_RPC_GOLD"
	p.MetadataType = "local"
	profiles["test-b-cyan"] = p
	raw, _ := json.Marshal(profiles)
	t.Setenv("K3SOPS_APPNACOS_PROFILES", string(raw))
}

func TestSharedNacosPolicyOnlySharesTechnicalWritesAndKeepsBusinessConfigurationReadOnly(t *testing.T) {
	s, _, state := deploymentNacosFixture(t)
	sharedNacosFixturePolicy(t)
	target, status, err := s.deploymentNacosTarget(context.Background(), boundNacosSpec())
	if err != nil || status != 200 {
		t.Fatal(status, err)
	}
	if target.Group != "SAMPLE_COURSE_GROUP" || target.DiscoveryGroup != "SAMPLE_SHOP_GROUP" || target.MetadataGroup != "K3SOPS_RPC_GOLD" || target.MetadataType != "local" {
		t.Fatal("Resolved domains wrong", target)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	found := map[string]string{}
	for _, grant := range state.permissions {
		found[grant.Resource] = grant.Action
		if !strings.HasPrefix(grant.Resource, "test-b:") {
			t.Fatal("Foreign tenant permission", grant)
		}
		if grant.Resource == "test-b:SAMPLE_SHOP_GROUP:config/*" {
			t.Fatal("Shared discovery exposed business configuration")
		}
	}
	for resource, action := range map[string]string{"test-b:SAMPLE_COURSE_GROUP:config/*": "r", "test-b:COMMON_GROUP:config/*": "r", "test-b:SAMPLE_SHOP_GROUP:naming/*": "rw", "test-b:K3SOPS_RPC_GOLD:config/*": "rw", "test-b:mapping:config/*": "rw"} {
		if found[resource] != action {
			t.Fatal("Wrong scoped grant", resource, found[resource])
		}
	}
}

func TestNacosVerificationUsesNewPolicyButHonorsLegacyRegistrationSnapshots(t *testing.T) {
	s, _, state := deploymentNacosFixture(t)
	spec := boundNacosSpec()
	legacy, _, err := s.deploymentNacosTarget(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	sharedNacosFixturePolicy(t)
	current, _, err := s.deploymentNacosTarget(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.clientset.CoreV1().Pods("test-b").Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "shared-registration", Namespace: "test-b", Labels: map[string]string{"app": "report"}}, Status: corev1.PodStatus{PodIP: "10.42.3.100", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	state.mu.Lock()
	state.hosts = []nacos.NamingInstance{{IP: "10.42.3.100", Port: int(spec.Port), Healthy: true, Enabled: true}}
	state.mu.Unlock()
	for _, test := range []struct {
		target *appdeploy.NacosTarget
		group  string
	}{{legacy, "SAMPLE_COURSE_GROUP"}, {current, "SAMPLE_SHOP_GROUP"}} {
		job := &jobstore.Job{Namespace: "test-b", Params: map[string]any{"business": "cyan", "replicas": 1, "port": int(spec.Port), "nacos": appdeploy.NacosMetadata(spec, test.target)}}
		if ok, message := s.verifyApplicationNacos(context.Background(), job, "app=report"); !ok {
			t.Fatal(message)
		}
		state.mu.Lock()
		query := state.namingQueries[len(state.namingQueries)-1]
		state.mu.Unlock()
		if query["group"] != test.group || query["tenant"] != "test-b" {
			t.Fatal("Runtime checked another group/environment", query)
		}
	}
}

func TestNacosPolicyCannotTurnBusinessConfigurationIntoWritableMetadata(t *testing.T) {
	for _, metadata := range []string{"SAMPLE_SHOP_GROUP", "COMMON_GROUP", "test-b:*:config/*"} {
		p := applicationNacosProfile{Business: "cyan", Namespace: "test-b", Tenant: "test-b", Group: "SAMPLE_COURSE_GROUP", DiscoveryGroup: "SAMPLE_SHOP_GROUP", MetadataGroup: metadata, ConfigGroups: []string{"SAMPLE_COURSE_GROUP", "COMMON_GROUP"}}
		if _, _, err := applicationNacosPermissions(p, "cyan-api"); err == nil {
			t.Fatal("Business/foreign group accepted as metadata", metadata)
		}
	}
}
