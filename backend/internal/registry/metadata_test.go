package registry

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func informationFixture(t *testing.T) *Registry {
	t.Helper()
	path := filepath.Join(t.TempDir(), "env.yaml")
	if err := os.WriteFile(path, []byte("clusterId: test\nenvironments:\n- id: dev\n  name: 开发环境\n  kind: business\n  namespaces: [dev]\n- id: test\n  name: 测试环境\n  kind: business\n  namespaces: [test-b]\n- id: system\n  name: 系统域\n  kind: system\n  namespaces: [kube-system]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func TestInformationPersistsWithoutChangingResourceIdentity(t *testing.T) {
	r := informationFixture(t)
	if err := r.UpdateEnvironmentInfo("dev", Metadata{DisplayName: "研发联调", Owner: "研发组", Description: "开发环境\n共享约定"}, r.Revision()); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateNamespaceInfo("default", Metadata{DisplayName: "OCR 工具", Owner: "平台组", Description: "独立工具服务"}, "dev", r.Revision()); err != nil {
		t.Fatal(err)
	}
	if r.ResolveNamespace("default") != "dev" || r.ResolveNamespace("dev") != "dev" {
		t.Fatal("namespace mapping incorrect")
	}
	loaded, err := Load(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Revision() != r.Revision() || loaded.NamespaceMetadata("default").DisplayName != "OCR 工具" {
		t.Fatal("information changed across reload")
	}
	e, ok := loaded.EnvironmentByID("dev")
	if !ok || e.ID != "dev" || e.Kind != KindBusiness || e.State != StateActive || e.Name != "研发联调" || len(e.Namespaces) != 2 {
		t.Fatal(e)
	}
	e.Namespaces[0] = "accidental-mutation"
	if loaded.ResolveNamespace("dev") != "dev" {
		t.Fatal("snapshot aliased registry")
	}
	fresh, _ := loaded.EnvironmentByID("dev")
	if fresh.Namespaces[0] != "dev" {
		t.Fatal("caller mutated authoritative mapping")
	}
	if err = r.UpdateNamespaceInfo("default", Metadata{}, "", r.Revision()); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(r.path)
	if err != nil || loaded.ResolveNamespace("default") != UnassignedID || loaded.NamespaceMetadata("default") != (Metadata{}) || loaded.Revision() != r.Revision() {
		t.Fatal("detaching namespace or clearing metadata failed", err)
	}
}
func TestInformationRejectsStaleEditsAndProtectsSystemAndFrozenScopes(t *testing.T) {
	r := informationFixture(t)
	old := r.Revision()
	r.UpdateEnvironmentInfo("dev", Metadata{DisplayName: "新名称"}, old)
	if !errors.Is(r.UpdateNamespaceInfo("default", Metadata{Owner: "stale"}, "dev", old), ErrConflict) {
		t.Fatal("stale write accepted")
	}
	if err := r.UpdateNamespaceInfo("kube-system", Metadata{}, "dev", r.Revision()); err == nil {
		t.Fatal("system namespace moved")
	}
	if err := r.UpdateNamespaceInfo("default", Metadata{}, "system", r.Revision()); err == nil {
		t.Fatal("business namespace assigned to system")
	}
	if err := r.UpdateNamespaceInfo("default", Metadata{}, "missing", r.Revision()); err == nil {
		t.Fatal("nonexistent environment accepted")
	}
	if err := r.SetState("dev", StateFrozen); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateNamespaceInfo("default", Metadata{}, "dev", r.Revision()); err == nil {
		t.Fatal("assignment bypassed freeze")
	}
	if err := r.UpdateNamespaceInfo("kube-system", Metadata{Owner: "平台"}, "system", r.Revision()); err != nil {
		t.Fatal("system metadata cannot be edited", err)
	}
}
func TestFailedInformationWritesNeverChangeMemoryOrLoseMappings(t *testing.T) {
	for _, operation := range []string{"metadata", "assignment", "create", "freeze"} {
		t.Run(operation, func(t *testing.T) {
			r := informationFixture(t)
			before := r.Revision()
			r.path = filepath.Join(t.TempDir(), "missing", "env.yaml")
			var err error
			switch operation {
			case "metadata":
				err = r.UpdateEnvironmentInfo("dev", Metadata{DisplayName: "不应生效"}, before)
			case "assignment":
				err = r.UpdateNamespaceInfo("default", Metadata{Owner: "不应生效"}, "dev", before)
			case "create":
				err = r.AddEnvironment(Environment{ID: "new", Name: "新环境", Kind: KindBusiness, Namespaces: []string{"new"}})
			case "freeze":
				err = r.SetState("dev", StateFrozen)
			}
			if !errors.Is(err, ErrPersistence) || r.Revision() != before {
				t.Fatal("failed write changed memory", err)
			}
		})
	}
}
func TestConcurrentInformationEditsCannotOverwriteOneAnother(t *testing.T) {
	r := informationFixture(t)
	revision := r.Revision()
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, name := range []string{"甲", "乙"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			errs <- r.UpdateEnvironmentInfo("dev", Metadata{DisplayName: name}, revision)
		}(name)
	}
	wg.Wait()
	close(errs)
	saved, conflicted := 0, 0
	for err := range errs {
		if err == nil {
			saved++
		} else if errors.Is(err, ErrConflict) {
			conflicted++
		} else {
			t.Fatal(err)
		}
	}
	if saved != 1 || conflicted != 1 {
		t.Fatal(saved, conflicted)
	}
}
func TestInformationValidation(t *testing.T) {
	for _, m := range []Metadata{{DisplayName: " bad"}, {Owner: "bad\nowner"}, {Description: "bad\x00value"}} {
		if ValidateMetadata(m, false) == nil {
			t.Fatal("invalid metadata accepted")
		}
	}
	if ValidateMetadata(Metadata{}, true) == nil {
		t.Fatal("empty environment name accepted")
	}
}
