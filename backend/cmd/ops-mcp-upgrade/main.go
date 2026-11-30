// ops-mcp-upgrade adds the online gate only to proven managed pipelines.
// It never starts a build. Run without -apply to inspect compatibility.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run() error {
	path := flag.String("catalog", "", "当前服务台账")
	base := flag.String("jenkins-url", os.Getenv("K3SOPS_JENKINS_URL"), "Jenkins 地址")
	backup := flag.String("backup-dir", "", "私有备份目录")
	apply := flag.Bool("apply", false, "应用已核对的升级，不触发构建")
	flag.Parse()
	if *path == "" || (*apply && *backup == "") {
		return fmt.Errorf("必须指定台账；应用升级还需要备份目录")
	}
	cat, e := catalog.Load(*path)
	if e != nil {
		return e
	}
	client := jenkins.New(*base, os.Getenv("K3SOPS_JENKINS_USER"), os.Getenv("K3SOPS_JENKINS_TOKEN"))
	if !client.Enabled() {
		return fmt.Errorf("Jenkins 凭据未配置")
	}
	counts := map[string]int{}
	entries := cat.List()
	used := map[string]int{}
	for _, entry := range entries {
		if entry.JenkinsJob != "" {
			used[entry.JenkinsJob]++
		}
	}
	for _, entry := range entries {
		if entry.JenkinsJob == "" || entry.Kind != "deployment" || (entry.Namespace != "dev" && entry.Namespace != "test-b") {
			continue
		}
		status := ""
		detail := ""
		job := entry.JenkinsJob
		switch {
		case used[job] != 1:
			status = "shared-job"
		default:
			raw, exists, err := client.Config(job)
			if err != nil || !exists {
				status = "unavailable"
				break
			}
			spec := appdeploy.Spec{Namespace: entry.Namespace, Kind: entry.Kind, Name: entry.Name, Business: entry.BusinessGroup}
			if appdeploy.HasAutomationGate(raw, spec) {
				script, _ := appdeploy.PipelineScript(raw)
				if err = client.ValidatePipeline(script); err != nil {
					status = "validation-failed"
					detail = err.Error()
				} else {
					status = "ready"
				}
				break
			}
			next, err := appdeploy.UpgradeAutomationGate(raw, spec)
			if err != nil {
				status = "legacy-unadapted"
				detail = err.Error()
				break
			}
			script, _ := appdeploy.PipelineScript(next)
			if err = client.ValidatePipeline(script); err != nil {
				status = "validation-failed"
				detail = err.Error()
				break
			}
			if !*apply {
				status = "upgrade-ready"
				break
			}
			if err = client.Idle(job); err != nil {
				status = "busy-skipped"
				break
			}
			folder := filepath.Join(*backup, strings.ReplaceAll(job, "/", "__"))
			if err = os.MkdirAll(folder, 0700); err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(folder, "before.xml"), []byte(raw), 0600); err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(folder, "proposed.xml"), []byte(next), 0600); err != nil {
				return err
			}
			actual, err := client.UpdatePipelineConfigSnapshot(job, raw, next)
			if err != nil {
				status = "update-unconfirmed"
				detail = err.Error()
				break
			}
			if !appdeploy.HasAutomationGate(actual, spec) {
				status = "verification-failed"
				break
			}
			if err = os.WriteFile(filepath.Join(folder, "readback.xml"), []byte(actual), 0600); err != nil {
				return err
			}
			status = "upgraded"
		}
		counts[status]++
		json.NewEncoder(os.Stdout).Encode(map[string]any{"namespace": entry.Namespace, "app": entry.Name, "job": job, "status": status, "detail": detail})
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"summary": counts, "buildsTriggered": 0, "applied": *apply})
}
