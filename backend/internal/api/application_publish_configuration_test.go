package api

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const publishConfigPath = configurationPath + "/publish-configuration"

func publishConfigurationFixture(t *testing.T, runtimeExists bool) (*Server, string, *configurationFixtureState, appdeploy.Spec) {
	t.Helper()
	s, token, upstream, _ := configurationFixture(t, runtimeExists)
	spec := newApplicationSpec()
	spec.Source = "git"
	spec.Image = ""
	spec.GitURL = "https://git.test/cyan/template.git"
	spec.GitBranch = "release"
	spec.BuildTemplate = "dockerfile"
	spec.BuildContext = "."
	spec.Dockerfile = "Dockerfile"
	profile := applicationBuildProfile{GitCredential: "private-git-credential", GitPrefixes: []string{"https://git.test/cyan/"}, RegistryPrefix: "registry.test/cyan", Namespaces: []string{"test-b"}}
	b, _ := json.Marshal(map[string]applicationBuildProfile{"cyan": profile})
	t.Setenv("K3SOPS_APPBUILD_PROFILES", string(b))
	target, err := deploymentBuildTarget(spec)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := appdeploy.Render(spec, appdeploy.Target{Kubeconfig: "/kube/config", Build: target})
	if err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	upstream.raw = appdeploy.ConfigXML(plan)
	upstream.mu.Unlock()
	return s, token, upstream, spec
}
func readPublishFixture(t *testing.T, s *Server, token string) applicationPublishConfiguration {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "GET", publishConfigPath, "", 200)
	for _, secret := range []string{"private-git-credential", "private-app-password", "workload.b64", "private-runtime-value", "<flow-definition"} {
		if strings.Contains(body, secret) {
			t.Fatal("publish settings expose private content", secret)
		}
	}
	var value struct {
		Data applicationPublishConfiguration
	}
	if err := json.Unmarshal([]byte(body), &value); err != nil {
		t.Fatal(err)
	}
	return value.Data
}
func publishPreview(t *testing.T, s *Server, token string, req applicationPublishInput) applicationPublishPlan {
	t.Helper()
	b, _ := json.Marshal(req)
	body := scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(b), 200)
	var result struct{ Data applicationPublishPlan }
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "private-git-credential") || strings.Contains(body, "workload.b64") {
		t.Fatal("preview exposes script")
	}
	return result.Data
}
func publishSubmit(t *testing.T, s *Server, token string, req applicationPublishInput) *jobstore.Job {
	t.Helper()
	b, _ := json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-changes", string(b), 200)
	job, ok := s.jobs.Get(req.RequestID)
	if !ok || job.State != jobstore.StateSucceeded {
		t.Fatal("publish config was not saved", job)
	}
	return job
}
func TestPublishConfigurationSavesFailedApplicationWithoutBuildOrHistoryLoss(t *testing.T) {
	t.Setenv("K3SOPS_SKYWALKING_INJECT", "true")
	s, token, upstream, spec := publishConfigurationFixture(t, false)
	old := &jobstore.Job{ID: "failed-template-creation", Type: "application-create", Actor: "limited", Namespace: spec.Namespace, Target: spec.Kind + "/" + spec.Name, Params: map[string]any{"business": spec.Business, "jenkinsJob": appdeploy.JobPath(spec), "source": "git", "gitBranch": "old-branch", "imageRepository": "registry.test/cyan/" + spec.Name}}
	_ = s.jobs.Create(old)
	s.jobs.SetState(old.ID, jobstore.StateFailedExecute, "Dockerfile missing")
	state := readPublishFixture(t, s, token)
	if !state.Editable || state.RuntimeExists || state.Settings.BuildTemplate != "dockerfile" {
		t.Fatal(state)
	}
	upstream.mu.Lock()
	originalManifest, _ := appdeploy.ReadManagedManifest(upstream.raw, spec)
	upstream.mu.Unlock()
	settings := state.Settings
	settings.BuildTemplate = "maven21"
	settings.GitBranch = "dev"
	settings.ArtifactPath = "service/target/*.jar"
	settings.Exposure = "both"
	settings.IngressClass = "traefik"
	_, _ = s.clientset.NetworkingV1().IngressClasses().Create(context.Background(), &netv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, metav1.CreateOptions{})
	req := applicationPublishInput{Settings: settings, Reason: "修正构建与发布方式", RequestID: "publish-settings-save-123"}
	plan := publishPreview(t, s, token, req)
	if plan.ApplyNetwork || !plan.NetworkChanged {
		t.Fatal("first build unexpectedly applies networking")
	}
	req.Fingerprint = plan.Fingerprint
	publishSubmit(t, s, token, req)
	publishSubmit(t, s, token, req)
	upstream.mu.Lock()
	posts, builds, raw := upstream.posts, upstream.builds, upstream.raw
	upstream.mu.Unlock()
	if posts != 1 || builds != 0 {
		t.Fatal("duplicate write or build", posts, builds)
	}
	manifest, _ := appdeploy.ReadManagedManifest(raw, spec)
	var beforeDeployment, afterDeployment appsv1.Deployment
	_ = json.Unmarshal(originalManifest, &beforeDeployment)
	_ = json.Unmarshal(manifest, &afterDeployment)
	vars := map[string]corev1.EnvVar{}
	for _, v := range afterDeployment.Spec.Template.Spec.Containers[0].Env {
		vars[v.Name] = v
	}
	if !plan.RuntimeChanged || vars["SPRING_PROFILES_ACTIVE"].Value != "test-b" || vars["SW_AGENT_NAME"].Value != "test-b-"+spec.Name || vars["SW_AGENT_AUTHENTICATION"].ValueFrom == nil {
		t.Fatal("Java template switch did not preview and save runtime defaults")
	}
	afterDeployment.Spec.Template.Spec.Containers[0].Env = beforeDeployment.Spec.Template.Spec.Containers[0].Env
	beforeJSON, _ := json.Marshal(beforeDeployment)
	afterJSON, _ := json.Marshal(afterDeployment)
	if !bytes.Equal(beforeJSON, afterJSON) {
		t.Fatal("changed unrelated workload or Nacos")
	}
	services, _ := s.clientset.CoreV1().Services(spec.Namespace).List(context.Background(), metav1.ListOptions{})
	if len(services.Items) != 0 {
		t.Fatal("created runtime resources before first publish")
	}
	if info, err := os.Stat(filepath.Join(s.cfg.DataDir, "gateway-route-backups", req.RequestID+".xml")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private backup")
	}
	records := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments", "", 200)
	if !strings.Contains(records, old.ID) || strings.Contains(records, req.RequestID) {
		t.Fatal("configuration overwrote failed creation record")
	}
	scopeCall(t, s.Router(), token, "POST", "/jobs/"+old.ID+"/retry", `{"requestId":"publish-retry-updated-123"}`, 200)
	waitApplicationWorker(t, s, "publish-retry-updated-123")
	upstream.mu.Lock()
	fields := upstream.fields
	upstream.mu.Unlock()
	retry, _ := s.jobs.Get("publish-retry-updated-123")
	if fields["GIT_BRANCH"] != "dev" || fields["ACTION"] != "BUILD_AND_DEPLOY" || retry.Params["gitBranch"] != "dev" {
		t.Fatal("retry used old branch or action", fields)
	}
	networkJSON, _ := json.Marshal(retry.Params["network"])
	var n appdeploy.Network
	_ = json.Unmarshal(networkJSON, &n)
	if !n.NodePort || !n.Ingress {
		t.Fatal("retry used stale access configuration")
	}
}

