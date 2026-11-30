package releases

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDurableIdentityAndWorkloadLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "releases.json")
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	r := Record{ID: "request-one", Actor: "admin", Fingerprint: "hash", Job: "a", Branch: "feature/last-used", Parameters: map[string]string{"GIT_BRANCH": "feature/last-used"}, CreatedAt: time.Now(), Status: Status{Phase: "queued"}, Before: []Target{{Namespace: "test-b", Name: "app"}}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, e := s.Begin(r)
			if e != nil {
				t.Error(e)
			}
			if ok {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if created != 1 {
		t.Fatal(created)
	}
	s, e = Open(path)
	if e != nil {
		t.Fatal(e)
	}
	old, ok := s.Get(r.ID)
	if !ok || old.Fingerprint != "hash" {
		t.Fatal(old)
	}
	other := r
	other.ID = "other"
	other.Job = "another-job"
	if _, _, e = s.Begin(other); e == nil {
		t.Fatal("shared workload not locked")
	}
	other = r
	other.Actor = "someone"
	if _, _, e = s.Begin(other); e == nil {
		t.Fatal("cross actor replay allowed")
	}
	old.Before[0].Name = "tampered"
	old.Parameters["GIT_BRANCH"] = "tampered"
	persisted, _ := s.Get(r.ID)
	if persisted.Before[0].Name != "app" || persisted.Branch != "feature/last-used" || persisted.Parameters["GIT_BRANCH"] != "feature/last-used" {
		t.Fatal("shallow copy")
	}
	if e = s.Update(r.ID, func(v *Record) { v.Status.Phase = "success" }); e != nil {
		t.Fatal(e)
	}
	other = r
	other.ID = "next"
	if _, ok, e = s.Begin(other); e != nil || !ok {
		t.Fatal(ok, e)
	}
}
func TestCorruptStoreAndWriteFailureFailClosed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state")
	os.WriteFile(p, []byte("broken"), 0600)
	if _, e := Open(p); e == nil {
		t.Fatal("corruption accepted")
	}
	s, _ := Open(p + "/nested")
	if s != nil {
		t.Fatal("file accepted as directory")
	}
	s = &Store{path: p + "/nested"}
	if _, _, e := s.Begin(Record{ID: "one"}); e == nil {
		t.Fatal("write failure ignored")
	}
	if len(s.List()) != 0 {
		t.Fatal("unpersisted operation retained")
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "broken") {
		t.Fatal("old file changed")
	}
}
