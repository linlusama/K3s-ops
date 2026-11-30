package jenkins

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Opt-in smoke test. These temporary pipelines only sleep, never check out
// business repositories, access credentials, or mutate Kubernetes resources.
func TestLiveCancellationSmoke(t *testing.T) {
	if os.Getenv("K3SOPS_CANCEL_SMOKE") != "1" {
		t.Skip("real Jenkins cancellation is opt-in")
	}
	c := New(os.Getenv("K3SOPS_CANCEL_SMOKE_URL"), os.Getenv("K3SOPS_CANCEL_SMOKE_USER"), os.Getenv("K3SOPS_CANCEL_SMOKE_TOKEN"))
	if !c.Enabled() {
		t.Fatal("missing smoke connection")
	}
	for _, mode := range []string{"queue", "build"} {
		t.Run(mode, func(t *testing.T) {
			name := fmt.Sprintf("cancel-selftest-%d-%s", time.Now().UnixMilli(), mode)
			job := fmt.Sprintf("SHOPAPP/DEV-SHOP-APP-CANCEL-SELFTEST-%d-%s-BE-K8S", time.Now().UnixMilli(), strings.ToUpper(mode))
			quiet := 0
			if mode == "queue" {
				quiet = 600
			}
			config := fmt.Sprintf(`<flow-definition><description>临时取消发布自测：仅等待，不访问集群或业务代码</description><keepDependencies>false</keepDependencies><properties/><definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition"><script>sleep time: 600, unit: 'SECONDS'</script><sandbox>true</sandbox></definition><triggers/><disabled>false</disabled><quietPeriod>%d</quietPeriod></flow-definition>`, quiet)
			if err := c.CreateManagedPipeline(job, config); err != nil {
				t.Fatal(err)
			}
			var queue string
			var number int64
			defer func() {
				if queue != "" {
					for i := 0; i < 10; i++ {
						v, e := c.CancelExecution(job, queue, number, name)
						if e == nil && v.Stopped {
							break
						}
						time.Sleep(time.Second)
					}
				}
				raw, exists, e := c.Config(job)
				if e != nil || !exists {
					t.Error("cannot read smoke job for cleanup")
					return
				}
				disabled, e := c.UpdatePipelineConfigSnapshot(job, raw, strings.Replace(raw, "<disabled>false</disabled>", "<disabled>true</disabled>", 1))
				if e != nil {
					t.Error(e)
					return
				}
				if e = c.DeletePipeline(job, disabled); e != nil {
					t.Error(e)
				}
			}()
			var err error
			queue, err = c.Trigger(job)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "build" {
				for end := time.Now().Add(35 * time.Second); time.Now().Before(end); {
					_, _, number, err = c.QueueItem(queue)
					if err == nil && number > 0 {
						break
					}
					time.Sleep(time.Second)
				}
				if number == 0 {
					t.Fatal("sleep pipeline did not start")
				}
			}
			started := time.Now()
			for time.Since(started) < 30*time.Second {
				v, e := c.CancelExecution(job, queue, number, name)
				if e != nil {
					t.Fatal(e)
				}
				if v.Number > 0 {
					number = v.Number
				}
				if v.Stopped {
					t.Logf("%s confirmed stopped in %s", mode, time.Since(started).Round(time.Millisecond))
					return
				}
				time.Sleep(time.Second)
			}
			t.Fatal("stop was not confirmed promptly")
		})
	}
}
