package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestApplicationCreationUsesScopedEnvironmentDefaults(t *testing.T) {
	s, token, upstream := deploymentNacosFixture(t)
	upstream.content = "datasource:\n  url: jdbc:mysql://${DB_HOST}:${DB_PORT}/fixture\n"
	t.Setenv("K3SOPS_APPDEPLOY_ENV_DEFAULTS", `{
		"test-b": [
			{"name":"DB_HOST","source":"configmap","resource":"endpoints","key":"mysql-host"},
			{"name":"DB_PORT","source":"value","value":"3306"},
			{"name":"MQ_ACCESS_KEY_SECRET","source":"secret","resource":"app-mq","key":"secret"}
		],
		"dev": [{"name":"DB_HOST","source":"value","value":"mysql.dev.svc.cluster.local"}]
	}`)
	ctx := context.Background()
	core := s.clientset.CoreV1()
	_, err := core.ConfigMaps("test-b").Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "endpoints"},
		Data:       map[string]string{"mysql-host": "mysql.test-b.svc.cluster.local"},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = core.Secrets("test-b").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "app-mq"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"secret": []byte("private-mq-fixture")},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/clusters/test/application-deployments"
	router := s.Router()
	options := scopeCall(t, router, token, "GET", path+"/options", "", 200)
	if !strings.Contains(options, "MQ_ACCESS_KEY_SECRET") || strings.Contains(options, "mysql.dev.svc.cluster.local") || strings.Contains(options, "private-mq-fixture") {
		t.Fatal("Options must only expose scoped default definitions")
	}
	spec := boundNacosSpec()
	spec.Nacos.Profile = ""
	spec.Nacos.Configs[0].Group = ""
	spec.Env = append(spec.Env,
		appdeploy.Env{Name: "DB_HOST", Source: "value"},
		appdeploy.Env{Name: "DB_PORT", Source: "value", Value: "3307"},
	)
	plan := applicationPlan(t, s, token, spec)
	for _, expected := range []string{"name: NACOS_CONFIG_DATA_ID", "name: NACOS_DISCOVERY_PASSWORD", "name: app-mq", "value: \"3307\""} {
		if !strings.Contains(plan.Manifest, expected) {
			t.Fatal("Missing generated field or explicit override", expected)
		}
	}
	if len(plan.EnvironmentDefaults) != 2 || strings.Contains(plan.Manifest, "private-mq-fixture") ||
		strings.Contains(plan.Manifest, "middleware-optional-env") || strings.Contains(plan.Manifest, "DB_PASSWORD") ||
		plan.Nacos.Binding.Configs[0].Group != "SAMPLE_COURSE_GROUP" || plan.Nacos.Target.Tenant != "test-b" {
		t.Fatal("Plan must use nonempty environment references and business-scoped Nacos settings")
	}
	manifest, err := appdeploy.ReadManagedManifest(appdeploy.ConfigXML(plan), spec)
	if err != nil {
		t.Fatal(err)
	}
	rebound, err := appdeploy.UpdateNacosManifest(manifest, plan.Spec, &plan.Nacos.Target)
	if err != nil || !strings.Contains(string(rebound), "app-mq") || strings.Contains(string(rebound), "middleware-optional-env") {
		t.Fatal("Refreshing Nacos must preserve inherited values without generating blank variables", err)
	}
	frontend := newApplicationSpec()
	frontend.ApplicationType = "frontend"
	plan = applicationPlan(t, s, token, frontend)
	if len(plan.EnvironmentDefaults) != 0 || strings.Contains(plan.Manifest, "app-mq") {
		t.Fatal("Frontend must not receive backend middleware credentials")
	}
	if err := core.Secrets("test-b").Delete(ctx, "app-mq", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(spec)
	failed := scopeCall(t, router, token, "POST", path+"/plans", string(payload), 409)
	if !strings.Contains(failed, "MQ_ACCESS_KEY_SECRET") {
		t.Fatal("Missing configured default was silently injected")
	}
}

func TestApplicationDefaultsRejectSharedDatabaseCredentialsAndLiteralPasswords(t *testing.T) {
	for _, field := range []appdeploy.Env{
		{Name: "DB_PASSWORD", Source: "secret", Resource: "mysql-root", Key: "password"},
		{Name: "ES_PASSWORD", Source: "configmap", Resource: "endpoints", Key: "password"},
		{Name: "MQ_ACCESS_KEY_SECRET", Source: "value", Value: "secret"},
		{Name: "REDIS_HOST", Source: "value", Value: "   "},
		{Name: "NACOS_USERNAME", Source: "secret", Resource: "shared-admin", Key: "username"},
	} {
		if validApplicationEnvironmentDefault(field) {
			t.Fatal("Inappropriate namespace default accepted", field.Name)
		}
	}
}

func TestApplicationCreationRequiresNacosChoiceForConfiguredBusiness(t *testing.T) {
	s, token, _ := deploymentNacosFixture(t)
	const deployments = "/clusters/test/application-deployments"
	router := s.Router()
	spec := newApplicationSpec()
	encode := func(value any) string {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	assertMissingChoice := func(body string) {
		t.Helper()
		if !strings.Contains(body, "Nacos Data ID") {
			t.Fatal("The response did not explain the missing Nacos choice")
		}
	}
	assertMissingChoice(scopeCall(t, router, token, "POST", deployments+"/plans", encode(spec), 409))
	submit := deploymentSubmit{Spec: spec, RequestID: "missing-nacos-binding-qa", Publish: true}
	assertMissingChoice(scopeCall(t, router, token, "POST", deployments, encode(submit), 409))
	if _, found := s.jobs.Get(submit.RequestID); found {
		t.Fatal("An incomplete create request started a deployment task")
	}

	spec.NacosDisabled = true
	plan := applicationPlan(t, s, token, spec)
	if plan.Nacos != nil || strings.Contains(plan.Manifest, "name: SPRING_CONFIG_IMPORT") {
		t.Fatal("The application explicitly chose to manage configuration itself")
	}
	spec.Nacos = boundNacosSpec().Nacos
	scopeCall(t, router, token, "POST", deployments+"/plans", encode(spec), 400)
}
