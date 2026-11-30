package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCatalogAtomicRenameAndStaleEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	c, _ := Load(path)
	before := Entry{Namespace: "test-b", Kind: "deployment", Name: "api", BusinessGroup: "gold", JenkinsJob: "GOLD/TEST-B-API", MultiInstance: MITested, MinReplicas: 1, MaxReplicas: 5}
	if err := c.Upsert(before); err != nil {
		t.Fatal(err)
	}
	next := before
	next.DisplayName = "商城业务接口"
	if err := c.CompareAndSwap(before, &next); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(path)
	if err != nil || saved.Lookup("test-b", "deployment", "api") != next {
		t.Fatal("rename was not durable")
	}
	if err := c.CompareAndSwap(before, nil); err == nil {
		t.Fatal("stale delete allowed")
	}
	c.path = filepath.Join(t.TempDir(), "missing", "catalog.yaml")
	if err := c.CompareAndSwap(next, nil); err == nil {
		t.Fatal("expected disk failure")
	}
	if c.Lookup("test-b", "deployment", "api") != next {
		t.Fatal("failed disk write changed memory")
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("catalog permission changed")
	}
}

func TestCatalogResourceMigrationIsAtomicAndRejectsCollisions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	c, _ := Load(path)
	before := Entry{Namespace: "dev", Kind: "deployment", Name: "old", BusinessGroup: "gold", JenkinsJob: "SHOPAPP/DEV-OLD-BE-K8S"}
	c.Upsert(before)
	before = c.Lookup("dev", "deployment", "old")
	after := before
	after.Name = "new"
	after.ImageRepository = "registry/gold/old"
	c.Upsert(after)
	if e := c.Move(before, after); e == nil {
		t.Fatal("overwrote existing registration")
	}
	c.Delete("dev", "deployment", "new")
	if e := c.Move(before, after); e != nil {
		t.Fatal(e)
	}
	loaded, e := Load(path)
	if e != nil || len(loaded.List()) != 1 || loaded.Lookup("dev", "deployment", "new") != after {
		t.Fatal("migration was not atomic or durable")
	}
	if e := c.Move(before, after); e == nil {
		t.Fatal("stale migration allowed")
	}
}
