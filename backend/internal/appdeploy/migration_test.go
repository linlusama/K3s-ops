package appdeploy

import (
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
)

func TestMigrationPipelineChangesTargetsAndPreservesBuildAndApplicationIdentity(t *testing.T) {
	s, raw := publishFixture(t)
	settingsBefore, _ := ReadPublishSettings(raw, s)
	settingsBefore.GitBranch = s.Name
	var branchErr error
	raw, _, branchErr = ReplacePublishSettings(raw, s, settingsBefore)
	if branchErr != nil {
		t.Fatal(branchErr)
	}
	manifest, err := ReadManagedManifest(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	var d appsv1.Deployment
	if err = json.Unmarshal(manifest, &d); err != nil {
		t.Fatal(err)
	}
	after := s
	after.Name = "cyan-renamed-api"
	d.Name = after.Name
	d.Labels = ResourceIdentityLabels(after, d.Labels)
	d.Spec.Template.Labels = ResourceIdentityLabels(after, d.Spec.Template.Labels)
	d.Spec.Selector.MatchLabels = map[string]string{"k3s-ops.io/deployment-id": managedID(after)}
	d.Spec.Template.Spec.Containers[0].Env = append(d.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: "SPRING_APPLICATION_NAME", Value: s.Name})
	workload, _ := json.Marshal(d)
	network, err := ReadManagedNetwork(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range network {
		switch r.Kind {
		case "service":
			var v corev1.Service
			json.Unmarshal(r.JSON, &v)
			v.Name = after.Name
			v.Labels = ResourceIdentityLabels(after, v.Labels)
			v.Spec.Selector = d.Spec.Selector.MatchLabels
			network[i].JSON, _ = json.Marshal(v)
		case "ingress":
			var v netv1.Ingress
			json.Unmarshal(r.JSON, &v)
			v.Name = after.Name
			v.Labels = ResourceIdentityLabels(after, v.Labels)
			for j := range v.Spec.Rules {
				for k := range v.Spec.Rules[j].HTTP.Paths {
					v.Spec.Rules[j].HTTP.Paths[k].Backend.Service.Name = after.Name
				}
			}
			network[i].JSON, _ = json.Marshal(v)
		}
		network[i].Name = after.Name
	}
	next, err := MigratePipeline(raw, s, after.Name, "课程新接口", workload, network)
	if err != nil {
		t.Fatal(err)
	}
	if disabled, e := PipelineDisabled(next); e != nil || !disabled {
		t.Fatal("migration pipeline must remain paused")
	}
	settings, e := ReadPublishSettings(next, after)
	if e != nil {
		t.Fatal(e)
	}
	beforeSettings, _ := ReadPublishSettings(raw, s)
	if settings.GitURL != beforeSettings.GitURL || settings.GitBranch != beforeSettings.GitBranch || settings.Image != beforeSettings.Image {
		t.Fatal("build identity changed")
	}
	decoded, e := ReadManagedManifest(next, after)
	if e != nil || !strings.Contains(string(decoded), s.Name) {
		t.Fatal("application service name unexpectedly rewritten")
	}
	script, _ := PipelineScript(next)
	if strings.Contains(script, "'deployment/"+s.Name+"'") {
		t.Fatal("old rollout target remains")
	}
	if !strings.Contains(script, "'deployment/"+after.Name+"'") {
		t.Fatal("new rollout target missing")
	}
	if _, e := ReadManagedManifest(next, s); e == nil {
		t.Fatal("old identity still accepted")
	}
	enabled, e := SetPipelineDisabled(next, false)
	if e != nil {
		t.Fatal(e)
	}
	if disabled, e := PipelineDisabled(enabled); e != nil || disabled {
		t.Fatal("cannot restore pipeline execution")
	}
}
