package appdeploy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExplicitDiscoveryPolicySeparatesConfigurationAndRPCDomains(t *testing.T) {
	for _, mode := range []string{"spring-import", "spring-bootstrap"} {
		spec := nacosSpec()
		spec.Nacos.Mode = mode
		target := nacosTarget()
		target.DiscoveryGroup = "SAMPLE_SHOP_GROUP"
		target.MetadataGroup = "K3SOPS_RPC_GOLD"
		target.MetadataType = "local"
		variables, err := NacosEnvironment(spec, target)
		if err != nil {
			t.Fatal(err)
		}
		values := map[string]string{}
		for _, variable := range variables {
			values[variable.Name] = variable.Value
			if strings.HasSuffix(variable.Name, "PASSWORD") && (variable.Value != "" || variable.ValueFrom == nil || variable.ValueFrom.SecretKeyRef == nil) {
				t.Fatal("Credentials escaped Secret references", variable.Name)
			}
		}
		for _, key := range []string{"NACOS_CONFIG_GROUP", "SPRING_CLOUD_NACOS_CONFIG_GROUP", "DUBBO_CONFIG_CENTER_GROUP"} {
			if values[key] != "SAMPLE_COURSE_GROUP" {
				t.Fatal("Business configuration domain changed", key, values[key])
			}
		}
		for _, key := range []string{"NACOS_DISCOVERY_GROUP", "SPRING_CLOUD_NACOS_DISCOVERY_GROUP", "DUBBO_REGISTRY_GROUP"} {
			if values[key] != "SAMPLE_SHOP_GROUP" {
				t.Fatal("Discovery is still bound to business configuration", key, values[key])
			}
		}
		var properties map[string]any
		if err := json.Unmarshal([]byte(values["SPRING_APPLICATION_JSON"]), &properties); err != nil {
			t.Fatal(err)
		}
		dubbo := properties["dubbo"].(map[string]any)
		if values["DUBBO_APPLICATION_METADATA_TYPE"] != "local" || dubbo["application"].(map[string]any)["metadata-type"] != "local" {
			t.Fatal("Application metadata mode was not explicitly bound")
		}
		for key, group := range map[string]string{"registry": "SAMPLE_SHOP_GROUP", "config-center": "SAMPLE_COURSE_GROUP", "metadata-report": "K3SOPS_RPC_GOLD"} {
			connection := dubbo[key].(map[string]any)
			if connection["group"] != group || !strings.Contains(connection["address"].(string), "&group="+group) {
				t.Fatal("Dubbo domain mismatch", key)
			}
			if connection["parameters"].(map[string]any)["namespace"] != "test-b" {
				t.Fatal("Environment boundary lost", key)
			}
		}
		if mode == "spring-import" && !strings.Contains(values["SPRING_CONFIG_IMPORT"], "group=SAMPLE_COURSE_GROUP") {
			t.Fatal("Config import moved to discovery group")
		}
	}
}

func TestLegacyNacosGroupsRemainPinnedAndMetadataCannotUseBusinessConfig(t *testing.T) {
	target := nacosTarget()
	if NacosDiscoveryGroup(target) != target.Group {
		t.Fatal("Legacy discovery fallback changed")
	}
	for _, group := range []string{"COMMON_GROUP", "SAMPLE_SHOP_GROUP", "K3SOPS_RPC_x:*"} {
		target.DiscoveryGroup = "SAMPLE_SHOP_GROUP"
		target.MetadataGroup = group
		if _, err := NacosEnvironment(nacosSpec(), target); err == nil {
			t.Fatal("Unsafe metadata group accepted", group)
		}
	}
	for _, key := range []string{"DUBBO_METADATA_REPORT_GROUP", "DUBBO_METADATAREPORT_PASSWORD", "DUBBO_METADATA_REPORT_ADDRESS", "DUBBO_APPLICATION_METADATA_TYPE", "DUBBO_APPLICATION_METADATATYPE"} {
		spec := nacosSpec()
		spec.Env = append(spec.Env, Env{Name: key, Value: "bypass"})
		if err := Validate(spec); err == nil {
			t.Fatal("Handwritten metadata override accepted", key)
		}
	}
	target = nacosTarget()
	target.MetadataType = "remote"
	if _, err := NacosEnvironment(nacosSpec(), target); err == nil {
		t.Fatal("Remote revision-group mode accepted under the isolated configuration policy")
	}
}
