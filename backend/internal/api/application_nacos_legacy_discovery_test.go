package api

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestNamedRegistrySubscriptionCanReadLegacyGroupsWithoutBusinessConfigOrProviderWrites(t *testing.T) {
	p := applicationNacosProfile{Business: "gold", Namespace: "dev", Instance: "nacos-dev", Tenant: "dev", Group: "SAMPLE_SHOP_GROUP", DiscoveryGroup: "SAMPLE_SHOP_GROUP", MetadataGroup: "K3SOPS_RPC_GOLD", MetadataType: "local", ConfigGroups: []string{"SAMPLE_SHOP_GROUP", "COMMON_GROUP"}}
	profiles := map[string]applicationNacosProfile{
		"gold":              p,
		"cyan":              {Business: "cyan", Namespace: "dev", Instance: "nacos-dev", Tenant: "dev", Group: "SAMPLE_COURSE_GROUP"},
		"foreign-tenant":    {Business: "orange", Namespace: "dev", Instance: "nacos-dev", Tenant: "test-b", Group: "FOREIGN_TENANT_GROUP"},
		"foreign-instance":  {Business: "red", Namespace: "dev", Instance: "another-nacos", Tenant: "dev", Group: "FOREIGN_INSTANCE_GROUP"},
		"foreign-namespace": {Business: "study", Namespace: "test-b", Instance: "nacos-dev", Tenant: "dev", Group: "FOREIGN_NAMESPACE_GROUP"},
	}
	raw, _ := json.Marshal(profiles)
	t.Setenv("K3SOPS_APPNACOS_PROFILES", string(raw))
	_, grants, err := applicationNacosPermissions(p, "shopapp-social-service")
	if err != nil {
		t.Fatal(err)
	}
	actions := map[string]string{}
	for _, grant := range grants {
		actions[grant.Resource] = grant.Action
	}
	for _, group := range []string{"COMMON_GROUP", "DEFAULT_GROUP", "SAMPLE_COURSE_GROUP"} {
		if actions["dev:"+group+":naming/*"] != "r" {
			t.Fatal("Legacy discovery must be read-only", group, grants)
		}
	}
	if actions["dev:SAMPLE_SHOP_GROUP:naming/*"] != "rw" {
		t.Fatal("Primary registration permission changed")
	}
	if actions["dev:SAMPLE_COURSE_GROUP:config/*"] != "" || actions["dev:DEFAULT_GROUP:config/*"] != "" {
		t.Fatal("Discovery subscription exposed business configuration")
	}
	for _, group := range []string{"FOREIGN_TENANT_GROUP", "FOREIGN_INSTANCE_GROUP", "FOREIGN_NAMESPACE_GROUP"} {
		if slices.Contains(applicationNacosDiscoveryReadGroups(p), group) {
			t.Fatal("Environment boundary leaked", group)
		}
	}
}

func TestLegacyProfileDoesNotAutomaticallyOptIntoSharedSubscriptionPolicy(t *testing.T) {
	p := applicationNacosProfile{Business: "gold", Namespace: "dev", Instance: "nacos-dev", Tenant: "dev", Group: "SAMPLE_SHOP_GROUP", ConfigGroups: []string{"SAMPLE_SHOP_GROUP"}}
	_, grants, err := applicationNacosPermissions(p, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range grants {
		if grant.Resource == "dev:COMMON_GROUP:naming/*" || grant.Resource == "dev:DEFAULT_GROUP:naming/*" {
			t.Fatal("An unconfigured legacy profile opted into shared discovery", grant)
		}
	}
}
