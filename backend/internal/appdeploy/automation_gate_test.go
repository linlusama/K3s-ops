package appdeploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutomationUpgradePreservesSettingsAndIsIdempotent(t *testing.T) {
	s := Spec{Name: "cyan-api", Business: "cyan", Environment: "dev", Namespace: "dev", Kind: "deployment", Image: "registry.test/cyan/api:v1", Replicas: 1, Port: 8080, CPURequest: "100m", CPULimit: "500m", MemoryRequest: "128Mi", MemoryLimit: "512Mi", Reason: "test"}
	p, e := Render(s, Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "/private/kube"})
	if e != nil {
		t.Fatal(e)
	}
	raw := ConfigXML(p)
	if !HasAutomationGate(raw, s) {
		t.Fatal("new pipeline has no gate")
	}
	// A legacy managed pipeline with the same manifest gets a surgical upgrade.
	script, _ := PipelineScript(raw)
	old := strings.ReplaceAll(strings.ReplaceAll(script, automationGateStage, ""), automationParameters, "")
	raw, e = replacePipelineScript(raw, old)
	if e != nil {
		t.Fatal(e)
	}
	updated, e := UpgradeAutomationGate(raw, s)
	if e != nil || !HasAutomationGate(updated, s) {
		t.Fatalf("upgrade %v", e)
	}
	twice, e := UpgradeAutomationGate(updated, s)
	if e != nil || twice != updated {
		t.Fatal("upgrade not idempotent")
	}
	a, _ := ReadPublishSettings(raw, s)
	b, _ := ReadPublishSettings(updated, s)
	if a.Image != b.Image || a.Source != b.Source {
		t.Fatal("publish defaults changed")
	}
	wrong := s
	wrong.Namespace = "test-b"
	if _, e := UpgradeAutomationGate(raw, wrong); e == nil {
		t.Fatal("wrong application accepted")
	}
	pipeline, _ := PipelineScript(updated)
	if strings.Index(pipeline, AutomationGateMarker) > strings.Index(pipeline, "stage('部署应用')") {
		t.Fatal("authorization after deploy")
	}
}
func TestGateShellFailsClosedWithoutEchoingPermit(t *testing.T) {
	start := strings.Index(automationGateStage, "sh '''") + 6
	end := strings.Index(automationGateStage[start:], "'''")
	script := automationGateStage[start : start+end]
	for _, tc := range []struct {
		code, body string
		ok         bool
	}{{"200", `{"data":{"allowed":true}}`, true}, {"403", `{"error":{}}`, false}, {"302", `{"allowed":true}`, false}, {"200", `{"allowed":false}`, false}} {
		dir := t.TempDir()
		fake := `#!/bin/sh
out=''
while [ "$#" -gt 0 ]; do
 if [ "$1" = --output ]; then shift; out="$1"; fi
 shift
done
printf '%s' "$FAKE_BODY" > "$out"
printf '%s' "$FAKE_CODE"
`
		os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0700)
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "OPS_MCP_PLAN_ID=plan_abcd1234", "OPS_MCP_GATE_TOKEN=never-echo-this-permit", "OPS_MCP_GATE_URL=https://ops.example/gate", "BUILD_NUMBER=3", "JENKINS_HOME="+dir, "IMAGE_REFERENCE=registry/app@sha256:aaaa", "FAKE_BODY="+tc.body, "FAKE_CODE="+tc.code)
		output, e := cmd.CombinedOutput()
		if (e == nil) != tc.ok {
			t.Fatalf("code%s: %s / %v", tc.code, output, e)
		}
		if strings.Contains(string(output), "never-echo-this-permit") {
			t.Fatal("permit leaked in output")
		}
	}
}

func TestV1AutomationGateUpgradesToHTTPWithoutChangingTarget(t *testing.T) {
	s := Spec{Name: "cyan-api", Business: "cyan", Environment: "dev", Namespace: "dev", Kind: "deployment", Image: "registry.test/cyan/api:v1", Replicas: 1, Port: 8080, CPURequest: "100m", CPULimit: "500m", MemoryRequest: "128Mi", MemoryLimit: "512Mi", Reason: "test"}
	p, e := Render(s, Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "/private/kube"})
	if e != nil {
		t.Fatal(e)
	}
	raw := ConfigXML(p)
	script, _ := PipelineScript(raw)
	script = strings.Replace(script, automationGateStage, automationGateStageV1, 1)
	script = strings.Replace(script, automationParameters, automationParametersV1, 1)
	raw, e = replacePipelineScript(raw, script)
	if e != nil {
		t.Fatal(e)
	}
	upgraded, e := UpgradeAutomationGate(raw, s)
	if e != nil || !HasAutomationGate(upgraded, s) {
		t.Fatal("cannot upgrade V1", e)
	}
	actual, _ := PipelineScript(upgraded)
	if strings.Contains(actual, "K3S_OPS_AUTOMATION_GATE_V1") || !strings.Contains(actual, "http://*)") {
		t.Fatal("legacy HTTPS-only gate remains")
	}
	twice, e := UpgradeAutomationGate(upgraded, s)
	if e != nil || twice != upgraded {
		t.Fatal("HTTP upgrade not idempotent")
	}
}

func TestHTTPGateDoesNotRequireJenkinsHomeOrCA(t *testing.T) {
	start := strings.Index(automationGateStage, "sh '''") + 6
	end := strings.Index(automationGateStage[start:], "'''")
	script := automationGateStage[start : start+end]
	for _, code := range []string{"200", "403"} {
		dir := t.TempDir()
		fake := `#!/bin/sh
out=''
while [ "$#" -gt 0 ]; do
 if [ "$1" = --cacert ]; then echo 'HTTP unexpectedly required CA' >&2; exit 9; fi
 if [ "$1" = --output ]; then shift; out="$1"; fi
 shift
done
printf '%s' '{"data":{"allowed":true}}' > "$out"
printf '%s' "$FAKE_CODE"
`
		os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0700)
		cmd := exec.Command("sh", "-c", script)
		for _, env := range os.Environ() {
			if !strings.HasPrefix(env, "JENKINS_HOME=") {
				cmd.Env = append(cmd.Env, env)
			}
		}
		cmd.Env = append(cmd.Env, "PATH="+dir+":"+os.Getenv("PATH"), "OPS_MCP_PLAN_ID=plan_abcd1234", "OPS_MCP_GATE_TOKEN=never-echo-this-permit", "OPS_MCP_GATE_URL=http://192.0.2.197:18080/api/v1/automation/deployment-gate", "BUILD_NUMBER=3", "IMAGE_REFERENCE=registry/app@sha256:aaaa", "FAKE_CODE="+code)
		output, e := cmd.CombinedOutput()
		if (e == nil) != (code == "200") || strings.Contains(string(output), "never-echo-this-permit") {
			t.Fatalf("HTTP gate %s: %s %v", code, output, e)
		}
	}
}
