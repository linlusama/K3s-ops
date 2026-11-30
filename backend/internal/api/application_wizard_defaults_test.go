package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestWizardDevPlatformDefaultAndDatabasePresets(t *testing.T) {
	s, limited, upstream := deploymentNacosFixture(t)
	ctx := context.Background()
	admin, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	allCapabilities := []string{}
	for _, capability := range auth.Capabilities() {
		allCapabilities = append(allCapabilities, capability.ID)
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "Cyan", Permissions: allCapabilities,
		Scope: &auth.DataScope{Namespaces: []string{"dev", "test-b"}, Businesses: []string{"cyan"}},
	}, false); err != nil {
		t.Fatal(err)
	}
	encode := func(value any) string {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	profiles := applicationNacosProfiles()
	dev := profiles["test-b-cyan"]
	dev.Namespace, dev.Tenant, dev.Secret, dev.DiscoveryGroup = "dev", "dev", "dev-cyan", "DEV_SERVICES"
	owner := dev
	owner.Business, owner.Group, owner.Secret = "platform", "PLATFORM_GROUP", "dev-platform"
	owner.ConfigGroups = []string{"PLATFORM_GROUP"}
	profiles["dev-cyan"], profiles["dev-platform"] = dev, owner
	t.Setenv("K3SOPS_APPNACOS_PROFILES", encode(profiles))
	for _, profile := range []applicationNacosProfile{dev, owner} {
		_, err := s.clientset.CoreV1().Secrets("dev").Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: profile.Secret, Labels: map[string]string{
				"k3s-ops.io/purpose": "nacos-application", "k3s-ops.io/business": profile.Business,
			}, Annotations: map[string]string{
				"k3s-ops.io/nacos-instance": profile.Instance, "k3s-ops.io/nacos-tenant": profile.Tenant,
				"k3s-ops.io/nacos-group": profile.Group,
			}},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{"username": []byte("k3sops_dev_" + profile.Business), "password": []byte("private-app-password")},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	for namespace, name := range map[string]string{"dev": "dev-mysql-auth", "test-b": "mysql-shopapp-auth"} {
		_, err := s.clientset.CoreV1().Secrets(namespace).Create(ctx, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name}, Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{"root-password": []byte("private-database-fixture")},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("K3SOPS_APPDEPLOY_ENV_DEFAULTS", `{
		"dev":[{"name":"DB_HOST","source":"value","value":"mysql.dev.svc.cluster.local"},{"name":"DB_PORT","source":"value","value":"3306"}],
		"test-b":[{"name":"DB_HOST","source":"value","value":"mysql-test-b.test-b.svc.cluster.local"},{"name":"DB_PORT","source":"value","value":"3306"}]
	}`)
	t.Setenv("K3SOPS_APPDEPLOY_DB_PRESETS", `{
		"dev":{"username":"application","passwordSecret":"dev-mysql-auth","passwordKey":"root-password"},
		"test-b":{"username":"application","passwordSecret":"mysql-shopapp-auth","passwordKey":"root-password"}
	}`)
	upstream.metadataSpaces = []map[string]string{{"namespace": "dev", "namespaceShowName": "dev"}}
	upstream.content = "datasource:\n  url: ${DB_JDBC_URL}\n  username: ${DB_USERNAME}\n  password: ${DB_PASSWORD}\nredis: ${REDIS_HOST}\n"
	const deployments = "/clusters/test/application-deployments"
	router := s.Router()
	options := scopeCall(t, router, admin, "GET", deployments+"/options", "", 200)
	var defaults struct {
		Data struct {
			NacosProfiles []struct {
				ID, DefaultConfigGroup string
				ConfigGroups           []string
			}
		}
	}
	if err := json.Unmarshal([]byte(options), &defaults); err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{}
	for _, profile := range defaults.Data.NacosProfiles {
		groups[profile.ID] = profile.DefaultConfigGroup
		if profile.ID == "dev-cyan" && !slices.Contains(profile.ConfigGroups, "PLATFORM_GROUP") {
			t.Fatal("the default must be present in the dropdown")
		}
	}
	if groups["dev-cyan"] != "PLATFORM_GROUP" || groups["test-b-cyan"] != "SAMPLE_COURSE_GROUP" {
		t.Fatal("wrong environment default groups", groups)
	}

	devSpec := boundNacosSpec()
	devSpec.Namespace, devSpec.Nacos.Profile, devSpec.Nacos.Configs[0].Group = "dev", "dev-cyan", "PLATFORM_GROUP"
	scopeCall(t, router, limited, "POST", deployments+"/environment-requirements", encode(devSpec), 403)
	for _, row := range []struct {
		spec         appdeploy.Spec
		secret, jdbc string
	}{
		{devSpec, "dev-mysql-auth", "jdbc:mysql://mysql.dev.svc.cluster.local:3306/"},
		{boundNacosSpec(), "mysql-shopapp-auth", "jdbc:mysql://mysql-test-b.test-b.svc.cluster.local:3306/"},
	} {
		body := scopeCall(t, router, admin, "POST", deployments+"/environment-requirements", encode(row.spec), 200)
		var got struct {
			Data struct {
				Required       []string
				DatabasePreset *applicationDatabasePreset
			}
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if got.Data.DatabasePreset == nil || got.Data.DatabasePreset.JDBCPrefix != row.jdbc ||
			got.Data.DatabasePreset.PasswordSecret != row.secret || got.Data.DatabasePreset.PasswordKey != "root-password" ||
			got.Data.DatabasePreset.Username != "application" || strings.Contains(body, "private-database-fixture") ||
			!slices.Equal(got.Data.Required, []string{"DB_JDBC_URL", "DB_PASSWORD", "DB_USERNAME"}) {
			t.Fatal("wrong namespace connection, missing vars or unmasked Secret")
		}
	}
	body := scopeCall(t, router, limited, "POST", deployments+"/environment-requirements", encode(boundNacosSpec()), 200)
	if !strings.Contains(body, `"databasePreset":null`) {
		t.Fatal("restricted user received a Database Secret reference that cannot be bound")
	}
	upstream.mu.Lock()
	readOnly := len(upstream.permissions) == 0
	upstream.mu.Unlock()
	if !readOnly {
		t.Fatal("inspection should not write Nacos permissions")
	}

	devSpec.Env = []appdeploy.Env{
		{Name: "DB_JDBC_URL", Source: "value", Value: "jdbc:mysql://mysql.dev.svc.cluster.local:3306/fixture"},
		{Name: "DB_USERNAME", Source: "value", Value: "root"},
		{Name: "DB_PASSWORD", Source: "secret", Resource: "dev-mysql-auth", Key: "root-password"},
	}
	target, status, err := s.deploymentNacosTarget(ctx, devSpec)
	if err != nil || status != 200 || target.DiscoveryGroup != "DEV_SERVICES" || target.Group != "SAMPLE_COURSE_GROUP" {
		t.Fatal("invalid dev Nacos target", status, err)
	}
	env, err := appdeploy.NacosEnvironment(devSpec, target)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, v := range env {
		values[v.Name] = v.Value
	}
	if values["NACOS_CONFIG_GROUP"] != "PLATFORM_GROUP" || values["NACOS_DISCOVERY_GROUP"] != "DEV_SERVICES" ||
		!strings.Contains(values["SPRING_CONFIG_IMPORT"], "group=PLATFORM_GROUP") {
		t.Fatal("configuration and discovery must follow their own groups")
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	exact := false
	for _, permission := range upstream.permissions {
		if !strings.Contains(permission.Resource, "PLATFORM_GROUP:config/") {
			continue
		}
		if permission.Resource != "dev:PLATFORM_GROUP:config/app.yaml" || permission.Action != "r" {
			t.Fatal("unexpected platform configuration permission", permission)
		}
		exact = true
	}
	if !exact {
		t.Fatal("selected platform configuration was not granted")
	}
}
