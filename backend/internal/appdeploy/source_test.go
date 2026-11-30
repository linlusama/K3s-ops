package appdeploy

import (
	"archive/zip"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseRecordHandlesEmptyJenkinsParameters(t *testing.T) {
	for _, identity := range []string{"unset", "empty", "platform-release-123456"} {
		for _, action := range []string{"built", "existing"} {
			t.Run(identity+"/"+action, func(t *testing.T) {
				dir := t.TempDir()
				repo := "registry.test/gold/course"
				cmd := exec.Command("sh", "-uc", gitReleaseRecordScript)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "DEPLOY_IMAGE=" + repo + "@sha256:" + strings.Repeat("a", 64), "IMAGE_REPOSITORY=" + repo, "SOURCE_BRANCH=release", "BUILD_NUMBER=42"}
				wantTag := repo + ":b42-dev"
				if action == "built" {
					cmd.Env = append(cmd.Env, "BUILT_IMAGE="+wantTag, "SOURCE_COMMIT="+strings.Repeat("b", 40))
				} else {
					cmd.Env = append(cmd.Env, "IMAGE_REFERENCE="+wantTag)
				}
				if identity != "unset" {
					value := identity
					if value == "empty" {
						value = ""
					}
					cmd.Env = append(cmd.Env, "RELEASE_ID="+value)
				}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s: %v", out, err)
				}
				var record map[string]string
				raw, err := os.ReadFile(filepath.Join(dir, "k3s-ops-release.json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &record); err != nil {
					t.Fatalf("invalid JSON %s: %v", raw, err)
				}
				if record["tag"] != wantTag || record["branch"] != "release" || record["repository"] != repo {
					t.Fatal(record)
				}
				if identity == "platform-release-123456" {
					if record["releaseId"] != identity {
						t.Fatal("platform identity changed")
					}
				} else if !strings.HasPrefix(record["releaseId"], "jenkins-42-") {
					t.Fatal("manual build has no identity", record)
				}
				if action == "existing" && record["commit"] != "" {
					t.Fatal("invented source commit")
				}
			})
		}
	}
	for _, missing := range []string{"digest", "repository", "branch", "tag"} {
		t.Run("required/"+missing, func(t *testing.T) {
			cmd := exec.Command("sh", "-uc", gitReleaseRecordScript)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			for key, value := range map[string]string{"DEPLOY_IMAGE": "digest", "IMAGE_REPOSITORY": "repository", "SOURCE_BRANCH": "branch", "BUILT_IMAGE": "tag"} {
				if value != missing {
					cmd.Env = append(cmd.Env, key+"=test-value")
				}
			}
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "缺少") {
				t.Fatalf("required value silently ignored: %s %v", out, err)
			}
			if _, err := os.Stat(filepath.Join(cmd.Dir, "k3s-ops-release.json")); !os.IsNotExist(err) {
				t.Fatal("incomplete release record written")
			}
		})
	}
}

