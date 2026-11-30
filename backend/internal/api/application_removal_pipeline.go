package api

import (
	"fmt"
	"os"
	"path/filepath"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/jobstore"
)

type applicationRemovalPipeline struct {
	Job    string `json:"job"`
	Action string `json:"action"`
	Reason string `json:"reason"`
	Hash   string `json:"-"`
	config string
}

func (s *Server) removalPipeline(state applicationIdentity) (*applicationRemovalPipeline, error) {
	if state.JenkinsJob == "" {
		return nil, nil
	}
	p := &applicationRemovalPipeline{Job: state.JenkinsJob, Action: "retain", Reason: "非本应用自动生成的专属流水线"}
	if s.jenkins == nil || !s.jenkins.Enabled() {
		return nil, gatewayErr(503, "Jenkins 未连接，无法核对应用流水线的清理范围")
	}
	raw, exists, err := s.jenkins.Config(p.Job)
	if err != nil {
		return nil, gatewayErr(503, "无法读取关联 Jenkins 流水线，请稍后重新核对删除范围")
	}
	if !exists {
		p.Action, p.Reason = "absent", "Jenkins 任务已不存在，仅清理平台关联"
		return p, nil
	}
	p.Hash, p.config = gatewayHash(raw), raw
	if _, err := appdeploy.ReadManagedManifest(raw, appdeploy.Spec{Namespace: state.Namespace, Kind: state.Kind, Name: state.Name, Business: state.Business}); err != nil {
		return p, nil
	}
	for _, e := range s.cat.List() {
		if normalizeJobPath(e.JenkinsJob) == p.Job && (e.Namespace != state.Namespace || e.Kind != state.Kind || e.Name != state.Name) {
			p.Reason = "其他业务应用仍关联此流水线"
			return p, nil
		}
	}
	// Failed draft creations may not have reached catalog registration. Do not
	// delete their shared pipeline merely because their catalog entry is absent.
	for _, j := range s.jobs.LatestTargets("", func(j *jobstore.Job) bool {
		return j.Type == "application-create" || j.Type == "application-config" || j.Type == "application-delete" && j.State == jobstore.StateSucceeded || j.Type == "application-migrate" && j.Params["cutover"] == true
	}) {
		job, _ := j.Params["jenkinsJob"].(string)
		if j.Type != "application-delete" && j.Type != "application-migrate" && normalizeJobPath(job) == p.Job && (j.Namespace != state.Namespace || j.Target != state.Kind+"/"+state.Name) {
			p.Reason = "其他应用的创建记录仍关联此流水线"
			return p, nil
		}
	}
	p.Action, p.Reason = "delete", "平台自动生成的专属流水线；脚本和该任务的 Jenkins 构建历史一并清理"
	return p, nil
}

func (s *Server) prepareRemovalPipeline(p *applicationRemovalPlan, backupDir string) error {
	if p.Pipeline == nil || p.Pipeline.Action != "delete" {
		return nil
	}
	current, err := s.removalPipeline(p.Identity)
	if err != nil {
		return err
	}
	if current == nil || current.Action != "delete" || current.Hash != p.Pipeline.Hash {
		return fmt.Errorf("Jenkins 流水线或应用关联已变化，尚未删除资源，请重新核对")
	}
	if err := s.jenkins.Idle(current.Job); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(backupDir, "jenkins-config.xml"), []byte(current.config), 0600); err != nil {
		return fmt.Errorf("流水线删除前备份失败，尚未删除资源")
	}
	next, err := appdeploy.SetPipelineDisabled(current.config, true)
	if err != nil {
		return err
	}
	if disabled, _ := appdeploy.PipelineDisabled(current.config); !disabled {
		next, err = s.jenkins.UpdatePipelineConfigSnapshot(current.Job, current.config, next)
		if err != nil {
			return err
		}
	} else {
		next = current.config
	}
	p.Pipeline.config = next
	// Disabled jobs cannot accept new builds; an already queued/running build
	// still blocks cleanup before any Kubernetes resource is removed.
	return s.jenkins.Idle(current.Job)
}

func (s *Server) removeApplicationPipeline(p *applicationRemovalPlan) error {
	if p.Pipeline == nil || p.Pipeline.Action != "delete" {
		return nil
	}
	current, err := s.removalPipeline(p.Identity)
	if err != nil {
		return err
	}
	if current != nil && current.Action == "absent" {
		return nil
	}
	if current == nil || current.Action != "delete" || current.config != p.Pipeline.config {
		return fmt.Errorf("关联流水线已变化，清理暂停；请重新核对删除范围")
	}
	return s.jenkins.DeletePipeline(p.Pipeline.Job, p.Pipeline.config)
}
