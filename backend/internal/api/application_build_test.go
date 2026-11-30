package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestBuildProfilesAreScopedAndRejectForeignGitOrigins(t *testing.T) {
	s, token, created := deploymentFixture(t)
	p := applicationBuildProfile{GitCredential: "private-credential-do-not-expose", GitPrefixes: []string{"https://git.test/cyan/"}, RegistryPrefix: "registry.test/cyan", Namespaces: []string{"test-b"}, ImagePullSecret: "managed-cyan-pull"}
	s.clientset.CoreV1().Secrets("test-b").Create(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: p.ImagePullSecret, Namespace: "test-b"}, Type: corev1.SecretTypeDockerConfigJson, Data: map[string][]byte{".dockerconfigjson": []byte(`{"auths":{}}`)}}, metav1.CreateOptions{})
	other := p
	other.GitPrefixes = []string{"https://git.test/gold/"}
	other.RegistryPrefix = "registry.test/gold"
	raw, _ := json.Marshal(map[string]applicationBuildProfile{"cyan": p, "gold": other})
	t.Setenv("K3SOPS_APPBUILD_PROFILES", string(raw))
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments/options", "", 200)
	if strings.Contains(body, p.GitCredential) || strings.Contains(body, other.RegistryPrefix) {
		t.Fatal("options expose a private credential or foreign connection")
	}
	spec := newApplicationSpec()
	spec.Source = "git"
	spec.Image = ""
	spec.GitURL = "https://git.test/cyan/report.git"
	spec.GitBranch = "release"
	spec.BuildTemplate = "maven21"
	plan := applicationPlan(t, s, token, spec)
	if plan.ImageRepository != "registry.test/cyan/cyan-new-api" {
		t.Fatal(plan)
	}
	if !strings.Contains(plan.Manifest, "name: managed-cyan-pull") {
		t.Fatal("new application did not receive its trusted business pull credential")
	}
	for _, url := range []string{"https://git.test/gold/report.git", "https://git.test/cyan-evil/report.git"} {
		spec.GitURL = url
		b, _ := json.Marshal(spec)
		scopeCall(t, s.Router(), token, "POST", "/clusters/test/application-deployments/plans", string(b), 409)
	}
	if *created != 0 {
		t.Fatal("preview mutated Jenkins")
	}
}
func TestGitBuildTrackingWaitsForArtifactThenVerifiesPinnedImage(t *testing.T) {
	s, _, _ := deploymentFixture(t)
	const repo = "registry.test/cyan/report"
	commit := strings.Repeat("a", 40)
	image := repo + "@sha256:" + strings.Repeat("b", 64)
	j := &jobstore.Job{ID: "git-build-tracking-123", Type: "application-create", Namespace: "test-b", Target: "deployment/report", Params: map[string]any{"source": "git", "imageRepository": repo, "gitBranch": "release", "image": "", "number": 1, "replicas": 1, "business": "cyan", "jenkinsJob": "K3S-PLATFORM/test", "phase": "tracking"}, Stages: []jobstore.Stage{{Name: "Jenkins 发布"}, {Name: "运行验证"}}}
	s.jobs.Create(j)
	s.jobs.StartStage(j.ID, "Jenkins 发布")
	jobID := j.ID
	var mu sync.Mutex
	available := false
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/1/api/json") {
			fmt.Fprint(w, `{"number":1,"result":"SUCCESS","building":false}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/artifact/k3s-ops-release.json") {
			if !available {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(jenkins.ApplicationArtifact{Image: image, Tag: repo + ":b1-test-b-1792560000000-" + commit[:12], Commit: commit, Branch: "release", ReleaseID: jobID, Repository: repo})
			return
		}
		t.Errorf("unexpected Jenkins request %s", r.URL.Path)
		w.WriteHeader(404)
	}))
	defer up.Close()
	s.jenkins = jenkins.New(up.URL, "user", "token")
	j, _ = s.jobs.Get(j.ID)
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(j.ID)
	if j.State != jobstore.StateVerifying || j.Stages[0].State != jobstore.StateSucceeded || j.Stages[1].StartedAt == nil {
		t.Fatalf("artifact wait corrupted stages: %+v", j)
	}
	started := *j.Stages[1].StartedAt
	mu.Lock()
	available = true
	mu.Unlock()
	one := int32(1)
	s.clientset.AppsV1().Deployments("test-b").Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "report", Namespace: "test-b", Generation: 1, Labels: map[string]string{"app.kubernetes.io/managed-by": "k3s-ops", "k3s-ops.io/business": "cyan"}}, Spec: appsv1.DeploymentSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "report", Image: image}}}}}, Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}}, metav1.CreateOptions{})
	s.syncApplicationDeployment(context.Background(), j)
	j, _ = s.jobs.Get(j.ID)
	if j.State != jobstore.StateSucceeded || j.Params["image"] != image || j.Params["sourceCommit"] != commit || !j.Stages[1].StartedAt.Equal(started) {
		t.Fatal(j)
	}
	a := jenkins.ApplicationArtifact{Image: image, Tag: repo + ":b1-test-b-1792560000000-" + commit[:12], Commit: commit, Branch: "release", ReleaseID: jobID, Repository: repo}
	for _, change := range []func(*jenkins.ApplicationArtifact){func(v *jenkins.ApplicationArtifact) { v.ReleaseID = "other" }, func(v *jenkins.ApplicationArtifact) { v.Repository = "registry.test/gold/report" }, func(v *jenkins.ApplicationArtifact) { v.Tag = strings.Replace(v.Tag, ":b1-", ":b2-", 1) }, func(v *jenkins.ApplicationArtifact) { v.Image = repo + ":mutable" }, func(v *jenkins.ApplicationArtifact) { v.Branch = "other" }} {
		bad := a
		change(&bad)
		if validApplicationArtifact(j, 1, &bad) {
			t.Fatal("foreign build result accepted")
		}
	}
}
