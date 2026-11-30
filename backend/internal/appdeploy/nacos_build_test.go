package appdeploy

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNacosSDKArtifactGateRejectsLegacyAndMissingClients(t *testing.T) {
	for _, version := range []string{"1.4.2", "2.5.3", "missing"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			os.Mkdir(filepath.Join(dir, ".app-build"), 0700)
			f, err := os.Create(filepath.Join(dir, ".app-build", "application.jar"))
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(f)
			if version != "missing" {
				_, err = z.Create("BOOT-INF/lib/nacos-client-" + version + ".jar")
			} else {
				_, err = z.Create("BOOT-INF/classes/Example.class")
			}
			if err != nil {
				t.Fatal(err)
			}
			z.Close()
			f.Close()
			command := exec.Command("sh", "-eu", "-c", nacosSDKCheck)
			command.Env = append(os.Environ(), "WORKSPACE="+dir)
			output, err := command.CombinedOutput()
			if (err == nil) != (version == "2.5.3") {
				t.Fatalf("Unexpected SDK acceptance %s: %v %s", version, err, output)
			}
		})
	}
}
func TestNacosBuildUpgradeIsIdempotentAndDoesNotTouchCheckout(t *testing.T) {
	script := "checkout(...)\n docker run maven clean package -DskipTests\ncp \"$jar\" \"$WORKSPACE/.app-build/application.jar\"\ndocker build image"
	first, err := upgradeNacosBuildScript(script)
	if err != nil {
		t.Fatal(err)
	}
	second, err := upgradeNacosBuildScript(first)
	if err != nil || first != second {
		t.Fatal("Repeated publishing changed the build baseline")
	}
	if strings.Count(first, nacosMavenArguments) != 1 || strings.Count(first, "K3SOPS_NACOS_SDK_CHECK") != 1 || !strings.HasPrefix(first, "checkout(...)\n") {
		t.Fatal("Build upgrade duplicated or changed checkout")
	}
	if strings.Index(first, "K3SOPS_NACOS_SDK_CHECK") > strings.Index(first, "docker build image") {
		t.Fatal("Legacy SDK was checked after image construction")
	}
}
