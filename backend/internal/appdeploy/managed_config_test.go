package appdeploy

import (
	"encoding/json"
	appsv1 "k8s.io/api/apps/v1"
	"strings"
	"testing"
)

func TestManagedConfigurationPreservesOtherJobAndWorkloadFields(t *testing.T) {
	s := spec()
	p, err := Render(s, Target{Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(ConfigXML(p), `version="1.0"`, `version="1.1"`, 1)
	raw = strings.Replace(raw, "</flow-definition>", "<triggers/><customSetting>保留原设置</customSetting></flow-definition>", 1)
	manifest, err := ReadManagedManifest(raw, s)
	if err != nil {
		t.Fatal(err)
	}
	s.Nacos = &NacosBinding{Profile: "test-b-cyan", Mode: "spring-import", Config: true, Discovery: true, ServiceName: s.Name, Configs: []NacosConfigRef{{DataID: "app.yaml", Group: "SAMPLE_COURSE_GROUP"}}}
	target := &NacosTarget{ServerAddr: "nacos.test-b.svc.cluster.local:8848", Tenant: "test-b", Group: "SAMPLE_COURSE_GROUP", Secret: "nacos-cyan", UsernameKey: "username", PasswordKey: "password"}
	updated, err := UpdateNacosManifest(manifest, s, target)
	if err != nil {
		t.Fatal(err)
	}
	var before, after appsv1.Deployment
	_ = json.Unmarshal(manifest, &before)
	_ = json.Unmarshal(updated, &after)
	a, b := before.Spec.Template.Spec.Containers[0], after.Spec.Template.Spec.Containers[0]
	if a.Image != b.Image || *before.Spec.Replicas != *after.Spec.Replicas || b.ReadinessProbe == nil || b.ReadinessProbe.TCPSocket.Port.IntVal != 8080 || len(b.Resources.Limits) != 2 {
		t.Fatal("unrelated settings changed or readiness missing")
	}
	env := map[string]string{}
	for _, v := range b.Env {
		if _, exists := env[v.Name]; exists {
			t.Fatal("duplicated environment", v.Name)
		}
		env[v.Name] = v.Value
		if strings.HasSuffix(v.Name, "PASSWORD") && v.Value != "" && v.ValueFrom == nil {
			t.Fatal("inline password")
		}
	}
	for key, value := range map[string]string{"APP_ENV": "test-b", "SERVER_PORT": "8080", "NACOS_CONFIG_ENABLED": "true", "NACOS_DISCOVERY_ENABLED": "true", "SPRING_CLOUD_NACOS_CONFIG_SERVERADDR": target.ServerAddr, "SPRING_CLOUD_NACOS_DISCOVERY_SERVERADDR": target.ServerAddr, "NACOS_NAMESPACE": "test-b", "NACOS_CONFIG_IMPORT": "nacos:app.yaml?group=SAMPLE_COURSE_GROUP&refreshEnabled=true"} {
		if env[key] != value {
			t.Fatalf("%s not bound correctly", key)
		}
	}
	if env["DB_PASSWORD"] != "" {
		t.Fatal("secret converted to value")
	}
	next, err := ReplaceManagedManifest(raw, s, updated)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next, "<customSetting>保留原设置</customSetting>") {
		t.Fatal("job settings discarded")
	}
	script, _, _, _ := pipelineScript(next)
	scrub := func(s string) string { return managedWorkloadFile.ReplaceAllString(s, "WORKLOAD") }
	if scrub(script) != scrub(p.Jenkinsfile) {
		t.Fatal("unrelated pipeline/network code changed")
	}
	actual, err := ReadManagedManifest(next, s)
	if err != nil || string(actual) != string(updated) {
		t.Fatal("updated manifest not readable", err)
	}
	s.Nacos = nil
	disabled, err := UpdateNacosManifest(updated, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := ManifestSettings(disabled)
	if info.Replicas != s.Replicas {
		t.Fatal("replica count lost during parsing", info.Replicas)
	}
	if info.Nacos != nil {
		t.Fatal("binding not removed")
	}
	// Optional schema fields have no selected server or identity. Decode into a
	// fresh object so slice reuse cannot retain fields from the preceding manifest.
	after = appsv1.Deployment{}
	_ = json.Unmarshal(disabled, &after)
	for _, v := range after.Spec.Template.Spec.Containers[0].Env {
		if ManagedNacosVariable(v.Name) && !MiddlewareEnvironmentPreset(v) && (v.Value != "" || v.ValueFrom != nil) {
			t.Fatal("stale Nacos variable", v.Name)
		}
	}
}

func TestManagedConfigurationRejectsForeignAmbiguousAndHandwrittenJobs(t *testing.T) {
	s := spec()
	p, _ := Render(s, Target{Kubeconfig: "/kube/config"})
	raw := ConfigXML(p)
	for _, change := range []func(*Spec){func(s *Spec) { s.Namespace = "dev" }, func(s *Spec) { s.Business = "gold" }, func(s *Spec) { s.Name = "other" }, func(s *Spec) { s.Kind = "statefulset" }} {
		foreign := s
		change(&foreign)
		if _, err := ReadManagedManifest(raw, foreign); err == nil {
			t.Fatal("accepted foreign application")
		}
	}
	for _, bad := range []string{strings.Replace(raw, "<sandbox>true", "<sandbox>false", 1), strings.Replace(raw, "writeFile file:", "manualFile file:", 1), strings.Replace(raw, "</script>", "\n"+managedWorkloadFile.FindString(p.Jenkinsfile)+"</script>", 1)} {
		if _, err := ReadManagedManifest(bad, s); err == nil {
			t.Fatal("accepted ambiguous/nonmanaged job")
		}
	}
	manifest, _ := ReadManagedManifest(raw, s)
	var doc map[string]any
	_ = json.Unmarshal(manifest, &doc)
	doc["metadata"].(map[string]any)["namespace"] = "dev"
	foreign, _ := json.Marshal(doc)
	if _, err := ReplaceManagedManifest(raw, s, foreign); err == nil {
		t.Fatal("foreign manifest accepted")
	}
}

func TestRefreshNacosManifestReplacesDubboMetadataVariables(t *testing.T) {
	s := nacosSpec()
	target := nacosTarget()
	target.MetadataType = "local"
	plan, err := Render(s, Target{Kubeconfig: "/kube/config", Nacos: target})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ReadManagedManifest(ConfigXML(plan), s)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		raw, err = UpdateNacosManifest(raw, s, target)
		if err != nil {
			t.Fatal(err)
		}
		_, pod, err := readRuntimeDoc(raw)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, env := range pod.Containers[0].Env {
			if seen[env.Name] {
				t.Fatalf("reapplying the Nacos binding duplicated %s", env.Name)
			}
			seen[env.Name] = true
		}
		for _, name := range []string{"DUBBO_APPLICATION_METADATA_TYPE", "DUBBO_APPLICATION_METADATATYPE"} {
			if !seen[name] {
				t.Fatalf("reapplying the binding removed %s", name)
			}
		}
	}
}
