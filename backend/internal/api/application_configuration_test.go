package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	nacosclient "k3s-ops/backend/internal/nacos"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type configurationFixtureState struct {
	mu            sync.Mutex
	raw           string
	posts, builds int
	fields        map[string]string
	active        bool
}

func configurationFixture(t *testing.T, runtime bool) (*Server, string, *configurationFixtureState, *nacosFixtureState) {
	s, token, nacos := deploymentNacosFixture(t)
	s.cfg.DataDir = t.TempDir()
	spec := newApplicationSpec()
	plan, err := appdeploy.Render(spec, appdeploy.Target{Kubeconfig: "/kube/config"})
	if err != nil {
		t.Fatal(err)
	}
	upstreamState := &configurationFixtureState{raw: appdeploy.ConfigXML(plan)}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamState.mu.Lock()
		defer upstreamState.mu.Unlock()
		switch {
		case r.URL.Path == "/pipeline-model-converter/validate":
			fmt.Fprint(w, "Jenkinsfile successfully validated.")
		case strings.HasSuffix(r.URL.Path, "/config.xml"):
			if r.Method == "POST" {
				body, _ := io.ReadAll(r.Body)
				upstreamState.raw = string(body)
				upstreamState.posts++
			}
			fmt.Fprint(w, upstreamState.raw)
		case strings.HasSuffix(r.URL.Path, "/buildWithParameters"):
			r.ParseForm()
			upstreamState.fields = map[string]string{}
			for key := range r.PostForm {
				upstreamState.fields[key] = r.PostForm.Get(key)
			}
			upstreamState.builds++
			w.Header().Set("Location", "/queue/item/11/")
			w.WriteHeader(201)
		case r.URL.Path == "/queue/item/11/api/json":
			fmt.Fprint(w, `{"executable":{"number":1}}`)
		case strings.HasSuffix(r.URL.Path, "/1/api/json"):
			fmt.Fprint(w, `{"number":1,"building":false,"result":"SUCCESS"}`)
		case strings.HasSuffix(r.URL.Path, "/api/json"):
			fmt.Fprintf(w, `{"inQueue":%t,"lastBuild":null}`, upstreamState.active)
		default:
			t.Error("unexpected Jenkins call", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s.jenkins = jenkins.New(upstream.URL, "user", "token")
	if err := s.cat.Upsert(catalog.Entry{Namespace: spec.Namespace, Kind: spec.Kind, Name: spec.Name, BusinessGroup: spec.Business, JenkinsJob: plan.Job}); err != nil {
		t.Fatal(err)
	}
	if runtime {
		manifest, _ := appdeploy.ReadManagedManifest(upstreamState.raw, spec)
		var deployment appsv1.Deployment
		_ = json.Unmarshal(manifest, &deployment)
		deployment.TypeMeta = metav1.TypeMeta{} // Typed Kubernetes clients clear GVK on decoded objects.
		deployment.UID = "live-uid"
		deployment.Generation = 1
		// The current image and user settings must survive a configuration edit.
		deployment.Spec.Template.Spec.Containers[0].Image = "registry.test/cyan/api@sha256:" + strings.Repeat("a", 64)
		deployment.Spec.Template.Spec.Containers[0].Env = append(deployment.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: "KEEP_ME", Value: "private-runtime-value"})
		_, err = s.clientset.AppsV1().Deployments(spec.Namespace).Create(context.Background(), &deployment, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, token, upstreamState, nacos
}

const configurationPath = "/namespaces/test-b/applications/deployment/cyan-new-api"

func configurationPreview(t *testing.T, s *Server, token string) applicationConfigurationPlan {
	t.Helper()
	raw, _ := json.Marshal(applicationConfigurationInput{Binding: boundNacosSpec().Nacos, Reason: "关联测试环境配置"})
	body := scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-plans", string(raw), 200)
	var envelope struct{ Data applicationConfigurationPlan }
	if json.Unmarshal([]byte(body), &envelope) != nil {
		t.Fatal(body)
	}
	for _, secret := range []string{"private-app-password", "private-config-password", "private-runtime-value", "workload.b64", "script", "<flow-definition"} {
		if strings.Contains(body, secret) {
			t.Fatal("preview exposed private configuration", secret)
		}
	}
	return envelope.Data
}

func TestApplicationConfigurationDraftScopesAndPersistsWithoutDeployment(t *testing.T) {
	s, token, upstream, _ := configurationFixture(t, false)
	before := scopeCall(t, s.Router(), token, "GET", configurationPath+"/configuration", "", 200)
	if !strings.Contains(before, `"editable":true`) || strings.Contains(before, "private-app-password") {
		t.Fatal("wrong visibility", before)
	}
	foreign := strings.Replace(configurationPath, "cyan-new-api", "gold-api", 1)
	scopeCall(t, s.Router(), token, "GET", foreign+"/configuration", "", 403)
	p := configurationPreview(t, s, token)
	req := applicationConfigurationInput{Binding: boundNacosSpec().Nacos, Reason: "关联测试环境配置", Fingerprint: p.Fingerprint, RequestID: "application-config-draft"}
	raw, _ := json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-changes", string(raw), 200)
	waitApplicationWorker(t, s, req.RequestID)
	j, _ := s.jobs.Get(req.RequestID)
	if j.State != jobstore.StateSucceeded || j.Params["publish"] != false {
		t.Fatal(j.State, j.Result)
	}
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-changes", string(raw), 200)
	upstream.mu.Lock()
	posts, builds, config := upstream.posts, upstream.builds, upstream.raw
	upstream.mu.Unlock()
	if posts != 1 || builds != 0 {
		t.Fatal("duplicate write or unexpected build", posts, builds)
	}
	manifest, err := appdeploy.ReadManagedManifest(config, newApplicationSpec())
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := appdeploy.ManifestSettings(manifest)
	if settings.Nacos == nil || settings.Nacos.Binding.Profile != "test-b-cyan" {
		t.Fatal("binding not saved")
	}
	backup := filepath.Join(s.cfg.DataDir, "application-config-backups", req.RequestID+".xml")
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private backup", err)
	}
	records := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments", "", 200)
	if !strings.Contains(records, `"type":"application-config"`) {
		t.Fatal("saved application disappeared from directory")
	}
	scopeCall(t, s.Router(), token, "POST", "/jobs/"+req.RequestID+"/cancel", "{}", 409)
}

func TestApplicationConfigurationInvalidatesDriftAndKeepsCurrentImage(t *testing.T) {
	s, token, upstream, nacos := configurationFixture(t, true)
	p := configurationPreview(t, s, token)
	nacos.mu.Lock()
	nacos.content = "changed-private-config"
	nacos.mu.Unlock()
	req := applicationConfigurationInput{Binding: boundNacosSpec().Nacos, Reason: "关联测试环境配置", Fingerprint: p.Fingerprint, RequestID: "application-config-live"}
	raw, _ := json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-changes", string(raw), 409)
	p = configurationPreview(t, s, token)
	req.Fingerprint = p.Fingerprint
	raw, _ = json.Marshal(req)
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-changes", string(raw), 200)
	waitApplicationWorker(t, s, req.RequestID)
	upstream.mu.Lock()
	fields, builds, config := upstream.fields, upstream.builds, upstream.raw
	upstream.mu.Unlock()
	if builds != 1 || fields["ACTION"] != "DEPLOY_EXISTING_IMAGE" || fields["CREATE_ONLY"] != "false" || fields["RELEASE_ID"] != req.RequestID || fields["IMAGE_REFERENCE"] != "registry.test/cyan/api@sha256:"+strings.Repeat("a", 64) {
		t.Fatal("wrong deployment parameters", fields)
	}
	manifest, _ := appdeploy.ReadManagedManifest(config, newApplicationSpec())
	if !strings.Contains(string(manifest), "private-runtime-value") {
		t.Fatal("unrelated runtime environment lost")
	}
	j, _ := s.jobs.Get(req.RequestID)
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(j.ID)
	if j.State == jobstore.StateSucceeded {
		t.Fatal("Jenkins SUCCESS accepted without applying and verifying binding")
	}
	// Simulate the actual manifest being applied, but no healthy Nacos instances.
	var deployment appsv1.Deployment
	_ = json.Unmarshal(manifest, &deployment)
	deployment.Generation = 2
	deployment.Status = appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	_, err := s.clientset.AppsV1().Deployments("test-b").Update(context.Background(), &deployment, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(j.ID)
	if j.State == jobstore.StateSucceeded {
		t.Fatal("missing Nacos registration accepted")
	}
	_, err = s.clientset.CoreV1().Pods("test-b").Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "current-pod", Namespace: "test-b", Labels: deployment.Spec.Template.Labels}, Status: corev1.PodStatus{PodIP: "10.42.0.10", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	nacos.mu.Lock()
	nacos.hosts = []nacosclient.NamingInstance{{IP: "10.42.0.10", Port: 8080, Healthy: true, Enabled: true}}
	nacos.mu.Unlock()
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(j.ID)
	if j.State != jobstore.StateSucceeded {
		t.Fatal("valid applied configuration was not confirmed", j.State, j.Result)
	}
}

func TestApplicationConfigurationViewerCannotEdit(t *testing.T) {
	s, token, _, _ := configurationFixture(t, false)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读业务配置", Permissions: []string{"page.applications", "jenkins.read"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	body := scopeCall(t, s.Router(), token, "GET", configurationPath+"/configuration", "", 200)
	if !strings.Contains(body, `"editable":false`) {
		t.Fatal("viewer sees editing enabled")
	}
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-plans", `{"reason":"越权编辑"}`, 403)
}

func TestApplicationConfigurationRejectsBusyPipelineAndForeignProfile(t *testing.T) {
	s, token, upstream, _ := configurationFixture(t, false)
	upstream.mu.Lock()
	upstream.active = true
	upstream.mu.Unlock()
	raw, _ := json.Marshal(applicationConfigurationInput{Binding: boundNacosSpec().Nacos, Reason: "关联测试环境配置"})
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-plans", string(raw), 409)
	upstream.mu.Lock()
	upstream.active = false
	upstream.mu.Unlock()
	binding := boundNacosSpec().Nacos
	binding.Profile = "test-b-gold"
	raw, _ = json.Marshal(applicationConfigurationInput{Binding: binding, Reason: "关联测试环境配置"})
	scopeCall(t, s.Router(), token, "POST", configurationPath+"/configuration-plans", string(raw), 403)
}
