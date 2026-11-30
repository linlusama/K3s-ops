package pipelinelayout

import "testing"

func TestBusinessFolderAndEnvironmentConvention(t *testing.T) {
	t.Setenv("K3SOPS_JENKINS_FOLDERS", "")
	for _, r := range []struct {
		business, ns, name string
		front              bool
		want               string
	}{
		{"gold", "dev", "shopapp-course-api", false, "SHOPAPP/DEV-SHOP-APP-COURSE-API-BE-K8S"},
		{"gold", "test-b", "shopapp-fe-pc", true, "SHOPAPP/TEST-B-SHOP-APP-PC-FE-K8S"},
		{"cyan", "dev", "courseapp-fe-org", true, "COURSEAPP/DEV-COURSE-APP-ORG-FE-K8S"},
		{"common", "dev", "cms-news", false, "common/DEV-CMS-NEWS-BE-K8S"},
	} {
		got := Path(r.business, r.ns, r.name, r.front)
		if got != r.want || !Allowed(r.business, r.ns, got) {
			t.Fatalf("%s != %s", got, r.want)
		}
	}
	for _, path := range []string{"SHOPAPP/../../prod", "SHOPAPP/DEV-X-BE-K8S/other", "CRM/DEV-X-BE-K8S", "COURSEAPP/existing"} {
		if Valid(path) {
			t.Fatal(path)
		}
	}
	if Allowed("gold", "dev", "COURSEAPP/DEV-TEST-BE-K8S") || Allowed("gold", "dev", "SHOPAPP/TEST-B-TEST-BE-K8S") {
		t.Fatal("cross-business/environment path allowed")
	}
}

func TestConfiguredFoldersRespectBusinessAndNamespace(t *testing.T) {
	t.Setenv("K3SOPS_JENKINS_FOLDERS", `{"common":["Applications","Legacy"],"example":["Examples"]}`)
	if err := ValidateSettings(); err != nil {
		t.Fatal(err)
	}
	job := PathForType("common", "staging", "catalog", "backend")
	if job != "Applications/STAGING-CATALOG-BE-K8S" || !Allowed("common", "staging", job) ||
		Allowed("common", "preview", job) || Allowed("example", "staging", job) {
		t.Fatal("incorrect pipeline scope", job)
	}
	if !Allowed("common", "staging", "Legacy/STAGING-CATALOG-BE-K8S") {
		t.Fatal("legacy folder explicitly listed by the operator is unavailable")
	}
	t.Setenv("K3SOPS_JENKINS_FOLDERS", `{"common":["../foreign"]}`)
	if ValidateSettings() == nil || Valid(job) {
		t.Fatal("invalid folder settings accepted")
	}
}
