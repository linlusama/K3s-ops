package appdeploy

import (
	"bytes"
	"encoding/json"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"regexp"
	"strings"
	"testing"
)

func publishFixture(t *testing.T) (Spec, string) {
	t.Helper()
	s := spec()
	s.Source = "git"
	s.Image = ""
	s.GitURL = "https://git.test/gold/template.git"
	s.GitBranch = "release"
	s.BuildTemplate = "dockerfile"
	s.BuildContext = "."
	s.Dockerfile = "Dockerfile"
	p, err := Render(s, Target{Kubeconfig: "/private/cluster", Build: &BuildTarget{GitCredential: "private-git", GitPrefixes: []string{"https://git.test/gold/"}, Repository: "registry.test/gold/" + s.Name}})
	if err != nil {
		t.Fatal(err)
	}
	return s, ConfigXML(p)
}

func TestManagedPublishEditsSourceActionAndNetworkPreservingWorkload(t *testing.T) {
	s, raw := publishFixture(t)
	workload, _ := ReadManagedManifest(raw, s)
	p, err := ReadPublishSettings(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	p.BuildTemplate = "maven21"
	p.GitBranch = "feature/fix"
	p.ArtifactPath = "service/target/*.jar"
	p.Action = "BUILD_IMAGE_ONLY"
	for _, exposure := range []string{"both", "nodeport", "ingress", "internal"} {
		p.Exposure = exposure
		p.Service = true
		if HasIngress(p.Apply(s)) {
			p.IngressClass = "traefik"
			p.IngressHost = "api.dev.example.com"
			p.IngressPath = "/api"
		} else {
			p.IngressClass = ""
			p.IngressHost = ""
			p.IngressPath = ""
		}
		next, resources, e := ReplacePublishSettings(raw, s, p)
		if e != nil {
			t.Fatalf("%s: %s", exposure, e)
		}
		got, e := ReadPublishSettings(next, s)
		if e != nil {
			t.Fatal(e)
		}
		if got.BuildTemplate != p.BuildTemplate || got.Action != p.Action || got.Exposure != exposure || got.GitBranch != p.GitBranch || !PublishParametersMatch(next, p) {
			t.Fatal("saved definition or parameter defaults do not match", got)
		}
		if !PublishParametersMatch(strings.Replace(next, `version="1.0"`, `version="1.1"`, 1), p) {
			t.Fatal("Jenkins XML 1.1 readback failed")
		}
		updated, _ := ReadManagedManifest(next, s)
		beforeDoc, afterDoc := runtimeDoc(t, workload), runtimeDoc(t, updated)
		beforeContainers, _, _ := unstructured.NestedSlice(beforeDoc.Object, "spec", "template", "spec", "containers")
		afterContainers, _, _ := unstructured.NestedSlice(afterDoc.Object, "spec", "template", "spec", "containers")
		afterContainers[0].(map[string]any)["env"] = beforeContainers[0].(map[string]any)["env"]
		_ = unstructured.SetNestedSlice(afterDoc.Object, afterContainers, "spec", "template", "spec", "containers")
		beforeJSON, _ := json.Marshal(beforeDoc.Object)
		afterJSON, _ := json.Marshal(afterDoc.Object)
		if !bytes.Equal(beforeJSON, afterJSON) {
			t.Fatal("unrelated workload configuration changed")
		}
		if len(resources) < 1 || !strings.Contains(next, "private-git") || !strings.Contains(next, "/private/cluster") {
			t.Fatal("lost credentials or service")
		}
		raw = next
		p.Runtime = got.Runtime
	}
	p.Service = false
	p.Exposure = "internal"
	next, resources, err := ReplacePublishSettings(raw, s, p)
	if err != nil || len(resources) != 0 {
		t.Fatal("could not disable Service", err)
	}
	p.Service = true
	if _, _, err = ReplacePublishSettings(next, s, p); err != nil {
		t.Fatal("could not enable Service", err)
	}
}

func TestManagedPublishRecreatesOmittedParameterDefaults(t *testing.T) {
	s, raw := publishFixture(t)
	// Jenkins drops empty <defaultValue> elements once the job is saved from
	// its UI, with or without descriptions; editing must recreate the element
	// instead of refusing.
	omitted := regexp.MustCompile(`(?s)(<name>(IMAGE_REFERENCE|GIT_BRANCH)</name>)(<description>[^<]*</description>)?<defaultValue>\s*</defaultValue>`).ReplaceAllString(raw, `$1$3`)
	if omitted == raw {
		t.Fatal("fixture did not contain the expected parameter defaults")
	}
	p, err := ReadPublishSettings(omitted, s)
	if err != nil {
		t.Fatal(err)
	}
	p.BuildTemplate = "maven21"
	p.ArtifactPath = "service/target/*.jar"
	next, _, err := ReplacePublishSettings(omitted, s, p)
	if err != nil {
		t.Fatal(err)
	}
	if !PublishParametersMatch(next, p) {
		t.Fatal("recreated parameter defaults do not read back")
	}
	duplicated := strings.Replace(next, "</name><defaultValue></defaultValue>", "</name><defaultValue></defaultValue><defaultValue></defaultValue>", 1)
	if _, _, err := ReplacePublishSettings(duplicated, s, p); err == nil {
		t.Fatal("accepted duplicated default values")
	}
}

func TestManagedPublishRejectsForeignTargetsInjectionAndCustomStagesSurvive(t *testing.T) {
	s, raw := publishFixture(t)
	p, _ := ReadPublishSettings(raw, s)
	foreign := s
	foreign.Business = "foreign"
	if _, _, err := ReplacePublishSettings(raw, foreign, p); err == nil {
		t.Fatal("accepted foreign ownership")
	}
	for _, value := range []string{"../escape", ".; curl attacker", "$(env)", "/absolute"} {
		bad := p
		bad.BuildContext = value
		if _, _, err := ReplacePublishSettings(raw, s, bad); err == nil {
			t.Fatal("accepted path", value)
		}
	}
	script, _, _, _ := pipelineScript(raw)
	custom := strings.Replace(script, "  post {", "  // preserve-user-stage\n  post {", 1)
	raw, _ = replacePipelineScript(raw, custom)
	p.BuildTemplate = "maven17"
	next, _, err := ReplacePublishSettings(raw, s, p)
	if err != nil || !strings.Contains(next, "preserve-user-stage") {
		t.Fatal("lost custom stage", err)
	}
	p.Action = "DELETE_ALL"
	if _, _, err := ReplacePublishSettings(raw, s, p); err == nil {
		t.Fatal("accepted arbitrary action")
	}
	p.Action = "BUILD_AND_DEPLOY"
	p.BuildTemplate = "maven21"
	p.Dockerfile = "$(curl attacker)"
	if _, _, err := ReplacePublishSettings(raw, s, p); err == nil {
		t.Fatal("accepted hidden Dockerfile interpolation")
	}
}
