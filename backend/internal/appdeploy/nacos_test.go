package appdeploy

import (
	"encoding/json"
	appsv1 "k8s.io/api/apps/v1"
	"sigs.k8s.io/yaml"
	"strings"
	"testing"
)

func nacosSpec() Spec {
	s := spec()
	s.Nacos = &NacosBinding{Profile: "test-b-cyan", Mode: "spring-import", Config: true, Discovery: true, ServiceName: "cyan-report", Configs: []NacosConfigRef{{DataID: "report.yaml", Group: "SAMPLE_COURSE_GROUP"}, {DataID: "common", Group: "COMMON_GROUP"}}}
	return s
}
func nacosTarget() *NacosTarget {
	return &NacosTarget{Instance: "nacos2", ServerAddr: "nacos-example-team.test-b.svc.cluster.local:8848", Tenant: "test-b", Group: "SAMPLE_COURSE_GROUP", Secret: "nacos-cyan", UsernameKey: "username", PasswordKey: "password", ConfigHashes: map[string]string{"SAMPLE_COURSE_GROUP/report.yaml": "old"}}
}
func TestNacosReferencesCredentialsAndRegistersPodAddress(t *testing.T) {
	s := nacosSpec()
	target := Target{Kubeconfig: "credential:test-b-deploy", Nacos: nacosTarget()}
	p, err := Render(s, target)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := yaml.YAMLToJSON([]byte(strings.Split(p.Manifest, "---\n")[0]))
	var d appsv1.Deployment
	if err = json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	credentials := 0
	podIP := false
	for _, v := range d.Spec.Template.Spec.Containers[0].Env {
		vars[v.Name] = v.Value
		if strings.HasSuffix(v.Name, "PASSWORD") && strings.HasPrefix(v.Name, "SPRING_CLOUD_NACOS_") {
			if v.Value != "" || v.ValueFrom == nil || v.ValueFrom.SecretKeyRef.Name != "nacos-cyan" {
				t.Fatal("Credential was not a Secret reference")
			}
			credentials++
		}
		if v.Name == "SPRING_CLOUD_NACOS_DISCOVERY_IP" {
			podIP = v.ValueFrom != nil && v.ValueFrom.FieldRef.FieldPath == "status.podIP"
		}
	}
	if credentials != 3 || !podIP || vars["SPRING_CLOUD_NACOS_DISCOVERY_NAMESPACE"] != "test-b" || vars["SPRING_CLOUD_NACOS_DISCOVERY_GROUP"] != "SAMPLE_COURSE_GROUP" || vars["SPRING_CLOUD_NACOS_DISCOVERY_PORT"] != "8080" {
		t.Fatal("Registration target was not fixed to the application")
	}
	if vars["SPRING_CONFIG_IMPORT"] != "nacos:report.yaml?group=SAMPLE_COURSE_GROUP&refreshEnabled=true,nacos:common?group=COMMON_GROUP&refreshEnabled=true" {
		t.Fatal(vars["SPRING_CONFIG_IMPORT"])
	}
	if p.Nacos == nil || !strings.Contains(d.Annotations["k3s-ops.io/nacos"], "report.yaml") {
		t.Fatal("Nacos binding metadata missing")
	}
	target.Nacos.ConfigHashes["SAMPLE_COURSE_GROUP/report.yaml"] = "changed"
	next, _ := Render(s, target)
	if p.Fingerprint == next.Fingerprint {
		t.Fatal("Config change did not invalidate preview")
	}
}
func TestNacosRejectsConflictsAndSupportsBootstrap(t *testing.T) {
	s := nacosSpec()
	s.Nacos.Mode = "spring-bootstrap"
	p, err := Render(s, Target{Kubeconfig: "credential:test-b", Nacos: nacosTarget()})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Manifest, "SPRING_CLOUD_BOOTSTRAP_ENABLED") || !strings.Contains(p.Manifest, "extension-configs") || strings.Contains(p.Manifest, "name: SPRING_CONFIG_IMPORT") {
		t.Fatal("Bootstrap binding not rendered")
	}
	for _, name := range []string{"SPRING_APPLICATION_JSON", "SPRING_CLOUD_NACOS_CONFIG_SERVER_ADDR", "NACOS_PASSWORD"} {
		s := nacosSpec()
		s.Env = append(s.Env, Env{Name: name, Source: "value", Value: "override"})
		if Validate(s) == nil {
			t.Fatal("Conflict accepted", name)
		}
	}
	for _, mutate := range []func(*Spec){func(s *Spec) { s.Nacos.Configs = append(s.Nacos.Configs, s.Nacos.Configs[0]) }, func(s *Spec) { s.Nacos.Configs[0].DataID = "../bad" }, func(s *Spec) { s.Port = 0; s.Service = false }, func(s *Spec) { s.Nacos.Mode = "unknown" }, func(s *Spec) { s.Nacos.Config = false; s.Nacos.Discovery = false }} {
		s := nacosSpec()
		mutate(&s)
		if Validate(s) == nil {
			t.Fatal("Invalid Nacos binding accepted")
		}
	}
	if _, err := Render(nacosSpec(), Target{Kubeconfig: "credential:test-b"}); err == nil {
		t.Fatal("Missing trusted connection accepted")
	}
}

