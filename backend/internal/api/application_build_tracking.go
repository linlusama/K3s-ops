package api

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
)

func validApplicationArtifact(j *jobstore.Job, number int64, a *jenkins.ApplicationArtifact) bool {
	repo, _ := j.Params["imageRepository"].(string)
	branch, _ := j.Params["gitBranch"].(string)
	if repo == "" || a.Repository != repo || a.ReleaseID != j.ID || a.Branch != branch {
		return false
	}
	imagePrefix := repo + "@sha256:"
	if !strings.HasPrefix(a.Image, imagePrefix) || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(strings.TrimPrefix(a.Image, imagePrefix)) {
		return false
	}
	if j.Params["action"] == "DEPLOY_EXISTING_IMAGE" {
		expected, _ := j.Params["image"].(string)
		return a.Tag == expected && publishImageInRepository(expected, repo) && a.Commit == ""
	}
	if !regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`).MatchString(a.Commit) {
		return false
	}
	pattern := `^` + regexp.QuoteMeta(fmt.Sprintf("%s:b%d-%s-", repo, number, j.Namespace)) + `[0-9]{10,16}-` + a.Commit[:12] + `$`
	return regexp.MustCompile(pattern).MatchString(a.Tag)
}
func (s *Server) resolveApplicationBuild(j *jobstore.Job, number int64) bool {
	if j.Params["source"] != "git" {
		return true
	}
	if image, _ := j.Params["image"].(string); strings.Contains(image, "@sha256:") {
		return true
	}
	a, err := s.jenkins.ApplicationArtifact(fmt.Sprint(j.Params["jenkinsJob"]), number)
	if err != nil {
		since, _ := j.Params["buildArtifactSince"].(string)
		if since == "" {
			_ = s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
				v.Params["buildArtifactSince"] = time.Now().UTC().Format(time.RFC3339)
				return nil
			})
		} else if at, e := time.Parse(time.RFC3339, since); e == nil && time.Since(at) > 10*time.Minute {
			s.jobs.EndStage(j.ID, "运行验证", false, jobstore.StateFailedVerify, "无法获取构建镜像记录")
			s.jobs.SetState(j.ID, jobstore.StateFailedVerify, "Jenkins 已完成，但无法获取本次构建的镜像记录；请核对构建产物与实际部署，不会自动重复发布")
			return false
		}
		s.jobs.SetState(j.ID, jobstore.StateVerifying, "Jenkins 已完成，正在读取本次 Git 构建的镜像摘要")
		return false
	}
	if !validApplicationArtifact(j, number, a) {
		s.jobs.EndStage(j.ID, "运行验证", false, jobstore.StateFailedVerify, "构建镜像记录不匹配")
		s.jobs.SetState(j.ID, jobstore.StateFailedVerify, "构建镜像记录与本次任务、业务仓库或分支不匹配，无法确认部署结果")
		return false
	}
	if err := s.jobs.Mutate(j.ID, func(v *jobstore.Job) error {
		v.Params["image"] = a.Image
		v.Params["imageTag"] = a.Tag
		v.Params["sourceCommit"] = a.Commit
		return nil
	}); err != nil {
		s.jobs.SetState(j.ID, jobstore.StateVerifying, "镜像结果保存失败，稍后继续核对")
		return false
	}
	j.Params["image"] = a.Image
	return true
}
