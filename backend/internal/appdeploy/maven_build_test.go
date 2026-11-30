package appdeploy

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMavenEntrypointCheckValidatesPackagedManifestClasses(t *testing.T) {
	const loader = "org.springframework.boot.loader.launch.JarLauncher"
	const correct = "com.example.store.goods.GoodsApplication"
	for _, scenario := range []struct {
		name, manifest string
		entries        []string
		ok             bool
	}{
		{"correct", "Main-Class: " + loader + "\nStart-Class: " + correct + "\n", []string{loader, correct}, true},
		{"old-template-package", "Main-Class: " + loader + "\nStart-Class: com.example.store.template.GoodsApplication\n", []string{loader, correct}, false},
		{"missing-start", "Main-Class: " + loader + "\n", []string{loader, correct}, false},
		{"missing-loader", "Main-Class: " + loader + "\nStart-Class: " + correct + "\n", []string{correct}, false},
		{"plain-jar", "Main-Class: example.Main\n", []string{"example.Main"}, true},
		{"plain-missing-main", "Main-Class: example.Main\n", []string{"example.Other"}, false},
		{"wrapped-crlf", "Main-Class: " + loader + "\r\nStart-Class: com.example.store.goods.\r\n GoodsApplication\r\n\r\nName: ignored\r\nStart-Class: other.Class\r\n", []string{loader, correct}, true},
		{"missing-main", "Start-Class: " + correct + "\n", []string{correct}, false},
		{"duplicate-main", "Main-Class: example.Main\nMain-Class: example.Other\n", []string{"example.Main", "example.Other"}, false},
		{"invalid-name", "Main-Class: example.Main;touch /tmp/unwanted\n", nil, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			build := filepath.Join(dir, ".app-build")
			if err := os.Mkdir(build, 0700); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(build, "application.jar"))
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(f)
			w, err := z.Create("META-INF/MANIFEST.MF")
			if err != nil {
				t.Fatal(err)
			}
			w.Write([]byte(scenario.manifest))
			for _, class := range scenario.entries {
				name := strings.ReplaceAll(class, ".", "/") + ".class"
				if class == correct {
					name = "BOOT-INF/classes/" + name
				}
				if _, err := z.Create(name); err != nil {
					t.Fatal(err)
				}
			}
			z.Close()
			f.Close()
			cmd := exec.Command("sh", "-eu", "-c", mavenJarCheck)
			cmd.Env = append(os.Environ(), "WORKSPACE="+dir)
			output, err := cmd.CombinedOutput()
			if (err == nil) != scenario.ok {
				t.Fatalf("incorrect artifact acceptance: %v %s", err, output)
			}
			if !scenario.ok && !strings.Contains(string(output), "尚未推送镜像或部署") {
				t.Fatalf("missing actionable failure: %s", output)
			}
		})
	}
}

func TestManagedMavenEntrypointUpgradePreservesJobAndSDKBaseline(t *testing.T) {
	for _, bound := range []bool{false, true} {
		s := gitSpec()
		s.BuildTemplate = "maven21"
		target := Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "credential:kube-test-b", Build: buildTarget()}
		if bound {
			s.Nacos = &NacosBinding{Profile: "test-b-cyan", Config: true, Discovery: true, Mode: "spring-import", FileExtension: "yaml", ServiceName: s.Name, Configs: []NacosConfigRef{{DataID: "report.yaml", Group: "CYAN_GROUP"}}}
			target.Nacos = &NacosTarget{Instance: "nacos", ServerAddr: "nacos:8848", Tenant: "test-b", Group: "CYAN_GROUP", Secret: "nacos-cyan", UsernameKey: "username", PasswordKey: "password", ConfigHashes: map[string]string{"CYAN_GROUP/report.yaml": strings.Repeat("a", 64)}}
		}
		plan, err := Render(s, target)
		if err != nil {
			t.Fatal(err)
		}
		raw := ConfigXML(plan)
		script, _ := PipelineScript(raw)
		old := strings.Replace(script, mavenJarCheck, "", 1)
		legacy, err := replacePipelineScript(raw, old)
		if err != nil {
			t.Fatal(err)
		}
		first, err := UpgradeManagedMavenBuild(legacy, s)
		if err != nil {
			t.Fatal(err)
		}
		second, err := UpgradeManagedMavenBuild(first, s)
		if err != nil || first != second {
			t.Fatal("upgrade is not idempotent", err)
		}
		updated, _ := PipelineScript(first)
		if strings.Count(updated, "K3SOPS_JAR_ENTRYPOINT_CHECK") != 1 || strings.Index(updated, "K3SOPS_JAR_ENTRYPOINT_CHECK") > strings.Index(updated, "DOCKER_BUILDKIT=0 docker build -t \"$BUILT_IMAGE\" \"$WORKSPACE/.app-build\"") {
			t.Fatal("entrypoint check is not before Maven image construction")
		}
		if strings.Replace(updated, mavenJarCheck, "", 1) != old {
			t.Fatal("unrelated pipeline settings changed")
		}
	}
}