func TestNacosBindingControlsDubboAndLegacyAliasesAcrossEnvironments(t *testing.T) {
	for _, ns := range []string{"dev", "test-b"} {
		s := nacosSpec()
		s.Namespace = ns
		target := nacosTarget()
		target.Tenant = ns
		env, err := NacosEnvironment(s, target)
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]string{}
		passwords := 0
		for _, e := range env {
			values[e.Name] = e.Value
			if strings.HasPrefix(e.Name, "DUBBO_") && strings.HasSuffix(e.Name, "PASSWORD") {
				if e.Value != "" || e.ValueFrom == nil || e.ValueFrom.SecretKeyRef.Name != target.Secret || e.ValueFrom.SecretKeyRef.Key != target.PasswordKey {
					t.Fatal("Dubbo password was inlined or used wrong Secret", e.Name)
				}
				passwords++
			}
		}
		if passwords != 5 {
			t.Fatal("Missing Dubbo credential aliases")
		}
		for _, prefix := range []string{"DUBBO_REGISTRY_", "DUBBO_CONFIG_CENTER_", "DUBBO_CONFIGCENTER_"} {
			if values[prefix+"ADDRESS"] != "nacos://"+target.ServerAddr+"?namespace="+ns+"&group=SAMPLE_COURSE_GROUP" || values[prefix+"PARAMETERS_NAMESPACE"] != ns || values[prefix+"GROUP"] != "SAMPLE_COURSE_GROUP" {
				t.Fatal("Dubbo connection can fall back to embedded environment", prefix)
			}
		}
		for _, prefix := range []string{"DUBBO_METADATA_REPORT_", "DUBBO_METADATAREPORT_"} {
			if values[prefix+"GROUP"] != "K3SOPS_RPC_CYAN" || !strings.Contains(values[prefix+"ADDRESS"], "namespace="+ns+"&group=K3SOPS_RPC_CYAN") {
				t.Fatal("Metadata alias escaped its technical domain", prefix)
			}
		}
		if values["NACOS_CONFIG_NAMESPACE"] != ns || values["NACOS_CONFIG_SERVER_ADDR"] != target.ServerAddr {
			t.Fatal("Existing application placeholders not covered")
		}
	}
	for _, name := range []string{"DUBBO_REGISTRY_ADDRESS", "DUBBO_REGISTRY_PASSWORD", "DUBBO_CONFIG_CENTER_USERNAME", "DUBBO_CONFIGCENTER_GROUP"} {
		s := nacosSpec()
		s.Env = append(s.Env, Env{Name: name, Source: "value", Value: "unsafe-override"})
		if Validate(s) == nil {
			t.Fatal("Managed connection override accepted", name)
		}
	}
	s := nacosSpec()
	s.Env = append(s.Env, Env{Name: "DUBBO_PROTOCOL_PORT", Source: "value", Value: "20880"})
	if err := Validate(s); err != nil {
		t.Fatal("Unrelated Dubbo tuning was blocked", err)
	}
}

func TestDubboCredentialPlaceholdersOverrideEmbeddedAliasesAndPreserveBootstrap(t *testing.T) {
	for _, mode := range []string{"spring-import", "spring-bootstrap"} {
		s := nacosSpec()
		s.Nacos.Mode = mode
		env, err := NacosEnvironment(s, nacosTarget())
		if err != nil {
			t.Fatal(err)
		}
		raw := ""
		for _, e := range env {
			if e.Name == "SPRING_APPLICATION_JSON" {
				if raw != "" {
					t.Fatal("Duplicate Spring JSON")
				}
				raw = e.Value
			}
		}
		var properties map[string]any
		if json.Unmarshal([]byte(raw), &properties) != nil {
			t.Fatal("Explicit Spring properties missing")
		}
		dubbo := properties["dubbo"].(map[string]any)
		for _, key := range []string{"config-center", "registry"} {
			connection := dubbo[key].(map[string]any)
			parameters := connection["parameters"].(map[string]any)
			if connection["username"] != "${NACOS_USERNAME}" || connection["password"] != "${NACOS_PASSWORD}" || parameters["username"] != "${NACOS_USERNAME}" || parameters["password"] != "${NACOS_PASSWORD}" || parameters["namespace"] != "test-b" {
				t.Fatal("Dubbo can still inherit an embedded account", key)
			}
		}
		_, hasSpring := properties["spring"]
		if hasSpring != (mode == "spring-bootstrap") {
			t.Fatal("Bootstrap config imports were not preserved")
		}
	}
}

func TestDubboMetadataWritesHaveDedicatedBusinessGroup(t *testing.T) {
	for _, ns := range []string{"dev", "test-b"} {
		s := nacosSpec()
		s.Namespace = ns
		target := nacosTarget()
		target.Tenant = ns
		env, err := NacosEnvironment(s, target)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range env {
			if v.Name != "SPRING_APPLICATION_JSON" {
				continue
			}
			var data map[string]any
			json.Unmarshal([]byte(v.Value), &data)
			m := data["dubbo"].(map[string]any)["metadata-report"].(map[string]any)
			expected := NacosMetadataGroup(s.Business)
			if m["group"] != expected || m["parameters"].(map[string]any)["namespace"] != ns || !strings.Contains(m["address"].(string), "&group="+expected) {
				t.Fatal("RPC metadata is not isolated in its business group")
			}
		}
	}
	target := nacosTarget()
	target.MetadataGroup = "K3SOPS_RPC_GOLD"
	if _, err := NacosEnvironment(nacosSpec(), target); err == nil {
		t.Fatal("Foreign metadata group was accepted")
	}
}
