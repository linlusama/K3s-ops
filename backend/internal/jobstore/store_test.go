package jobstore

import (
	"path/filepath"
	"testing"
)

func TestTrackingMetadataAndStagesAreDetached(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "jobs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j := &Job{ID: "create-test", Type: "application-create", Params: map[string]any{"phase": "tracking"}, Stages: []Stage{{Name: "deploy"}}}
	if err := s.Create(j); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Get(j.ID)
	s.Mutate(j.ID, func(v *Job) error { v.Params["phase"] = "other"; v.Stages[0].Name = "changed"; return nil })
	if a.Params["phase"] != "tracking" || a.Stages[0].Name != "deploy" {
		t.Fatal("snapshot shares mutable tracking fields")
	}
}
func TestApplicationTrackingCanResumeAfterRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "jobs.jsonl")
	s, _ := Open(p)
	s.Create(&Job{ID: "deployment-test", Type: "application-create", Params: map[string]any{"phase": "tracking"}})
	s.Create(&Job{ID: "configuration-test", Type: "application-config", Params: map[string]any{"phase": "tracking"}})
	s.SetState("deployment-test", StateExecuting, "")
	s.SetState("configuration-test", StateVerifying, "等待健康注册")
	s.Close()
	r, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	j, _ := r.Get("deployment-test")
	if j.State != StateExecuting || j.Params["phase"] != "tracking" {
		t.Fatal("lost running Jenkins deployment on restart")
	}
	configuration, _ := r.Get("configuration-test")
	if configuration.State != StateVerifying || configuration.Params["phase"] != "tracking" {
		t.Fatal("lost configuration verification on restart")
	}
}