// Execute the rendered build shell with no ARTIFACT_PATH/MAVEN_SETTINGS in its
// environment, matching Jenkins' behavior for empty declarative environment values.
func TestMavenArtifactSelectionWithOptionalEnvironmentUnset(t *testing.T) {
	for _, mode := range []string{"automatic", "explicit", "ambiguous", "missing"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			workspace := filepath.Join(root, "workspace with spaces")
			source := filepath.Join(workspace, "app-source")
			bin := filepath.Join(root, "bin")
			for _, dir := range []string{source, bin} {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			jar := func(name, manifest string) {
				t.Helper()
				path := filepath.Join(source, name)
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				z := zip.NewWriter(f)
				w, err := z.Create("META-INF/MANIFEST.MF")
				if err != nil {
					t.Fatal(err)
				}
				w.Write([]byte(manifest))
				for _, entry := range []string{"org/springframework/boot/loader/launch/JarLauncher.class", "BOOT-INF/classes/example/ServiceApplication.class"} {
					if _, err := z.Create(entry); err != nil {
						t.Fatal(err)
					}
				}
				z.Close()
				f.Close()
			}
			jar("api/target/api.jar", "Manifest-Version: 1.0\n")
			if mode != "missing" {
				jar("service/target/service.jar", "Manifest-Version: 1.0\nMain-Class: org.springframework.boot.loader.launch.JarLauncher\nStart-Class: example.ServiceApplication\n")
			}
			if mode == "ambiguous" || mode == "explicit" {
				jar("other/target/other.jar", "Main-Class: example.Other\n")
			}
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
				t.Fatal(err)
			}
			body := strings.Split(strings.Split(gitBuildStage, "sh '''")[1], "'''")[0]
			body = strings.ReplaceAll(body, "@MAVEN_CACHE_SETUP@", mavenCacheSetup)
			cmd := exec.Command("sh", "-c", body)
			cmd.Dir = source
			for _, e := range os.Environ() {
				if !strings.HasPrefix(e, "ARTIFACT_PATH=") && !strings.HasPrefix(e, "MAVEN_SETTINGS=") {
					cmd.Env = append(cmd.Env, e)
				}
			}
			cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"), "WORKSPACE="+workspace, "BUILD_CONTEXT=.", "BUILD_TEMPLATE=maven21", "JAVA_VERSION=21", "BUILT_IMAGE=registry.test/gold/course:qa", "MAVEN_CACHE=")
			if mode == "explicit" {
				cmd.Env = append(cmd.Env, "ARTIFACT_PATH=service/target/*.jar")
			}
			out, err := cmd.CombinedOutput()
			if mode == "ambiguous" || mode == "missing" {
				if err == nil || !strings.Contains(string(out), "需要恰好一个可执行 Jar") {
					t.Fatalf("unsafe selection: %s, %v", out, err)
				}
				if _, err := os.Stat(filepath.Join(workspace, ".app-build/application.jar")); !os.IsNotExist(err) {
					t.Fatal("invalid selection copied artifact")
				}
				return
			}
			if err != nil {
				t.Fatalf("build shell failed: %s, %v", out, err)
			}
			want, err := os.ReadFile(filepath.Join(source, "service/target/service.jar"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(workspace, ".app-build/application.jar"))
			if err != nil || string(got) != string(want) {
				t.Fatalf("wrong artifact copied: %v", err)
			}
		})
	}
}

func TestMavenCacheFallsBackWhenConfiguredDirectoryCannotBeCreated(t *testing.T) {
	for _, mode := range []string{"unwritable", "configured", "default"} {
		t.Run(mode, func(t *testing.T) {
			workspace := t.TempDir()
			cache := ""
			want := filepath.Join(workspace, ".maven-repository")
			if mode == "unwritable" {
				cache = "/dev/null/maven-cache"
			}
			if mode == "configured" {
				cache = filepath.Join(workspace, "shared-cache")
				want = cache
			}
			cmd := exec.Command("sh", "-ec", mavenCacheSetup+"\nprintf '%s' \"$MAVEN_CACHE\"")
			cmd.Env = append(os.Environ(), "WORKSPACE="+workspace, "MAVEN_CACHE="+cache)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.HasSuffix(string(out), want) {
				t.Fatalf("%s %v", out, err)
			}
			if info, err := os.Stat(want); err != nil || !info.IsDir() {
				t.Fatal("cache not prepared")
			}
		})
	}
}

