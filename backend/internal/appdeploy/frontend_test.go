package appdeploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
)

func frontendFixture(t *testing.T) (Spec, Plan) {
	t.Helper()
	s := spec()
	s.Name = "business-portal"
	s.ApplicationType = "frontend"
	s.Source, s.Image, s.GitURL, s.GitBranch = "git", "", "https://git.test/team/portal.git", "dev"
	s.BuildTemplate, s.BuildContext, s.Port = "node", ".", 80
	f := defaultFrontend()
	s.Frontend = &f
	p, err := Render(s, Target{Kubeconfig: "/private/kubeconfig", Build: &BuildTarget{GitCredential: "git-team", GitPrefixes: []string{"https://git.test/team/"}, Repository: "registry.test/team/portal"}})
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func TestFrontendPipelineAndWorkloadUseExplicitApplicationType(t *testing.T) {
	s, p := frontendFixture(t)
	if !strings.Contains(p.Job, "-FE-") {
		t.Fatal("frontend path was inferred from its name", p.Job)
	}
	for _, text := range []string{"FRONTEND_BUILD_COMMAND", "node:$FRONTEND_NODE_VERSION", "nginx -t", "FRONTEND_OUTPUT_DIR", "--cap-drop=ALL", "-e FRONTEND_BUILD_COMMAND", "params.ACTION!='DEPLOY_EXISTING_IMAGE'"} {
		if !strings.Contains(p.Jenkinsfile, text) {
			t.Fatal("missing frontend build behavior", text)
		}
	}
	manifest, err := ReadManagedManifest(ConfigXML(p), s)
	if err != nil {
		t.Fatal(err)
	}
	var workload appsv1.Deployment
	if err = json.Unmarshal(manifest, &workload); err != nil {
		t.Fatal(err)
	}
	container := workload.Spec.Template.Spec.Containers[0]
	if workload.Labels[ApplicationTypeLabel] != "frontend" || container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet.Path != "/" || container.ReadinessProbe.HTTPGet.Port.IntVal != 80 {
		t.Fatal("frontend identity or health probe missing")
	}
	for _, e := range container.Env {
		if strings.HasPrefix(e.Name, "SW_") || strings.HasPrefix(e.Name, "SPRING_") {
			t.Fatal("Java runtime added to frontend", e.Name)
		}
	}
	s.ApplicationType, s.Name, s.BuildTemplate, s.Frontend = "backend", "custom-fe", "maven21", nil
	if !strings.Contains(JobPath(s), "-BE-") {
		t.Fatal("explicit backend type lost", JobPath(s))
	}
}

func TestFrontendRejectsMismatchedBuildsAndEscapingOutput(t *testing.T) {
	s, _ := frontendFixture(t)
	for _, mode := range []string{"backend-node", "frontend-maven", "node-version", "package-manager", "empty-command", "escape", "root-output", "absolute-config", "nacos"} {
		t.Run(mode, func(t *testing.T) {
			bad := s
			f := *s.Frontend
			bad.Frontend = &f
			switch mode {
			case "backend-node":
				bad.ApplicationType = "backend"
			case "frontend-maven":
				bad.BuildTemplate = "maven21"
			case "node-version":
				f.NodeVersion = "22; env"
			case "package-manager":
				f.PackageManager = "shell"
			case "empty-command":
				f.BuildCommand = " "
			case "escape":
				f.OutputDir = "../credentials"
			case "root-output":
				f.OutputDir = "."
			case "absolute-config":
				f.NginxConfig = "/etc/passwd"
			case "nacos":
				bad.Nacos = &NacosBinding{}
			}
			if Validate(bad) == nil {
				t.Fatal("accepted invalid frontend settings")
			}
		})
	}
}

func TestFrontendPublishSettingsRoundTripAndLiteralCommandEscaping(t *testing.T) {
	s, p := frontendFixture(t)
	f := *s.Frontend
	f.BuildCommand = "printf '%s' \"${BUILD_ENV}\" && npm run build -- --mode dev\necho 'done'"
	s.Frontend = &f
	p, err := Render(s, Target{Kubeconfig: "/private/kubeconfig", Build: &BuildTarget{GitCredential: "git-team", GitPrefixes: []string{"https://git.test/team/"}, Repository: "registry.test/team/portal"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Jenkinsfile, `\${BUILD_ENV}`) {
		t.Fatal("command can interpolate Groovy")
	}
	raw := ConfigXML(p)
	settings, err := ReadPublishSettings(raw, s)
	if err != nil || settings.Frontend == nil || settings.Frontend.BuildCommand != f.BuildCommand || !PublishParametersMatch(raw, settings) {
		t.Fatal("frontend commands did not round-trip", err, settings.Frontend)
	}
	settings.Frontend.NodeVersion = "20"
	settings.Frontend.PackageManager = "pnpm"
	settings.Frontend.InstallCommand = "corepack pnpm install --frozen-lockfile"
	settings.Frontend.BuildCommand = "corepack pnpm build --mode test-b"
	settings.Frontend.OutputDir = "dist/build/h5"
	settings.Frontend.NginxConfig = "deploy/default.conf"
	settings.Runtime.Port = 8081
	next, _, err := ReplacePublishSettings(raw, s, settings)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadPublishSettings(next, s)
	if err != nil || Hash(got.Frontend) != Hash(settings.Frontend) || !PublishParametersMatch(next, settings) || !strings.Contains(next, `FRONTEND_PORT=&#34;8081&#34;`) {
		t.Fatal("saved frontend settings are inconsistent", err)
	}
	settings.ApplicationType = "backend"
	if _, _, err = ReplacePublishSettings(next, s, settings); err == nil {
		t.Fatal("silently changed a frontend into a backend")
	}
}

func TestFrontendBuildShellChecksActualOutputAndOptionalValues(t *testing.T) {
	for _, mode := range []string{"built", "missing-index", "escaping-link", "command-not-expanded-on-host"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "source with spaces")
			bin := filepath.Join(root, "bin")
			for _, dir := range []string{source, bin} {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			fake := `#!/bin/sh
set -eu
case "$1" in
 image) exit 0 ;;
 run)
   for arg do command=$arg; done
   if [ "$TEST_MODE" = command-not-expanded-on-host ]; then mkdir -p dist; printf '<html>test</html>' > dist/index.html
   else sh -eu -c "$command"; fi ;;
 build) printf '%s' built > "$WORKSPACE/image-built" ;;
 *) exit 1 ;;
esac
`
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fake), 0755); err != nil {
				t.Fatal(err)
			}
			command := "mkdir -p dist; printf '<html>test</html>' > dist/index.html"
			if mode == "missing-index" {
				command = "mkdir -p dist; printf 'only css' > dist/site.css"
			}
			if mode == "escaping-link" {
				command += "; ln -s ../private.txt dist/leak"
				_ = os.WriteFile(filepath.Join(source, "private.txt"), []byte("private"), 0600)
			}
			if mode == "command-not-expanded-on-host" {
				command = "echo $(touch \"$WORKSPACE/escaped\")"
			}
			cmd := exec.Command("sh", "-eu", "-c", `context=$(pwd); `+frontendBuildShell)
			cmd.Dir = source
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "WORKSPACE=" + root, "BUILD_CONTEXT=.", "BUILT_IMAGE=registry.test/frontend:test", "FRONTEND_NODE_VERSION=22", "FRONTEND_PACKAGE_MANAGER=npm", "FRONTEND_OUTPUT_DIR=dist", "FRONTEND_PORT=80", "FRONTEND_BUILD_COMMAND=" + command, "FRONTEND_INSTALL_COMMAND=true", "TEST_MODE=" + mode}
			output, err := cmd.CombinedOutput()
			wantOK := mode == "built" || mode == "command-not-expanded-on-host"
			if (err == nil) != wantOK {
				t.Fatalf("unexpected shell result: %v %s", err, output)
			}
			if wantOK {
				if _, err = os.Stat(filepath.Join(root, "image-built")); err != nil {
					t.Fatal("did not build the validated output", err)
				}
			}
			if _, err = os.Stat(filepath.Join(root, "escaped")); !os.IsNotExist(err) {
				t.Fatal("user command expanded in Jenkins host shell")
			}
		})
	}
}
