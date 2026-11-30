package jenkins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
)

// Opt-in integration test: server-rendered plans, real namespace credentials, CHECK_ONLY only.
func TestLiveBusinessLayout(t *testing.T) {
	dir := os.Getenv("K3SOPS_LAYOUT_SMOKE_PLANS")
	if dir == "" {
		t.Skip("real Jenkins integration is opt-in")
	}
	c := New(os.Getenv("K3SOPS_LAYOUT_SMOKE_URL"), os.Getenv("K3SOPS_LAYOUT_SMOKE_USER"), os.Getenv("K3SOPS_LAYOUT_SMOKE_TOKEN"))
	for _, ns := range []string{"dev", "test-b"} {
		t.Run(ns, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join(dir, ns+"-plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			var p appdeploy.Plan
			if json.Unmarshal(b, &p) != nil || !strings.Contains(p.Spec.Name, "codex-layout-qa-") || p.Spec.Namespace != ns {
				t.Fatal("invalid isolated test plan")
			}
			if _, exists, err := c.Config(p.Job); err != nil || exists {
				t.Fatal("test job must not exist")
			}
			if err := c.EnsurePipelineFolder(p.Job); err != nil {
				t.Fatal(err)
			}
			if err := c.EnsureEnvironmentView(p.Job, ns); err != nil {
				t.Fatal(err)
			}
			if err := c.CreateManagedPipeline(p.Job, appdeploy.ConfigXML(p)); err != nil {
				t.Fatal(err)
			}
			defer func() {
				code, _, e := c.do("POST", jobAPIPath(p.Job)+"/doDelete")
				if e != nil || code != 200 {
					t.Errorf("test job cleanup failed: HTTP %d", code)
				}
				if _, exists, e := c.Config(p.Job); e != nil || exists {
					t.Error("test job remains")
				}
			}()
			if err := c.IncludeInEnvironmentView(p.Job, ns); err != nil {
				t.Fatal(err)
			}
			if config, exists, e := c.Config(p.Job); e != nil || !exists || !appdeploy.MatchesConfig(config, p) {
				t.Fatal("created configuration doesn't match preview")
			}
			queue, e := c.TriggerWithParams(p.Job, map[string]string{"IMAGE_REFERENCE": p.Spec.Image, "REPLICAS": "1", "CREATE_ONLY": "true", "CHECK_ONLY": "true", "RELEASE_ID": "layout-smoke-20261022-" + ns})
			if e != nil {
				t.Fatal(e)
			}
			var number int64
			deadline := time.Now().Add(90 * time.Second)
			for time.Now().Before(deadline) {
				if number == 0 {
					_, _, number, _ = c.QueueItem(queue)
				}
				if number > 0 {
					info, e := c.Build(p.Job, number)
					if e == nil && !info.Building {
						if info.Result != "SUCCESS" {
							t.Fatalf("CHECK_ONLY result %s", info.Result)
						}
						return
					}
				}
				time.Sleep(time.Second)
			}
			t.Fatal("Jenkins CHECK_ONLY did not finish")
		})
	}
}
