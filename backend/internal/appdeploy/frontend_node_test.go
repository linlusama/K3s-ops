package appdeploy

import (
	"os/exec"
	"strings"
	"testing"
)

func TestNormalizeFrontendNodeVersion(t *testing.T) {
	for in, want := range map[string]string{"node18": "18", " Node 18 ": "18", "v18.20.8": "18.20.8", "22": "22", "18.20": "18.20"} {
		got, err := NormalizeNodeVersion(in)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "18;echo secret", "$(env)", "18/alpine", "18-latest", "08", "18.02", "v9", "99999999999999999999999999999"} {
		if _, err := NormalizeNodeVersion(in); err == nil {
			t.Fatal("accepted", in)
		}
	}
}
func TestFrontendNodeUpgradeAndPublishDefaults(t *testing.T) {
	s, p := frontendFixture(t)
	if strings.Count(p.Jenkinsfile, frontendNodeMarker) != 1 {
		t.Fatal("missing Node runtime")
	}
	raw := ConfigXML(p)
	settings, err := ReadPublishSettings(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	settings.Frontend.NodeVersion = "node18"
	next, _, err := ReplacePublishSettings(raw, s, settings)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPublishSettings(next, s)
	if err != nil || got.Frontend.NodeVersion != "node18" || !PublishParametersMatch(next, got) {
		t.Fatal("Node default drift", err)
	}
	if strings.Count(next, frontendNodeMarker) != 1 {
		t.Fatal("configuration save lost runtime")
	}
	upgraded, err := UpgradeManagedFrontendNodeVersion(next, s)
	if err != nil || upgraded != next {
		t.Fatal("upgrade not idempotent", err)
	}
	legacy := strings.Replace(raw, "<hudson.model.StringParameterDefinition><name>FRONTEND_NODE_VERSION</name><defaultValue>22</defaultValue></hudson.model.StringParameterDefinition>", "", 1)
	script, _ := PipelineScript(legacy)
	script = strings.Replace(script, FrontendNodeStage(false), "", 1)
	script = strings.Replace(script, "    "+FrontendNodeParameter("22")+"\n", "", 1)
	legacy, _ = replacePipelineScript(legacy, script)
	restored, err := UpgradeManagedFrontendNodeVersion(legacy, s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(restored, "<name>FRONTEND_NODE_VERSION</name>") || !strings.Contains(restored, frontendNodeMarker) {
		t.Fatal("legacy frontend not upgraded")
	}
}
func TestFrontendNodeScriptPreservesExistingPipeline(t *testing.T) {
	script := "pipeline {\n agent any\n stages {\n stage('compile') { steps { sh 'npm run build' } }\n }\n}\n"
	got, err := UpgradeFrontendNodeScript(script, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"npm run build", "defaultValue:\"\"", "!params.CHECK_ONLY", "params.mode!='rollback'", "DEPLOY_EXISTING_IMAGE", "REPACKAGE", "pwd(tmp:true)"} {
		if !strings.Contains(got, want) {
			t.Fatal("lost", want)
		}
	}
	again, err := UpgradeFrontendNodeScript(got, "")
	if err != nil || again != got {
		t.Fatal("not idempotent")
	}
}
func TestFrontendNodeRuntime(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	cmd := exec.Command(python, "frontend_node_runtime_test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
