package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	"k3s-ops/backend/internal/pipelinelayout"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

type deploymentRuntime struct {
	mu      sync.Mutex
	running map[string]bool
	ctx     context.Context
}
type deploymentSubmit struct {
	Spec        appdeploy.Spec `json:"spec"`
	Fingerprint string         `json:"fingerprint"`
	RequestID   string         `json:"requestId"`
	Publish     bool           `json:"publish"`
}

func (s *Server) deploymentScope(user string, spec appdeploy.Spec, permissions ...string) bool {
	return s.userScope(user, permissions...).Allows(spec.Namespace, spec.Business)
}
func (s *Server) deploymentScopeForRequest(c *gin.Context, spec appdeploy.Spec) bool {
	return s.accessScope(c).Allows(spec.Namespace, spec.Business)
}
func (s *Server) handleDeploymentOptions(c *gin.Context) {
	view := s.forRequest(c)
	environmentProfiles, err := applicationEnvironmentDefaults()
	if err != nil {
		Fail(c, 503, "%s", err)
		return
	}
	environmentDefaults := map[string][]appdeploy.Env{}
	nss, _ := view.cache.Namespaces.List(labels.Everything())
	namespaces := []gin.H{}
	for _, ns := range nss {
		namespaces = append(namespaces, gin.H{"name": ns.Name, "environment": s.reg.ResolveNamespace(ns.Name), "frozen": s.reg.NamespaceFrozen(ns.Name), "deployable": deploymentKubeconfig(ns.Name) != ""})
		if defaults, ok := environmentProfiles[ns.Name]; ok {
			environmentDefaults[ns.Name] = defaults
		}
	}
	businesses := []string{}
	for _, b := range []string{"common", "cyan", "gold", "orange", "red", "educhain", "cui", "learning", "study", "distribution", "python", "middleware", "platform"} {
		if s.accessScope(c).AllowsBusiness(b) {
			businesses = append(businesses, b)
		}
	}
	for _, e := range s.cat.List() {
		if e.BusinessGroup != "" && s.accessScope(c).AllowsBusiness(e.BusinessGroup) {
			found := false
			for _, b := range businesses {
				found = found || b == e.BusinessGroup
			}
			if !found {
				businesses = append(businesses, e.BusinessGroup)
			}
		}
	}
	scs := []string{""}
	if !s.accessScope(c).Restricted() {
		vs, _ := s.cache.StorageClasses.List(labels.Everything())
		for _, v := range vs {
			scs = append(scs, v.Name)
		}
	}
	classes := []gin.H{}
	classError := ""
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if list, err := s.clientset.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{}); err == nil {
		sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Name < list.Items[j].Name })
		for _, v := range list.Items {
			classes = append(classes, gin.H{"name": v.Name, "default": v.Annotations["ingressclass.kubernetes.io/is-default-class"] == "true"})
		}
	} else {
		classError = "无法读取 Ingress 控制器，暂时仅可使用集群内访问或 NodePort"
	}
	nacosProfiles := slices.DeleteFunc(view.publicNacosProfiles(actor(c)), func(profile map[string]any) bool {
		return profile["namespace"] != profile["tenant"]
	})
	s.OK(c, gin.H{"namespaces": namespaces, "environments": view.reg.EnvironmentsSnapshot(), "businesses": businesses, "storageClasses": scs, "jenkinsEnabled": s.jenkins.Enabled(), "jobFolder": "按业务目录", "jobNaming": "<环境>-<应用>-BE/FE-K8S", "ingressClasses": classes, "ingressError": classError, "buildProfiles": view.publicBuildProfiles(actor(c)), "nacosProfiles": nacosProfiles, "environmentDefaults": environmentDefaults})
}
func (s *Server) deploymentPlan(c *gin.Context, spec appdeploy.Spec, validateJenkins bool) (appdeploy.Plan, int, error) {
	var defaults []appdeploy.Env
	if appdeploy.ApplicationType(spec) == "backend" {
		profiles, err := applicationEnvironmentDefaults()
		if err != nil {
			return appdeploy.Plan{}, 503, err
		}
		defaults = profiles[spec.Namespace]
		spec.Env = explicitApplicationEnvironment(spec.Env, defaults)
		spec.Nacos = defaultApplicationNacosBinding(spec, s.accessScope(c).AllowsApplication("dev", "platform", "backend"))
	}
	if err := appdeploy.Validate(spec); err != nil {
		return appdeploy.Plan{}, 400, err
	}
	if !s.deploymentScopeForRequest(c, spec) {
		return appdeploy.Plan{}, 403, fmt.Errorf("业务或命名空间不在当前角色授权范围内")
	}
	if err := s.authorizeDevPlatformConfigs(c, spec, nil); err != nil {
		return appdeploy.Plan{}, 403, err
	}
	if err := validateNewApplicationNacosChoice(spec); err != nil {
		return appdeploy.Plan{}, 409, err
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	ns, err := s.clientset.CoreV1().Namespaces().Get(ctx, spec.Namespace, metav1.GetOptions{})
	if err != nil {
		return appdeploy.Plan{}, 409, fmt.Errorf("目标命名空间不可用")
	}
	if ns.DeletionTimestamp != nil || ns.Status.Phase == "Terminating" {
		return appdeploy.Plan{}, 409, fmt.Errorf("目标命名空间正在删除")
	}
	if s.reg.ResolveNamespace(spec.Namespace) != spec.Environment {
		return appdeploy.Plan{}, 409, fmt.Errorf("环境与命名空间关联已变化，请重新选择")
	}
	if s.reg.NamespaceFrozen(spec.Namespace) {
		return appdeploy.Plan{}, 409, fmt.Errorf("目标环境已冻结，禁止部署")
	}
	var build *appdeploy.BuildTarget
	if appdeploy.FromGit(spec) {
		var err error
		build, err = deploymentBuildTarget(spec)
		if err != nil {
			return appdeploy.Plan{}, 409, err
		}
	}
	// A new application cannot replace either controller kind or another catalog entry.
	if _, err = s.clientset.AppsV1().Deployments(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{}); err == nil {
		return appdeploy.Plan{}, 409, fmt.Errorf("同名应用已存在，请从现有应用的发布入口更新")
	}
	if !apierrors.IsNotFound(err) {
		return appdeploy.Plan{}, 503, fmt.Errorf("无法核对 Deployment: %w", err)
	}
	if _, err = s.clientset.AppsV1().StatefulSets(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{}); err == nil {
		return appdeploy.Plan{}, 409, fmt.Errorf("同名应用已存在")
	}
	if !apierrors.IsNotFound(err) {
		return appdeploy.Plan{}, 503, fmt.Errorf("无法核对 StatefulSet: %w", err)
	}
	for _, e := range s.cat.List() {
		if e.Namespace == spec.Namespace && e.Name == spec.Name {
			return appdeploy.Plan{}, 409, fmt.Errorf("该名称已在业务台账登记，请从已有流水线发布")
		}
	}
	if spec.Service || spec.Kind == "statefulset" {
		_, err = s.clientset.CoreV1().Services(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{})
		if err == nil {
			return appdeploy.Plan{}, 409, fmt.Errorf("同名 Service 已存在，请更换应用名称")
		}
		if !apierrors.IsNotFound(err) {
			return appdeploy.Plan{}, 503, fmt.Errorf("无法核对 Service: %w", err)
		}
	}
	if status, err := s.validateDeploymentNetwork(ctx, spec); err != nil {
		return appdeploy.Plan{}, status, err
	}
	// Resolve references without ever returning or persisting Secret values.
	grant := s.accessScope(c)
	var scoped *requestScope
	if grant.Restricted() {
		scoped = s.newRequestScope(grant)
	}
	for _, e := range spec.Env {
		switch e.Source {
		case "configmap":
			if scoped != nil && !scoped.allowed("configmap", spec.Namespace, e.Resource) {
				return appdeploy.Plan{}, 403, fmt.Errorf("ConfigMap 引用不在授权范围")
			}
			cm, err := s.clientset.CoreV1().ConfigMaps(spec.Namespace).Get(ctx, e.Resource, metav1.GetOptions{})
			if err != nil {
				return appdeploy.Plan{}, 409, fmt.Errorf("引用 ConfigMap %s 不可用", e.Resource)
			}
			if _, ok := cm.Data[e.Key]; !ok {
				return appdeploy.Plan{}, 409, fmt.Errorf("ConfigMap %s 缺少键 %s", e.Resource, e.Key)
			}
		case "secret":
			if scoped != nil && !scoped.allowed("secret", spec.Namespace, e.Resource) {
				return appdeploy.Plan{}, 403, fmt.Errorf("Secret 引用不在授权范围")
			}
			sec, err := s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, e.Resource, metav1.GetOptions{})
			if err != nil {
				return appdeploy.Plan{}, 409, fmt.Errorf("引用 Secret %s 不可用", e.Resource)
			}
			if sec.Type == "kubernetes.io/service-account-token" {
				return appdeploy.Plan{}, 403, fmt.Errorf("不能将集群服务账号令牌作为应用环境变量")
			}
			if _, ok := sec.Data[e.Key]; !ok {
				return appdeploy.Plan{}, 409, fmt.Errorf("Secret %s 缺少指定键", e.Resource)
			}
		}
	}
	pullSecret := spec.ImagePullSecret
	if build != nil && pullSecret == "" {
		pullSecret = build.ImagePullSecret
	}
	trustedPull := build != nil && build.ImagePullSecret != "" && pullSecret == build.ImagePullSecret
	if pullSecret != "" {
		if scoped != nil && !trustedPull && !scoped.allowed("secret", spec.Namespace, pullSecret) {
			return appdeploy.Plan{}, 403, fmt.Errorf("镜像拉取 Secret 不在授权范围")
		}
		secret, err := s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, pullSecret, metav1.GetOptions{})
		if err != nil || secret.Type != "kubernetes.io/dockerconfigjson" && secret.Type != "kubernetes.io/dockercfg" {
			return appdeploy.Plan{}, 409, fmt.Errorf("镜像拉取 Secret 不存在或类型不正确")
		}
	}
	if spec.TLSSecret != "" {
		if scoped != nil && !scoped.allowed("secret", spec.Namespace, spec.TLSSecret) {
			return appdeploy.Plan{}, 403, fmt.Errorf("TLS Secret 不在业务授权范围")
		}
		sec, err := s.clientset.CoreV1().Secrets(spec.Namespace).Get(ctx, spec.TLSSecret, metav1.GetOptions{})
		if err != nil || sec.Type != "kubernetes.io/tls" {
			return appdeploy.Plan{}, 409, fmt.Errorf("同命名空间的 TLS Secret 不存在或类型不正确")
		}
		pair, err := tls.X509KeyPair(sec.Data["tls.crt"], sec.Data["tls.key"])
		if err != nil || len(pair.Certificate) == 0 {
			return appdeploy.Plan{}, 409, fmt.Errorf("TLS Secret 的证书与私钥无效或不匹配")
		}
		cert, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil || cert.VerifyHostname(appdeploy.IngressHost(spec)) != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
			return appdeploy.Plan{}, 409, fmt.Errorf("TLS 证书不覆盖所选域名或不在有效期内")
		}
	}
	if spec.StorageClass != "" {
		if _, err := s.clientset.StorageV1().StorageClasses().Get(ctx, spec.StorageClass, metav1.GetOptions{}); err != nil {
			return appdeploy.Plan{}, 409, fmt.Errorf("StorageClass 不可用")
		}
	}
	identity, err := s.clientset.CoreV1().ConfigMaps(spec.Namespace).Get(ctx, "kube-root-ca.crt", metav1.GetOptions{})
	if err != nil {
		return appdeploy.Plan{}, 503, fmt.Errorf("无法核对目标命名空间的发布身份")
	}
	kubeconfig := deploymentKubeconfig(spec.Namespace)
	if kubeconfig == "" {
		return appdeploy.Plan{}, 409, fmt.Errorf("此命名空间尚未接入 Jenkins 部署，请先配置对应的发布凭据")
	}

	defaults, err = s.resolveApplicationEnvironmentDefaults(ctx, spec, defaults)
	if err != nil {
		return appdeploy.Plan{}, 409, err
	}
	resolved := spec
	resolved.Env = append(slices.Clone(spec.Env), defaults...)
	nacosTarget, status, err := s.deploymentNacosTarget(ctx, resolved)
	if err != nil {
		return appdeploy.Plan{}, status, err
	}
	p, err := appdeploy.Render(spec, appdeploy.Target{NamespaceCAUID: string(identity.UID), NamespaceUID: string(ns.UID), Kubeconfig: kubeconfig, Build: build, Nacos: nacosTarget, JenkinsJob: s.applicationPipelinePath(spec), EnvironmentDefaults: defaults})
	if err != nil {
		return p, 400, err
	}
	if !s.jenkins.Enabled() {
		p.Allowed = false
		p.Blockers = append(p.Blockers, "Jenkins 集成尚未配置")
		return p, 200, nil
	}
	if _, exists, err := s.jenkins.Config(p.Job); err != nil {
		return p, 503, err
	} else if exists {
		return p, 409, fmt.Errorf("Jenkins 已存在同名流水线，请更换名称或使用已有任务")
	}
	if validateJenkins {
		if err := s.jenkins.ValidatePipeline(p.Jenkinsfile); err != nil {
			p.Allowed = false
			p.Blockers = append(p.Blockers, err.Error())
		}
	}
	return p, 200, nil
}
func (s *Server) handleDeploymentPlan(c *gin.Context) {
	var spec appdeploy.Spec
	if err := c.ShouldBindJSON(&spec); err != nil {
		Fail(c, 400, "部署配置格式无效")
		return
	}
	p, status, err := s.deploymentPlan(c, spec, true)
	if err != nil {
		failDeploymentPlan(c, status, err)
		return
	}
	s.OK(c, p)
}
func (s *Server) handleDeploymentSubmit(c *gin.Context) {
	var req deploymentSubmit
	if err := c.ShouldBindJSON(&req); err != nil || !requestIDRE.MatchString(req.RequestID) {
		Fail(c, 400, "部署配置或请求编号无效")
		return
	}
	if !s.deploymentScopeForRequest(c, req.Spec) {
		Fail(c, 403, "目标不在授权范围")
		return
	}
	if s.deployment == nil {
		Fail(c, 503, "部署服务尚未初始化")
		return
	}
	fingerprint := appdeploy.Hash(req.Spec)
	s.deployment.mu.Lock()
	defer s.deployment.mu.Unlock()
	if old, ok := s.jobs.Get(req.RequestID); ok {
		if old.Type != "application-create" || old.Actor != actor(c) || old.Params["specHash"] != fingerprint || old.Params["publish"] != req.Publish {
			Fail(c, 409, "请求编号已用于其他部署配置")
			return
		}
		s.OK(c, gin.H{"jobId": old.ID, "job": old.Params["jenkinsJob"]})
		return
	}
	for _, j := range s.jobs.List(10000) {
		if (j.Type == "application-create" || j.Type == "application-delete" || j.Type == "application-migrate" || j.Type == "application-environment" || j.Type == "application-resources" || j.Type == schedulingJobType) && !j.State.Terminal() && j.Namespace == req.Spec.Namespace && j.Target == req.Spec.Kind+"/"+req.Spec.Name {
			Fail(c, 409, "同名应用的部署任务仍在处理中，请先查看变更任务")
			return
		}
	}
	p, status, err := s.deploymentPlan(c, req.Spec, true)
	if err != nil {
		failDeploymentPlan(c, status, err)
		return
	}
	if !p.Allowed {
		Fail(c, 409, "部署预检未通过: %s", strings.Join(p.Blockers, "；"))
		return
	}
	if p.Fingerprint != req.Fingerprint {
		Fail(c, 409, "配置或目标已变化，请重新生成预览")
		return
	}
	j := &jobstore.Job{ID: req.RequestID, Type: "application-create", Actor: actor(c), ClusterID: s.cfg.ClusterID, Namespace: req.Spec.Namespace, Target: req.Spec.Kind + "/" + req.Spec.Name, Reason: req.Spec.Reason, Params: map[string]any{"specHash": fingerprint, "planHash": p.Fingerprint, "business": req.Spec.Business, "jenkinsJob": p.Job, "jenkinsUrl": s.jenkins.JobURL(p.Job), "publish": req.Publish, "phase": "preparing", "image": req.Spec.Image, "replicas": req.Spec.Replicas}, Stages: []jobstore.Stage{{Name: "生成流水线"}, {Name: "登记业务关联"}, {Name: "Jenkins 发布"}, {Name: "运行验证"}}}
	j.Params["network"] = appdeploy.NetworkPlan(req.Spec)
	j.Params["applicationType"] = appdeploy.ApplicationType(req.Spec)
	j.Params["buildTemplate"] = req.Spec.BuildTemplate
	if p.Nacos != nil {
		j.Params["nacos"] = p.Nacos
		j.Params["port"] = req.Spec.Port
	}
	if appdeploy.FromGit(req.Spec) {
		j.Params["source"] = "git"
		j.Params["imageRepository"] = p.ImageRepository
		j.Params["gitUrl"] = req.Spec.GitURL
		j.Params["gitBranch"] = req.Spec.GitBranch
	}
	if err := s.jobs.Create(j); err != nil {
		Fail(c, 500, "部署任务保存失败，请核对后重试")
		return
	}
	s.deployment.running[j.ID] = true
	s.audit.Record(audit.Entry{Actor: actor(c), Action: "application.create", Namespace: req.Spec.Namespace, Target: j.Target, JobID: j.ID, Summary: "业务=" + req.Spec.Business + "；流水线=" + p.Job, Result: "submitted", SourceIP: audit.ClientIP(c.Request)})
	go s.runApplicationDeployment(j.ID, p, req.Publish)
	s.OK(c, gin.H{"jobId": j.ID, "job": p.Job})
}
func (s *Server) runApplicationDeployment(id string, p appdeploy.Plan, publish bool) {
	defer func() { s.deployment.mu.Lock(); delete(s.deployment.running, id); s.deployment.mu.Unlock() }()
	fail := func(stage, message string) {
		s.jobs.EndStage(id, stage, false, jobstore.StateFailedExecute, message)
		s.jobs.SetState(id, jobstore.StateFailedExecute, message)
	}
	j, _ := s.jobs.Get(id)
	if !s.auth.Can(j.Actor, "applications.create") || !s.deploymentScope(j.Actor, p.Spec, "applications.create") || s.reg.NamespaceFrozen(p.Spec.Namespace) {
		fail("生成流水线", "权限已失效或目标环境已冻结")
		return
	}
	s.jobs.StartStage(id, "生成流水线")
	s.jobs.SetState(id, jobstore.StateExecuting, "正在创建 Jenkins 流水线")
	if err := s.jenkins.EnsurePipelineFolder(p.Job); err != nil {
		fail("生成流水线", err.Error())
		return
	}
	if err := s.jenkins.EnsureEnvironmentView(p.Job, p.Spec.Namespace); err != nil {
		fail("生成流水线", err.Error())
		return
	}
	if err := s.jenkins.CreateManagedPipeline(p.Job, appdeploy.ConfigXML(p)); err != nil {
		config, exists, readErr := s.jenkins.Config(p.Job)
		if readErr != nil || !exists || !appdeploy.MatchesConfig(config, p) {
			fail("生成流水线", err.Error())
			return
		}
	}
	if err := s.jenkins.IncludeInEnvironmentView(p.Job, p.Spec.Namespace); err != nil {
		fail("生成流水线", err.Error())
		return
	}
	s.jobs.EndStage(id, "生成流水线", true, "", p.Job+" · "+pipelinelayout.View(p.Spec.Namespace)+" 视图")
	s.jobs.StartStage(id, "登记业务关联")
	entry := catalog.Entry{Namespace: p.Spec.Namespace, Kind: p.Spec.Kind, Name: p.Spec.Name, BusinessGroup: p.Spec.Business, JenkinsJob: p.Job, Owner: j.Actor, MultiInstance: catalog.MIPending, MinReplicas: 1, MaxReplicas: 20, Notes: "由应用部署向导生成；扩容前仍需完成多实例验收"}
	if err := s.cat.RegisterNew(entry); err != nil {
		fail("登记业务关联", "流水线已生成，但台账登记失败: "+err.Error())
		return
	}
	s.jobs.EndStage(id, "登记业务关联", true, "", p.Spec.Business+" / "+p.Spec.Namespace)
	if !publish {
		s.jobs.EndStage(id, "Jenkins 发布", true, "", "本次仅生成流水线，未启动构建")
		s.jobs.EndStage(id, "运行验证", true, "", "尚未创建集群资源")
		s.jobs.SetState(id, jobstore.StateSucceeded, "流水线已生成，可从 Jenkins 执行首次部署")
		return
	}
	if !s.auth.Can(j.Actor, "applications.create") || !s.deploymentScope(j.Actor, p.Spec, "applications.create") || s.reg.NamespaceFrozen(p.Spec.Namespace) {
		fail("Jenkins 发布", "流水线已生成，但权限已变化或环境已冻结，未提交构建")
		return
	}
	// Persist the submission boundary before POST. An uncertain response is reconciled by RELEASE_ID.
	if err := s.jobs.Mutate(id, func(j *jobstore.Job) error { j.Params["phase"] = "tracking"; return nil }); err != nil {
		fail("Jenkins 发布", "提交状态保存失败，尚未触发 Jenkins")
		return
	}
	s.jobs.StartStage(id, "Jenkins 发布")
	params := map[string]string{"IMAGE_REFERENCE": p.Spec.Image, "REPLICAS": fmt.Sprint(p.Spec.Replicas), "CREATE_ONLY": "true", "CHECK_ONLY": "false", "RELEASE_ID": id}
	if appdeploy.FromGit(p.Spec) {
		params["ACTION"] = "BUILD_AND_DEPLOY"
		params["GIT_BRANCH"] = p.Spec.GitBranch
	}
	queue, err := s.jenkins.TriggerWithParams(p.Job, params)
	if err != nil && jenkins.Rejected(err) {
		fail("Jenkins 发布", err.Error())
		return
	}
	_ = s.jobs.Mutate(id, func(j *jobstore.Job) error {
		j.Params["queueUrl"] = queue
		j.Result = "Jenkins 已提交，正在核对队列与构建"
		if err != nil {
			j.Result = "Jenkins 提交结果待同步，将按任务编号持续核对；请勿重复提交"
		}
		return nil
	})
}

// Build agents use a server-owned namespace-to-credential mapping.
func deploymentKubeconfig(namespace string) string {
	if raw := os.Getenv("K3SOPS_APPDEPLOY_PROFILES"); raw != "" {
		var profiles map[string]string
		if json.Unmarshal([]byte(raw), &profiles) != nil {
			return ""
		}
		if path := profiles[namespace]; path != "" {
			return path
		}
	}
	defaultNamespace := os.Getenv("K3SOPS_APPDEPLOY_NAMESPACE")
	if defaultNamespace == "" || namespace != defaultNamespace {
		return ""
	}
	return os.Getenv("K3SOPS_APPDEPLOY_KUBECONFIG")
}
