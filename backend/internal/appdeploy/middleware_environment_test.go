package appdeploy

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestMiddlewareSchemaPreservesSelectedConnectionsAndDoesNotEnableUnusedClients(t *testing.T) {
	var keys []string
	if json.Unmarshal(middlewareEnvironmentSchema, &keys) != nil || len(keys) != 60 {
		t.Fatal("invalid middleware schema")
	}
	password := corev1.EnvVar{Name: "DB_PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "app-only"}, Key: "password"}}}
	for _, namespace := range []string{"dev", "test-b"} {
		c := corev1.Container{Env: []corev1.EnvVar{{Name: "DB_JDBC_URL", Value: "jdbc:mysql://chosen/database"}, password, {Name: "BUSINESS_FLAG", Value: "keep"}}}
		configureMiddlewareEnvironment(&c, Spec{Namespace: namespace, ApplicationType: "backend"})
		values := map[string]corev1.EnvVar{}
		for _, v := range c.Env {
			if _, exists := values[v.Name]; exists {
				t.Fatal("duplicate variable", v.Name)
			}
			values[v.Name] = v
		}
		for _, key := range keys {
			if _, exists := values[key]; !exists {
				t.Fatal("missing standard field", key)
			}
		}
		if values["DB_JDBC_URL"].Value != "jdbc:mysql://chosen/database" || !reflect.DeepEqual(values["DB_PASSWORD"], password) || values["BUSINESS_FLAG"].Value != "keep" {
			t.Fatal("selected application settings changed")
		}
		for _, key := range []string{"REDIS_HOST", "ES_URL", "MQ_NAME_SRV_ADDR", "NACOS_SERVER_ADDR"} {
			if values[key].Value != "" || !MiddlewareEnvironmentPreset(values[key]) {
				t.Fatal("unused middleware got an endpoint or credential", key)
			}
		}
		before := append([]corev1.EnvVar{}, c.Env...)
		configureMiddlewareEnvironment(&c, Spec{Namespace: namespace, ApplicationType: "backend"})
		if !reflect.DeepEqual(before, c.Env) {
			t.Fatal("schema application is not idempotent")
		}
	}
	for _, spec := range []Spec{{Namespace: "prod", ApplicationType: "backend"}, {Namespace: "dev", ApplicationType: "frontend"}} {
		c := corev1.Container{Env: []corev1.EnvVar{{Name: "KEEP", Value: "value"}}}
		configureMiddlewareEnvironment(&c, spec)
		if len(c.Env) != 1 || c.Env[0].Name != "KEEP" {
			t.Fatal("schema escaped its namespace/application scope")
		}
	}
}

func TestOptionalMiddlewarePresetsSurviveRuntimeReconstruction(t *testing.T) {
	c := corev1.Container{}
	configureMiddlewareEnvironment(&c, Spec{Namespace: "dev", ApplicationType: "backend"})
	fields := []Env{}
	for _, v := range c.Env {
		if !MiddlewareEnvironmentPreset(v) {
			t.Fatal("unused fields must not become literal empty variables", v.Name)
		}
		fields = append(fields, Env{Name: v.Name, Source: "configmap", Resource: MiddlewareOptionalEnvironmentConfigMap, Key: v.Name})
	}
	if configuredEnvironmentCount(fields) != 0 {
		t.Fatal("optional presets consume custom configuration capacity")
	}
	s := spec()
	s.ApplicationType = "backend"
	p, err := Render(s, Target{Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ReadManagedManifest(ConfigXML(p), s)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := ReadRuntimeSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = UpdateRuntimeManifest(raw, s, *settings)
	if err != nil {
		t.Fatal(err)
	}
	_, rebuilt, err := readRuntimeDoc(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range rebuilt.Containers[0].Env {
		if v.Name == "REDIS_HOST" && !MiddlewareEnvironmentPreset(v) {
			t.Fatal("runtime save made an absent preset mandatory")
		}
	}
	// Selected values and explicit empty values remain authoritative on rerender.
	c.Env = EditEnvironment(c.Env, []EnvironmentEdit{
		{Name: "REDIS_HOST", Variable: corev1.EnvVar{Name: "REDIS_HOST", Value: "chosen-redis"}},
		{Name: "ES_URL", Variable: corev1.EnvVar{Name: "ES_URL", Value: ""}},
	})
	configureMiddlewareEnvironment(&c, Spec{Namespace: "dev", ApplicationType: "backend"})
	for _, v := range c.Env {
		if v.Name == "REDIS_HOST" && (v.Value != "chosen-redis" || v.ValueFrom != nil) {
			t.Fatal("selected connection lost")
		}
		if v.Name == "ES_URL" && (v.Value != "" || v.ValueFrom != nil) {
			t.Fatal("explicit application override lost")
		}
	}
}

func TestEnvironmentAliasesExpandAfterEditingOrAppendingCanonicalSecret(t *testing.T) {
	alias := corev1.EnvVar{Name: "LEGACY_PASSWORD", Value: "$(REDIS_PASSWORD)"}
	secret := corev1.EnvVar{Name: "REDIS_PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "owned"}, Key: "password"}}}
	env := EditEnvironment([]corev1.EnvVar{alias, {Name: "UNRELATED", Value: "same"}}, []EnvironmentEdit{{Name: secret.Name, Variable: secret}})
	positions := map[string]int{}
	for i, v := range env {
		positions[v.Name] = i
	}
	if positions[secret.Name] >= positions[alias.Name] || !reflect.DeepEqual(env[positions[secret.Name]], secret) {
		t.Fatal("kubelet would leave the compatibility password unexpanded")
	}
	escaped := []corev1.EnvVar{{Name: "LITERAL", Value: "$$(HOST)"}, {Name: "HOST", Value: "host"}}
	if !reflect.DeepEqual(escaped, orderEnvironmentDependencies(escaped)) {
		t.Fatal("escaped references must remain literal")
	}
	cycle := []corev1.EnvVar{{Name: "A", Value: "$(B)"}, {Name: "B", Value: "$(A)"}}
	if !reflect.DeepEqual(cycle, orderEnvironmentDependencies(cycle)) {
		t.Fatal("existing cycle was partially reordered or dropped")
	}
}

func TestOptionalConnectionPresetsDoNotConsumeTheCustomEnvironmentLimit(t *testing.T) {
	var keys []string
	_ = json.Unmarshal(middlewareEnvironmentSchema, &keys)
	fields := []Env{}
	for i := 0; i < 100; i++ {
		fields = append(fields, Env{Name: fmt.Sprintf("APP_SETTING_%03d", i), Source: "value", Value: "configured"})
	}
	for _, key := range keys {
		fields = append(fields, Env{Name: key, Source: "value"})
	}
	settings := RuntimeSettings{Replicas: 1, Port: 8080, ReadinessMode: "none", Env: fields}
	if err := ValidateRuntimeSettings(settings, "deployment"); err != nil {
		t.Fatal("blank schema fields consumed the existing custom-field allowance", err)
	}
	settings.Env = append(fields, Env{Name: "EXTRA_USER_FIELD", Source: "value", Value: "configured"})
	if ValidateRuntimeSettings(settings, "deployment") == nil {
		t.Fatal("custom-field limit was weakened")
	}
	settings.Env = fields
	for i := range settings.Env {
		if settings.Env[i].Name == "DB_PASSWORD" {
			settings.Env[i] = Env{Name: "DB_PASSWORD", Source: "secret", Resource: "app-owned", Key: "password"}
		}
	}
	if ValidateRuntimeSettings(settings, "deployment") == nil {
		t.Fatal("an actual configured credential was incorrectly treated as an unused preset")
	}
}
