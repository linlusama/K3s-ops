package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestDeploymentEnvironmentRequirementsAndPreflight(t *testing.T) {
	s, limited, upstream := deploymentNacosFixture(t)
	upstream.content = "required:\n  - ${DB_JDBC_URL}\n  - ${DB_USERNAME}\n  - ${DB_PASSWORD}\n  - ${DB_WITH_DEFAULT:private-config-marker}\n"
	spec := boundNacosSpec()
	spec.Nacos.FileExtension = "properties" // An explicit .yaml suffix takes precedence.
	router := s.Router()
	const deployments = "/clusters/test/application-deployments"
	required := []string{"DB_JDBC_URL", "DB_PASSWORD", "DB_USERNAME"}
	encode := func(v any) string {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	body := scopeCall(t, router, limited, "POST", deployments+"/environment-requirements", encode(spec), 200)
	var read struct {
		Data struct {
			Required []string `json:"required"`
		}
	}
	if err := json.Unmarshal([]byte(body), &read); err != nil || !slices.Equal(read.Data.Required, required) || strings.Contains(body, "private-config-marker") {
		t.Fatal("Inspection must return only the required names", body, err)
	}
	upstream.mu.Lock()
	unchanged := len(upstream.permissions) == 0 && len(upstream.metadataSpaces) == 0
	upstream.mu.Unlock()
	if !unchanged {
		t.Fatal("Reading requirements changed Nacos grants or namespaces")
	}
	outsideScope := spec
	outsideScope.Namespace = "dev"
	scopeCall(t, router, limited, "POST", deployments+"/environment-requirements", encode(outsideScope), 403)
	foreignGroup := boundNacosSpec()
	foreignGroup.Nacos.Configs[0].Group = "SAMPLE_SHOP_GROUP"
	scopeCall(t, router, limited, "POST", deployments+"/environment-requirements", encode(foreignGroup), 403)

	body = scopeCall(t, router, limited, "POST", deployments+"/plans", encode(spec), 409)
	var failure ErrorBody
	if err := json.Unmarshal([]byte(body), &failure); err != nil || !slices.Equal(failure.Error.MissingEnvironment, required) {
		t.Fatal("Missing variables should be identified for the form", body, err)
	}

	admin, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	secrets := s.clientset.CoreV1().Secrets(spec.Namespace)
	database, err := secrets.Create(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "database-auth", Namespace: spec.Namespace},
		Data: map[string][]byte{
			"jdbc-url": []byte("jdbc:mysql://mysql.test-b.svc.cluster.local:3306/app"),
			"username": []byte("example-user"),
			"password": []byte("private-database-fixture"),
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"jdbc-url", "password", "username"} {
		spec.Env = append(spec.Env, appdeploy.Env{Name: required[i], Source: "secret", Resource: database.Name, Key: key})
	}
	plan := applicationPlan(t, s, admin, spec)
	if !strings.Contains(plan.Manifest, database.Name) || strings.Contains(plan.Manifest, "private-database-fixture") || !slices.Equal(plan.Nacos.Target.RequiredEnv, required) {
		t.Fatal("The creation plan must preserve verified references")
	}

	// A reference that becomes empty after preview must still block creation.
	database.Data["password"] = []byte("")
	if _, err := secrets.Update(context.Background(), database, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	submit := deploymentSubmit{Spec: spec, Fingerprint: plan.Fingerprint, RequestID: "database-env-regression-123", Publish: true}
	body = scopeCall(t, router, admin, "POST", deployments, encode(submit), 409)
	if err := json.Unmarshal([]byte(body), &failure); err != nil || !slices.Equal(failure.Error.MissingEnvironment, []string{"DB_PASSWORD"}) {
		t.Fatal("Submission must recheck references and identify the invalid field", body, err)
	}
}

func TestNacosPreflightRejectsDatabaseVariablesWithoutProvidingCredentials(t *testing.T) {
	s, _, upstream := deploymentNacosFixture(t)
	upstream.content = "spring:\n  datasource:\n    url: ${DB_JDBC_URL}\n    username: ${DB_USERNAME}\n    password: ${DB_PASSWORD}\n"
	spec := boundNacosSpec()
	_, status, err := s.deploymentNacosTarget(context.Background(), spec)
	if status != 409 || err == nil || !strings.Contains(err.Error(), "DB_JDBC_URL") || !strings.Contains(err.Error(), "DB_PASSWORD") {
		t.Fatal("Application creation allowed an unconfigured database", status, err)
	}
	_, err = s.clientset.CoreV1().Secrets(spec.Namespace).Create(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "database-auth", Namespace: spec.Namespace},
		Data:       map[string][]byte{"password": []byte("private-database-password")},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	spec.Env = []appdeploy.Env{
		{Name: "DB_HOST", Source: "value", Value: "mysql.test-b.svc.cluster.local"},
		{Name: "DB_JDBC_URL", Source: "value", Value: "jdbc:mysql://$(DB_HOST):3306/app"},
		{Name: "DB_USERNAME", Source: "value", Value: "application"},
		{Name: "DB_PASSWORD", Source: "secret", Resource: "database-auth", Key: "password"},
	}
	target, status, err := s.deploymentNacosTarget(context.Background(), spec)
	if err != nil || status != 200 || len(target.RequiredEnv) != 3 {
		t.Fatal("Valid database configuration rejected", status, err)
	}
	public, _ := json.Marshal(target)
	if strings.Contains(string(public), "private-database-password") {
		t.Fatal("Database credential escaped into a publish plan")
	}
	for _, modify := range []func(*appdeploy.Spec){
		func(spec *appdeploy.Spec) { spec.Env[0].Value = "" },
		func(spec *appdeploy.Spec) { spec.Env[3].Key = "missing-key" },
		func(spec *appdeploy.Spec) { spec.Env[3].Resource = "missing-secret" },
		func(spec *appdeploy.Spec) {
			spec.Env[0].Source, spec.Env[0].Resource, spec.Env[0].Key = "configmap", "middleware-optional-env", "DB_HOST"
		},
	} {
		broken := spec
		broken.Env = append([]appdeploy.Env{}, spec.Env...)
		modify(&broken)
		_, status, err := s.deploymentNacosTarget(context.Background(), broken)
		if status != 409 || err == nil || strings.Contains(err.Error(), "private-database-password") {
			t.Fatal("Missing reference or unresolved alias was accepted", status, err)
		}
	}
}