func gitSpec() Spec {
	s := spec()
	s.Source = "git"
	s.Image = ""
	s.GitURL = "https://git.test/cyan/report.git"
	s.GitBranch = "release"
	s.BuildTemplate = "dockerfile"
	return s
}
func buildTarget() *BuildTarget {
	return &BuildTarget{GitCredential: "internal-git", GitPrefixes: []string{"https://git.test/cyan/"}, Repository: "registry.test/cyan/report", MavenSettings: "/data/maven/settings.xml", MavenCache: "/data/maven-cache/cyan"}
}
func TestGitBuildDoesNotRequireAnExistingImage(t *testing.T) {
	for _, template := range []string{"dockerfile", "maven8", "maven17", "maven21"} {
		t.Run(template, func(t *testing.T) {
			s := gitSpec()
			s.BuildTemplate = template
			p, err := Render(s, Target{NamespaceCAUID: "ca", NamespaceUID: "ns", Kubeconfig: "credential:kube-test-b", Build: buildTarget()})
			if err != nil {
				t.Fatal(err)
			}
			if p.Spec.Image != "" || p.ImageRepository != "registry.test/cyan/report" || !strings.Contains(p.Manifest, ":build-pending-test-b") {
				t.Fatal(p)
			}
			for _, v := range []string{"GitSCM", "credentialsId:env.SOURCE_CREDENTIAL", "GIT_BRANCH", "BUILD_IMAGE_ONLY", "docker build", "docker push", "archiveArtifacts", "k3s-ops-release.json", "SOURCE_COMMIT", "$DEPLOY_IMAGE", "@sha256:"} {
				if !strings.Contains(p.Jenkinsfile, v) {
					t.Fatalf("missing %s", v)
				}
			}
			if strings.Contains(p.Jenkinsfile, "@PUSH@") || strings.Contains(p.Jenkinsfile, "@NAMESPACE@") {
				t.Fatal("unexpanded pipeline token")
			}
			if strings.Index(p.Jenkinsfile, "stage('从源码构建镜像')") > strings.Index(p.Jenkinsfile, "stage('部署应用')") {
				t.Fatal("deployment before build")
			}
			config := ConfigXML(p)
			for _, v := range []string{"hudson.model.ChoiceParameterDefinition", "<name>GIT_BRANCH</name>", "BUILD_AND_DEPLOY", "CHECK_ONLY"} {
				if !strings.Contains(config, v) {
					t.Fatalf("initial parameter %s missing", v)
				}
			}
		})
	}
}
func TestGitInputsCannotChooseCredentialsOrAnotherBusinessRepository(t *testing.T) {
	for _, change := range []func(*Spec){func(s *Spec) { s.GitURL = "https://user:token@git.test/cyan/report.git" }, func(s *Spec) { s.GitURL = "https://git.test/cyan/report.git?token=secret" }, func(s *Spec) { s.GitURL = "https://git.test/cyan/../gold/report.git" }, func(s *Spec) { s.GitURL = "file:///tmp/repo" }, func(s *Spec) { s.GitURL = "https://git.test/cyan/%2e%2e/gold.git" }, func(s *Spec) { s.GitBranch = "release;touch /tmp/no" }, func(s *Spec) { s.GitBranch = "--upload-pack=evil" }, func(s *Spec) { s.BuildContext = "../other" }, func(s *Spec) { s.Dockerfile = "/tmp/Dockerfile" }, func(s *Spec) { s.ArtifactPath = "target/$(command).jar" }, func(s *Spec) { s.Image = "nginx:v1" }} {
		s := gitSpec()
		change(&s)
		if Validate(s) == nil {
			t.Fatalf("unsafe Git configuration accepted: %+v", s)
		}
	}
	for _, repo := range []string{"https://git.test/gold/report.git", "https://git.test/cyan-evil/report.git", "https://git.test.evil/cyan/report.git"} {
		s := gitSpec()
		s.GitURL = repo
		if ValidateBuildTarget(s, buildTarget()) == nil {
			t.Fatal("cross-business Git origin accepted")
		}
	}
	s := gitSpec()
	if _, err := Render(s, Target{Kubeconfig: "/kube/config"}); err == nil {
		t.Fatal("missing server build profile accepted")
	}
	p := buildTarget()
	p.RegistryCredential = "harbor-push"
	out, err := Render(s, Target{Kubeconfig: "/kube/config", Build: p})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Jenkinsfile, "withCredentials") || !strings.Contains(out.Jenkinsfile, "--password-stdin") || strings.Contains(out.Jenkinsfile, "docker login -p") {
		t.Fatal("registry credential handling invalid")
	}
}
