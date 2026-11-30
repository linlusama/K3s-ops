package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBusinessGroupPersistsWithoutChangingExistingGuards(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(path, []byte("entries:\n  - namespace: test-b\n    kind: deployment\n    name: app\n    multiInstance: single-only\n    minReplicas: 1\n    maxReplicas: 1\n    jenkinsJob: common/app-k8s\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	e := c.Lookup("test-b", "deployment", "app")
	if e.BusinessGroup != "" {
		t.Fatal(e)
	}
	e.BusinessGroup = "cyan"
	if err = c.Upsert(e); err != nil {
		t.Fatal(err)
	}
	c, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := c.Lookup("test-b", "deployment", "app")
	if got.BusinessGroup != "cyan" || got.MultiInstance != MISingleOnly || got.MinReplicas != 1 || got.MaxReplicas != 1 || got.JenkinsJob != "common/app-k8s" {
		t.Fatal(got)
	}
}

func TestDirectoryMetadataPersistsAndCanRestoreAutomaticValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	before := c.Lookup("dev", "deployment", "api")
	next := before
	next.DisplayName = "业务 API"
	next.DirectoryCode = "business-api"
	next.DirectoryCategory = "backend"
	next.DirectoryPurpose = "统一业务接口"
	next.BusinessGroup = "gold"
	if err = c.CompareAndSwap(before, &next); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Lookup("dev", "deployment", "api"); got != next {
		t.Fatal("directory information did not persist", got)
	}
	clear := next
	clear.DisplayName = ""
	clear.DirectoryCode = ""
	clear.DirectoryCategory = ""
	clear.DirectoryPurpose = ""
	if err = reloaded.CompareAndSwap(next, &clear); err != nil {
		t.Fatal(err)
	}
	again, _ := Load(path)
	if got := again.Lookup("dev", "deployment", "api"); got.DirectoryCode != "" || got.DisplayName != "" || got.BusinessGroup != "gold" {
		t.Fatal(got)
	}
}