func TestPublishConfigurationRejectsDriftForeignOriginsAndBusyJobs(t *testing.T) {
	s, token, upstream, _ := publishConfigurationFixture(t, false)
	req := applicationPublishInput{Settings: readPublishFixture(t, s, token).Settings, Reason: "修改构建方式", RequestID: "publish-settings-drift-123"}
	req.Settings.BuildTemplate = "maven17"
	p := publishPreview(t, s, token, req)
	req.Fingerprint = p.Fingerprint
	upstream.mu.Lock()
	upstream.raw = strings.Replace(upstream.raw, "<disabled>false</disabled>", "<disabled>true</disabled>", 1)
	upstream.mu.Unlock()
	b, _ := json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-changes", string(b), 409)
	req.Settings.GitURL = "https://git.test/gold/private.git"
	b, _ = json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(b), 409)
	req.Settings.GitURL = "https://git.test/cyan/template.git"
	upstream.mu.Lock()
	upstream.active = true
	upstream.mu.Unlock()
	b, _ = json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(b), 409)
	scopeCall(t, s.Router(), token, "GET", strings.Replace(publishConfigPath, "cyan-new-api", "gold-api", 1), "", 403)
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.posts != 0 || upstream.builds != 0 {
		t.Fatal("rejected preview mutated Jenkins")
	}
}

