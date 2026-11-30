package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/releaserecords"
	"k3s-ops/backend/internal/releases"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var digestRE = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var requestIDRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{12,100}$`)

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (s *Server) StartReleases(ctx context.Context) error {
	var err error
	s.releases, err = releases.Open(filepath.Join(s.cfg.DataDir, "releases.json"))
	if err != nil {
		return err
	}
	s.releaseRecords, err = releaserecords.Open(filepath.Join(s.cfg.DataDir, "release-records"))
	if err != nil {
		return fmt.Errorf("发布单存储: %w", err)
	}
	s.rollbackJob = os.Getenv("K3SOPS_ROLLBACK_JOB")
	if s.rollbackJob != "" {
		raw, e := os.ReadFile(os.Getenv("K3SOPS_ROLLBACK_TARGETS"))
		if e != nil {
			return fmt.Errorf("回滚登记文件: %w", e)
		}
		if e = json.Unmarshal(raw, &s.rollbackTargets); e != nil {
			return e
		}
	}
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			s.syncReleases(ctx)
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return nil
}
func (s *Server) handleReleases(c *gin.Context) {
	s = s.forRequest(c)
	if s.releases == nil {
		Fail(c, 503, "发布历史未初始化")
		return
	}
	all := s.releases.List()
	out := make([]releases.Record, 0)
	visible := 0
	for _, r := range all {
		if !s.allowedRelease(r) {
			continue
		}
		if visible < 100 || releases.Active(r) {
			out = append(out, r)
		}
		visible++
	}
	s.OK(c, out)
}
func (s *Server) linkedTargets(job string) []catalog.Entry {
	out := []catalog.Entry{}
	for _, e := range s.cat.List() {
		if normalizeJobPath(e.JenkinsJob) == job {
			out = append(out, e)
		}
	}
	return out
}
func (s *Server) imageRepo(image string) (repo, ref string, err error) {
	u, e := url.Parse(s.harbor.BaseURL)
	if e != nil || u.Host == "" {
		return "", "", fmt.Errorf("Harbor 未配置")
	}
	if !strings.HasPrefix(image, u.Host+"/") {
		return "", "", fmt.Errorf("当前镜像不属于已关联的 Harbor")
	}
	image = strings.TrimPrefix(image, u.Host+"/")
	if p := strings.Index(image, "@"); p >= 0 {
		return image[:p], image[p+1:], nil
	}
	p := strings.LastIndex(image, ":")
	if p < 0 {
		return image, "latest", nil
	}
	return image[:p], image[p+1:], nil
}
func (s *Server) snapshot(ctx context.Context, ns, name string) (releases.Target, error) {
	return s.deploymentSnapshot(ctx, ns, name, false)
}

// Runtime verification supports initialization/agent containers. Rollback keeps
// the existing stricter snapshot contract until their lifecycle is supported.
func (s *Server) runtimeSnapshot(ctx context.Context, ns, name string) (releases.Target, error) {
	return s.deploymentSnapshot(ctx, ns, name, true)
}

func (s *Server) deploymentSnapshot(ctx context.Context, ns, name string, allowInit bool) (releases.Target, error) {
	return s.deploymentContainerSnapshot(ctx, ns, name, allowInit, "")
}

func (s *Server) deploymentContainerSnapshot(ctx context.Context, ns, name string, allowInit bool, container string) (releases.Target, error) {
	t := releases.Target{Namespace: ns, Name: name}
	d, err := s.clientset.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return t, fmt.Errorf("读取工作负载 %s/%s: %w", ns, name, err)
	}
	containers := d.Spec.Template.Spec.Containers
	if container == "" && len(containers) != 1 || !allowInit && len(d.Spec.Template.Spec.InitContainers) > 0 {
		return t, fmt.Errorf("该工作负载包含多个容器或初始化容器，尚未开放单镜像回滚")
	}
	index := 0
	if container != "" {
		index = slices.IndexFunc(containers, func(row corev1.Container) bool { return row.Name == container })
		if index < 0 {
			return t, fmt.Errorf("目标容器已变更")
		}
	}
	c := containers[index]
	t.Container = c.Name
	t.Image = c.Image
	t.UID = string(d.UID)
	t.ResourceVersion = d.ResourceVersion
	if d.Spec.Replicas != nil {
		t.Replicas = *d.Spec.Replicas
	} else {
		t.Replicas = 1
	}
	tmpl := d.Spec.Template.DeepCopy()
	tmpl.Spec.Containers[index].Image = ""
	t.ConfigHash = hashJSON(tmpl)
	t.Ready = !d.Spec.Paused && (t.Replicas > 0 || container != "") && d.Status.ObservedGeneration >= d.Generation && d.Status.ReadyReplicas == t.Replicas && d.Status.UpdatedReplicas == t.Replicas && d.Status.AvailableReplicas == t.Replicas && d.Status.Replicas == t.Replicas
	// Bind the digest to running containers, never assume a mutable tag still points at them.
	selector, e := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	if e != nil {
		return t, e
	}
	rss, e := s.clientset.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if e != nil {
		return t, e
	}
	const revisionAnnotation = "deployment.kubernetes.io/revision"
	revision := d.Annotations[revisionAnnotation]
	// Map membership identifies ownership. The value marks the observed rollout.
	owners := map[string]bool{}
	for _, rs := range rss.Items {
		for _, o := range rs.OwnerReferences {
			if o.UID == d.UID && o.Controller != nil && *o.Controller {
				owners[string(rs.UID)] = d.Status.ObservedGeneration >= d.Generation && revision != "" && rs.Annotations[revisionAnnotation] == revision
			}
		}
	}
	pods, e := s.clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if e != nil {
		return t, e
	}
	count := int32(0)
	digests := map[string]bool{}
	matching := true
	for _, p := range pods.Items {
		if p.DeletionTimestamp != nil {
			continue
		}
		var owned, currentRevision bool
		for _, o := range p.OwnerReferences {
			if current, ok := owners[string(o.UID)]; ok && o.Controller != nil && *o.Controller {
				owned, currentRevision = true, current
				break
			}
		}
		if !owned {
			continue
		}
		if currentRevision && t.ImagePullError == "" {
			if err := podImagePullFailure(&p); err != nil {
				t.ImagePullError = err.Error()
			}
		}
		count++
		if allowInit && !initializationReady(d.Spec.Template.Spec.InitContainers, p.Status.InitContainerStatuses) {
			matching = false
		}
		found := false
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == c.Name {
				found = true
				parts := strings.Split(cs.ImageID, "@")
				if len(parts) != 2 || !digestRE.MatchString(parts[1]) {
					matching = false
				} else {
					digests[parts[1]] = true
				}
				if !cs.Ready {
					matching = false
				}
			}
		}
		if !found {
			matching = false
		}
	}
	if len(digests) == 1 {
		for digest := range digests {
			t.Digest = digest
		}
	}
	t.Ready = t.Ready && matching && count == t.Replicas && (t.Replicas == 0 || t.Digest != "")
	return t, nil
}

type rollbackVersion struct {
	Digest        string   `json:"digest"`
	Tags          []string `json:"tags"`
	PushedAt      string   `json:"pushedAt"`
	PublishedAt   string   `json:"publishedAt,omitempty"`
	Number        int64    `json:"number"`
	Job           string   `json:"job,omitempty"`
	Verified      bool     `json:"verified"`
	Current       bool     `json:"current"`
	Available     bool     `json:"available"`
	ConfigChanged bool     `json:"configChanged"`
}

func (s *Server) rollbackTarget(ctx context.Context, job, ns, name string) (releases.Target, error) {
	entries := s.linkedTargets(job)
	if len(entries) != 1 {
		return releases.Target{}, fmt.Errorf("该流水线关联 %d 个工作负载；第一版仅开放独立应用回滚", len(entries))
	}
	e := entries[0]
	if e.Namespace != ns || e.Name != name || e.Kind != "deployment" {
		return releases.Target{}, fmt.Errorf("回滚目标与服务台账不一致")
	}
	if s.reg.NamespaceFrozen(ns) {
		return releases.Target{}, fmt.Errorf("目标环境已冻结")
	}
	t, err := s.snapshot(ctx, ns, name)
	if err != nil {
		return t, err
	}
	repo, _, err := s.imageRepo(t.Image)
	if err != nil {
		return t, err
	}
	u, _ := url.Parse(s.harbor.BaseURL)
	allowed, ok := s.rollbackTargets[ns+"/"+name]
	if !ok || allowed.Container != t.Container || allowed.Repository != u.Host+"/"+repo {
		return t, fmt.Errorf("该应用尚未登记到指定版本回滚流程")
	}
	if t.Replicas < 1 {
		return t, fmt.Errorf("应用当前副本为零，请先确认运行计划")
	}
	return t, nil
}
func (s *Server) versions(t releases.Target) ([]rollbackVersion, error) {
	repo, _, err := s.imageRepo(t.Image)
	if err != nil {
		return nil, err
	}
	artifacts, err := s.harbor.Artifacts(repo)
	if err != nil {
		return nil, err
	}
	rows := make([]rollbackVersion, 0, len(artifacts))
	seen := map[string]bool{}
	for _, a := range artifacts {
		if !digestRE.MatchString(a.Digest) {
			continue
		}
		v := rollbackVersion{Digest: a.Digest, Tags: []string{}, PushedAt: a.PushTime, Current: a.Digest == t.Digest, Available: true}
		for _, tag := range a.Tags {
			v.Tags = append(v.Tags, tag.Name)
		}
		rows = append(rows, v)
		seen[a.Digest] = true
	}
	// Only persisted, observed runtime verification qualifies as a recommended version.
	for _, r := range s.releases.List() {
		if r.Status.Phase != "success" {
			continue
		}
		for _, a := range r.After {
			if a.Namespace != t.Namespace || a.Name != t.Name || a.Container != t.Container || a.Digest == "" || !a.Ready {
				continue
			}
			ar, _, e := s.imageRepo(a.Image)
			if e != nil || ar != repo {
				continue
			}
			if !seen[a.Digest] {
				rows = append(rows, rollbackVersion{Digest: a.Digest, Tags: []string{}, Current: a.Digest == t.Digest})
				seen[a.Digest] = true
			}
			for i := range rows {
				v := &rows[i]
				if v.Digest == a.Digest && !v.Verified {
					v.Verified = true
					v.PublishedAt = r.CreatedAt.Format(time.RFC3339)
					v.Number = r.Number
					v.Job = r.ExecutionJob
					if r.FinishedAt != nil {
						v.PublishedAt = r.FinishedAt.Format(time.RFC3339)
					}
					v.ConfigChanged = a.ConfigHash != t.ConfigHash
					break
				}
			}
		}
	}
	if s.scope != nil {
		out := []rollbackVersion{}
		for _, v := range rows {
			tags := []string{}
			for _, tag := range v.Tags {
				if s.scopedTag(tag, t.Namespace) {
					tags = append(tags, tag)
				}
			}
			v.Tags = tags
			if v.Current || v.Verified || len(tags) > 0 {
				out = append(out, v)
			}
		}
		rows = out
	}
	return rows, nil
}
func (s *Server) handleRollbackOptions(c *gin.Context) {
	s = s.forRequest(c)
	if s.releases == nil {
		Fail(c, 503, "发布历史未初始化")
		return
	}
	job := normalizeJobPath(c.Query("job"))
	entries := s.linkedTargets(job)
	if s.rollbackJob == "" {
		s.OK(c, gin.H{"supported": false, "reason": "Jenkins 指定版本回滚流程尚未配置", "targets": entries})
		return
	}
	if len(entries) != 1 || entries[0].Kind != "deployment" {
		s.OK(c, gin.H{"supported": false, "reason": "第一版仅开放独立 Deployment；共享流水线需成组回滚", "targets": entries})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	t, err := s.rollbackTarget(ctx, job, entries[0].Namespace, entries[0].Name)
	if err != nil {
		s.OK(c, gin.H{"supported": false, "reason": err.Error(), "targets": entries})
		return
	}
	rows, err := s.versions(t)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	s.OK(c, gin.H{"supported": true, "current": t, "versions": rows, "targets": entries, "executionJob": s.rollbackJob})
}

type rollbackRequest struct {
	RequestID           string `json:"requestId"`
	Job                 string `json:"job"`
	Namespace           string `json:"namespace"`
	Name                string `json:"name"`
	Digest              string `json:"digest"`
	ExpectedUID         string `json:"expectedUID"`
	ExpectedVersion     string `json:"expectedVersion"`
	Reason              string `json:"reason"`
	UnverifiedConfirmed bool   `json:"unverifiedConfirmed"`
}

func (s *Server) handleRollback(c *gin.Context) {
	s = s.forRequest(c)
	var q rollbackRequest
	if c.ShouldBindJSON(&q) != nil || !requestIDRE.MatchString(q.RequestID) || !digestRE.MatchString(q.Digest) || strings.TrimSpace(q.Reason) == "" || len(q.Reason) > 1200 {
		Fail(c, 400, "请填写有效的版本、请求编号和回滚原因")
		return
	}
	if s.releases == nil || s.rollbackJob == "" {
		Fail(c, 503, "回滚流程未配置")
		return
	}
	q.Job = normalizeJobPath(q.Job)
	if !s.authorizeApplicationJob(c.Request.Context(), actor(c), q.Job, "jenkins.rollback") {
		Fail(c, 403, "当前账号没有此环境、业务或应用类型的回滚权限")
		return
	}
	fp := hashJSON(q)
	if old, ok := s.releases.Get(q.RequestID); ok {
		if old.Actor != actor(c) || old.Fingerprint != fp {
			Fail(c, 409, "请求编号冲突")
			return
		}
		s.OK(c, old)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	t, err := s.rollbackTarget(ctx, q.Job, q.Namespace, q.Name)
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	if t.UID != q.ExpectedUID || t.ResourceVersion != q.ExpectedVersion {
		Fail(c, 409, "工作负载已发生变化，请刷新版本列表并重新核对")
		return
	}
	if t.Digest == q.Digest {
		Fail(c, 409, "目标版本已在运行，无需回滚")
		return
	}
	rows, err := s.versions(t)
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	var selected *rollbackVersion
	for i := range rows {
		if rows[i].Digest == q.Digest {
			selected = &rows[i]
			break
		}
	}
	if selected == nil || !selected.Available {
		Fail(c, 409, "目标镜像已不存在，请刷新版本列表")
		return
	}
	if !selected.Verified && !q.UnverifiedConfirmed {
		Fail(c, 400, "该镜像没有当前环境的成功运行记录，请确认环境与配置兼容性")
		return
	}
	if err = s.jenkins.Idle(q.Job); err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	repo, _, err := s.imageRepo(t.Image)
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	u, _ := url.Parse(s.harbor.BaseURL)
	target := u.Host + "/" + repo + "@" + q.Digest
	label := strings.Join(selected.Tags, ", ")
	if label == "" {
		label = q.Digest
	}
	r := releases.Record{ID: q.RequestID, Fingerprint: fp, App: t.Name, Job: q.Job, ExecutionJob: s.rollbackJob, Namespace: t.Namespace, Mode: "rollback", Actor: actor(c), Reason: strings.TrimSpace(q.Reason), CreatedAt: time.Now().UTC(), Before: []releases.Target{t}, After: []releases.Target{}, TargetDigest: q.Digest, TargetLabel: label, Status: releases.Status{Job: q.Job, Phase: "queued", Detail: "目标镜像已确认，正在提交 Jenkins"}}
	r, created, err := s.releases.Begin(r)
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	if !created {
		s.OK(c, r)
		return
	}
	params := map[string]string{"NAMESPACE": t.Namespace, "DEPLOYMENT": t.Name, "CONTAINER": t.Container, "TARGET_IMAGE": target, "EXPECTED_IMAGE": t.Image, "EXPECTED_UID": t.UID, "EXPECTED_VERSION": t.ResourceVersion, "RELEASE_ID": r.ID}
	s.dispatchRelease(c, r, params)
}
func (s *Server) dispatchRelease(c *gin.Context, r releases.Record, params map[string]string) {
	if strings.HasPrefix(r.ExecutionJob, "K3S-PLATFORM/") {
		copy := map[string]string{}
		for k, v := range params {
			copy[k] = v
		}
		copy["RELEASE_ID"] = r.ID
		params = copy
	}
	queue, err := s.jenkins.TriggerWithParams(r.ExecutionJob, params)
	updateErr := s.releases.Update(r.ID, func(v *releases.Record) {
		v.QueueURL = queue
		if v.CancelRequestedAt != nil {
			return
		}
		if err != nil || queue == "" {
			v.Status.Phase = "unknown"
			v.Status.Detail = "提交结果待核对；请勿重复发布。"
			if err != nil {
				v.Status.Detail += err.Error()
				if jenkins.Rejected(err) {
					v.Status.Phase = "failure"
					v.Status.Detail = err.Error()
					now := time.Now().UTC()
					v.FinishedAt = &now
				}
			}
		} else {
			v.Status.Detail = "Jenkins 已受理，等待执行"
		}
	})
	if updateErr != nil {
		log.Printf("[releases] persist dispatch %s: %v", r.ID, updateErr)
	}
	s.audit.Record(audit.Entry{Actor: r.Actor, Action: "jenkins." + r.Mode, Target: r.Job, Namespace: r.Namespace, JobID: r.ID, Summary: r.Reason, Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	saved, _ := s.releases.Get(r.ID)
	s.OK(c, saved)
}
func (s *Server) beginTrackedRelease(c *gin.Context, req jenkinsTriggerReq) {
	if !requestIDRE.MatchString(req.RequestID) || strings.TrimSpace(req.Reason) == "" {
		Fail(c, 400, "发布原因和请求编号必填，请刷新页面后重试")
		return
	}
	job := normalizeJobPath(req.Job)
	if job == s.rollbackJob {
		Fail(c, 400, "请通过指定版本回滚入口提交")
		return
	}
	fp := hashJSON(req)
	if old, ok := s.releases.Get(req.RequestID); ok {
		if old.Actor != actor(c) || old.Fingerprint != fp {
			Fail(c, 409, "请求编号冲突")
			return
		}
		s.OK(c, old)
		return
	}
	entries := s.linkedTargets(job)
	if len(entries) == 0 {
		Fail(c, 409, "Jenkins 任务尚未关联业务台账")
		return
	}
	ns := req.Params["TEST_ENV"]
	if ns == "" {
		ns = req.Params["TARGET_ENV"]
	}
	before := []releases.Target{}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	for _, e := range entries {
		if ns != "" && e.Namespace != ns {
			continue
		}
		if s.reg.NamespaceFrozen(e.Namespace) {
			Fail(c, 409, "环境 %s 已冻结", e.Namespace)
			return
		}
		if err := s.prepareManagedRelease(ctx, e, job, strings.Contains(req.Params["ACTION"], "IMAGE_ONLY")); err != nil {
			Fail(c, 409, "发布预检失败：%s", err)
			return
		}
		t := releases.Target{Namespace: e.Namespace, Name: e.Name}
		if e.Kind == "deployment" {
			if snap, err := s.runtimeSnapshot(ctx, e.Namespace, e.Name); err == nil {
				t = snap
			}
		}
		before = append(before, t)
	}
	if len(before) == 0 {
		Fail(c, 409, "目标环境不在该任务的台账关联范围内")
		return
	}
	if err := s.jenkins.Idle(job); err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	// Legacy previous-revision rollback is intentionally replaced by the version picker.
	if strings.EqualFold(req.Params["mode"], "rollback") || req.Params["ACTION"] == "ROLLBACK" {
		Fail(c, 400, "请切换到「回滚版本」选择明确的目标镜像")
		return
	}
	r := releases.Record{Branch: jenkins.Branch(req.Params), Parameters: jenkins.ReleaseParameters(req.Params), ID: req.RequestID, Fingerprint: fp, App: before[0].Name, Job: job, ExecutionJob: job, Namespace: before[0].Namespace, Mode: "deploy", Actor: actor(c), Reason: strings.TrimSpace(req.Reason), CreatedAt: time.Now().UTC(), Before: before, After: []releases.Target{}, BuildOnly: strings.Contains(req.Params["ACTION"], "IMAGE_ONLY"), Status: releases.Status{Job: job, Phase: "queued", Detail: "正在提交 Jenkins"}}
	r, created, err := s.releases.Begin(r)
	if err != nil {
		Fail(c, 409, "%s", err)
		return
	}
	if !created {
		s.OK(c, r)
		return
	}
	s.dispatchRelease(c, r, req.Params)
}
func (s *Server) syncReleases(ctx context.Context) {
	for _, r := range s.releases.List() {
		if ctx.Err() != nil {
			return
		}
		original := r
		if !releases.Active(r) {
			if !s.resumableManagedVerification(ctx, r) {
				continue
			}
			now := time.Now().UTC()
			r.VerifySince = &now
			r.FinishedAt = nil
			r.Status.Phase = "verifying"
			r.Status.Detail = "正在补核对托管应用首次部署的发布结果"
		}
		next := s.resolveRelease(ctx, r)
		if err := s.releases.Update(r.ID, func(v *releases.Record) {
			if reflect.DeepEqual(*v, original) {
				*v = next
			}
		}); err != nil {
			log.Printf("[releases] sync %s: %v", r.ID, err)
		}
	}
}
func (s *Server) resolveRelease(ctx context.Context, r releases.Record) releases.Record {
	if r.WorkloadImage != "" {
		return s.resolveAutomationImageRelease(ctx, r)
	}
	if r.CancelRequestedAt != nil {
		return s.resolveReleaseCancellation(r)
	}
	finish := func(phase, detail string) releases.Record {
		r.Status.Phase = phase
		r.Status.Detail = detail
		if !releases.Active(r) {
			now := time.Now().UTC()
			r.FinishedAt = &now
		}
		return r
	}
	var b *jenkins.BuildInfo
	if r.Number == 0 {
		if r.QueueURL == "" {
			if r.Mode != "rollback" && r.Source != "mcp" {
				return r
			}
			queue, build, err := s.jenkins.RecoverSubmission(r.ExecutionJob, r.ID)
			if err != nil {
				return finish("unknown", "正在按请求编号核对 Jenkins，请勿重复提交")
			}
			if build != nil {
				r.Number = build.Number
				r.Status.Number = build.Number
				return s.resolveRelease(ctx, r)
			}
			if queue == "" {
				return r
			}
			r.QueueURL = queue
		}
		qid, e := s.jenkins.QueueID(r.QueueURL)
		if e != nil {
			return finish("unknown", "队列地址无效，请核对 Jenkins")
		}
		_, why, n, e := s.jenkins.QueueItem(r.QueueURL)
		if e == nil && why == "已取消" {
			return finish("aborted", "Jenkins 排队已取消")
		}
		if e == nil && n == 0 {
			return finish("queued", why)
		}
		if e != nil {
			b, e = s.jenkins.BuildByQueueID(r.ExecutionJob, qid)
			if e != nil || b == nil {
				return finish("unknown", "队列记录暂不可用，继续按队列编号核对历史")
			}
			n = b.Number
		}
		r.Number = n
		r.Status.Number = n
	}
	if b == nil {
		var err error
		b, err = s.jenkins.Build(r.ExecutionJob, r.Number)
		if err != nil {
			return finish("unknown", "暂时无法读取 Jenkins 结果，将自动继续核对")
		}
	}
	if b.Building {
		return finish("building", "Jenkins 正在执行")
	}
	if b.Result == "ABORTED" {
		return finish("aborted", "Jenkins 执行已中止")
	}
	if b.Result != "SUCCESS" {
		if b.Result == "" {
			return finish("unknown", "等待 Jenkins 返回结果")
		}
		return finish("failure", "Jenkins 结果："+b.Result+"；请核对当前运行版本")
	}
	if r.BuildOnly {
		return finish("built", "镜像构建成功，本次未部署到集群")
	}
	if r.VerifySince == nil {
		now := time.Now().UTC()
		r.VerifySince = &now
	}
	after := []releases.Target{}
	ready := true
	changed := false
	nacosWaiting := ""
	nacosVerified := false
	for _, t := range r.Before {
		if t.UID == "" && (r.Mode != "deploy" || !s.managedVerificationTarget(ctx, r.Job, t)) {
			return finish("built", "Jenkins 成功；该工作负载类型需人工核对运行状态")
		}
		snapCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		var a releases.Target
		var err error
		if r.Mode == "rollback" {
			a, err = s.snapshot(snapCtx, t.Namespace, t.Name)
		} else {
			a, err = s.runtimeSnapshot(snapCtx, t.Namespace, t.Name)
		}
		if err == nil && t.UID == "" && a.Ready {
			if err = s.verifyDeferredArtifact(snapCtx, r, a); err != nil {
				cancel()
				return finish("built", "Jenkins 已成功，但历史发布缺少可确认的运行证据；当前版本仍需核对")
			}
		}
		if err == nil && a.Ready {
			ok, detail := s.verifyReleaseNacos(snapCtx, t.Namespace, t.Name)
			if !ok {
				ready = false
				nacosWaiting = detail
			} else if detail != "" {
				nacosVerified = true
			}
		}
		cancel()
		if err != nil {
			ready = false
			continue
		}
		if t.UID != "" && a.UID != t.UID {
			return finish("failure", "原工作负载已被替换，请核对当前应用")
		}
		if !a.Ready && a.ImagePullError != "" {
			r.After = append(after, a)
			return finish("failure", "Jenkins 已完成，运行验证失败。"+a.ImagePullError)
		}
		if r.Mode == "rollback" {
			repo, _, e := s.imageRepo(a.Image)
			oldRepo, _, _ := s.imageRepo(t.Image)
			if e != nil || repo != oldRepo || !strings.HasSuffix(a.Image, "@"+r.TargetDigest) || a.Digest != r.TargetDigest || a.Replicas != t.Replicas || a.ConfigHash != t.ConfigHash {
				ready = false
			}
		}
		if a.Image != t.Image || a.Digest != t.Digest {
			changed = true
		}
		if !a.Ready {
			ready = false
		}
		after = append(after, a)
	}
	r.After = after
	if ready && len(after) == len(r.Before) {
		if r.Mode == "deploy" {
			if !changed {
				return finish("built", "Jenkins 成功，未观察到镜像版本变化；本次不计入已验证版本")
			}
			if err := s.jenkins.IsLatestCompleted(r.ExecutionJob, r.Number); err != nil {
				return finish("built", "Jenkins 成功，但已有其他构建或队列，无法将当前镜像归属于本次发布")
			}
		}
		if nacosVerified {
			return finish("success", "目标镜像、全部副本与 Nacos 接入已验证")
		}
		return finish("success", "目标镜像与全部副本已验证就绪；业务接口仍可继续检查")
	}
	if time.Since(*r.VerifySince) > 15*time.Minute {
		if nacosWaiting != "" {
			return finish("failure", "Jenkins 已完成，Nacos 运行验证未通过："+nacosWaiting)
		}
		return finish("failure", "Jenkins 已完成，但目标镜像或副本未通过运行验证；请核对当前版本")
	}
	if nacosWaiting != "" {
		return finish("verifying", nacosWaiting)
	}
	return finish("verifying", "Jenkins 已完成，正在核对镜像摘要和副本就绪状态")
}

func (s *Server) handleReleaseDetail(c *gin.Context) {
	s = s.forRequest(c)
	if s.releases == nil {
		Fail(c, 503, "发布历史未初始化")
		return
	}
	r, ok := s.releases.Get(c.Param("id"))
	if !ok {
		Fail(c, 404, "发布记录不存在")
		return
	}
	s.OK(c, s.enrichRelease(c.Request.Context(), r))
}