func TestPublishAccessUpdatesNodePortAndIngressWithoutChangingPods(t *testing.T) {
	s, token, upstream, spec := publishConfigurationFixture(t, true)
	client := s.clientset.(*fake.Clientset)
	// Kubernetes fake does not implement dry-run or NodePort allocation.
	client.PrependReactor("*", "*", func(action ktesting.Action) (bool, runtime.Object, error) {
		switch a := action.(type) {
		case ktesting.CreateActionImpl:
			if a.GetCreateOptions().DryRun != nil {
				return true, a.GetObject().DeepCopyObject(), nil
			}
			if v, ok := a.GetObject().(*corev1.Service); ok && v.Spec.Type == corev1.ServiceTypeNodePort && v.Spec.Ports[0].NodePort == 0 {
				v.Spec.Ports[0].NodePort = 32080
			}
		case ktesting.UpdateActionImpl:
			if a.GetUpdateOptions().DryRun != nil {
				return true, a.GetObject().DeepCopyObject(), nil
			}
			if v, ok := a.GetObject().(*corev1.Service); ok && v.Spec.Type == corev1.ServiceTypeNodePort && v.Spec.Ports[0].NodePort == 0 {
				v.Spec.Ports[0].NodePort = 32080
			}
		case ktesting.DeleteActionImpl:
			if a.GetDeleteOptions().DryRun != nil {
				return true, nil, nil
			}
		}
		return false, nil, nil
	})
	ctx := context.Background()
	oldDeployment, _ := client.AppsV1().Deployments(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{})
	for _, r := range appdeploy.NetworkResources(spec) {
		var svc corev1.Service
		_ = json.Unmarshal(r.JSON, &svc)
		svc.UID = "preserved-service"
		svc.ResourceVersion = "1"
		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.ClusterIP = "10.0.0.2"
		_, _ = client.CoreV1().Services(spec.Namespace).Create(ctx, &svc, metav1.CreateOptions{})
	}
	_, _ = client.NetworkingV1().IngressClasses().Create(ctx, &netv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, metav1.CreateOptions{})
	for i, exposure := range []string{"both", "internal"} {
		settings := readPublishFixture(t, s, token).Settings
		settings.Exposure = exposure
		if exposure == "both" {
			settings.IngressClass = "traefik"
			settings.IngressHost = "cyan.example.com"
			settings.IngressPath = "/"
		} else {
			settings.IngressClass = ""
			settings.IngressHost = ""
			settings.IngressPath = ""
		}
		req := applicationPublishInput{Settings: settings, Reason: "修改业务访问方式", RequestID: []string{"publish-network-both-123", "publish-network-internal-123"}[i]}
		p := publishPreview(t, s, token, req)
		if !p.ApplyNetwork {
			t.Fatal("existing access not applied")
		}
		req.Fingerprint = p.Fingerprint
		publishSubmit(t, s, token, req)
		svc, _ := client.CoreV1().Services(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{})
		if svc.UID != "preserved-service" || svc.Spec.ClusterIP != "10.0.0.2" {
			t.Fatal("Service was recreated")
		}
		if exposure == "both" {
			if svc.Spec.Type != corev1.ServiceTypeNodePort || svc.Spec.Ports[0].NodePort == 0 {
				t.Fatal("NodePort missing")
			}
		} else {
			if svc.Spec.Type != corev1.ServiceTypeClusterIP || svc.Spec.Ports[0].NodePort != 0 {
				t.Fatal("NodePort still exposed")
			}
			ings, _ := client.NetworkingV1().Ingresses(spec.Namespace).List(ctx, metav1.ListOptions{})
			if len(ings.Items) != 0 {
				t.Fatal("removed Ingress remains")
			}
		}
	}
	current, _ := client.AppsV1().Deployments(spec.Namespace).Get(ctx, spec.Name, metav1.GetOptions{})
	if appdeploy.Hash(current.Spec) != appdeploy.Hash(oldDeployment.Spec) {
		t.Fatal("access edit modified workload")
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.builds != 0 {
		t.Fatal("saved configuration triggered build")
	}
}

func TestPublishConfigurationViewerAndForeignServiceCannotBeChanged(t *testing.T) {
	t.Run("viewer", func(t *testing.T) {
		s, token, _, _ := publishConfigurationFixture(t, false)
		if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读发布配置", Permissions: []string{"page.applications", "jenkins.read"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
			t.Fatal(err)
		}
		if readPublishFixture(t, s, token).Editable {
			t.Fatal("viewer allowed editing")
		}
		scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", `{"reason":"越权修改"}`, 403)
	})
	t.Run("foreign-service", func(t *testing.T) {
		s, token, upstream, spec := publishConfigurationFixture(t, true)
		settings := readPublishFixture(t, s, token).Settings
		settings.Exposure = "nodeport"
		for _, r := range appdeploy.NetworkResources(spec) {
			var svc corev1.Service
			_ = json.Unmarshal(r.JSON, &svc)
			svc.Labels["k3s-ops.io/business"] = "gold"
			_, _ = s.clientset.CoreV1().Services(spec.Namespace).Create(context.Background(), &svc, metav1.CreateOptions{})
		}
		b, _ := json.Marshal(applicationPublishInput{Settings: settings, Reason: "禁止接管其他业务"})
		scopeCall(t, s.Router(), token, "POST", publishConfigPath+"-plans", string(b), 409)
		upstream.mu.Lock()
		defer upstream.mu.Unlock()
		if upstream.posts != 0 || upstream.builds != 0 {
			t.Fatal("foreign endpoint changed")
		}
	})
}
