package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/harbor"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestAutomationImageReleaseUsesOnlyTheSelectedContainer(t *testing.T) {
	f := newAutoFixture(t, true)
	f.rawConfig = `<flow-definition><definition class="org.jenkinsci.plugins.workflow.cps.CpsScmFlowDefinition"><scriptPath>Jenkinsfile</scriptPath></definition></flow-definition>`
	digest := "sha256:" + strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2.0/projects/cyan/repositories/cyan-api/artifacts/"+digest &&
			r.URL.Path != "/api/v2.0/projects/cyan/repositories/cyan-api/artifacts/release-tag" {
			t.Errorf("unexpected registry request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"digest":%q}`, digest)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	image := host + "/cyan/cyan-api@" + digest
	t.Setenv("K3SOPS_HARBOR_USER", "test-registry-reader")
	f.s.harbor = harbor.New()
	f.s.harbor.BaseURL = server.URL
	ctx := context.Background()
	d, err := f.s.clientset.AppsV1().Deployments("test-b").Get(ctx, "cyan-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	zero := int32(0)
	d.Spec.Replicas = &zero
	d.Status.ReadyReplicas, d.Status.Replicas, d.Status.AvailableReplicas, d.Status.UpdatedReplicas = 0, 0, 0, 0
	d.ResourceVersion = "12"
	d.Spec.Template.Spec.Containers = []corev1.Container{
		{Name: "proxy", Image: host + "/common/proxy:v1"},
		{Name: "app", Image: host + "/cyan/cyan-api:v1", Env: []corev1.EnvVar{{Name: "APP_ENV", Value: "test-b"}}},
	}
	client := fake.NewSimpleClientset(d)
	f.s.clientset = client
	f.s.environmentWriter = func(namespace string) (kubernetes.Interface, error) {
		if namespace != "test-b" {
			t.Fatalf("unexpected writer namespace %s", namespace)
		}
		return client, nil
	}
	dryRuns, patches := 0, 0
	client.PrependReactor("patch", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		p := action.(clienttesting.PatchActionImpl)
		if len(p.GetPatchOptions().DryRun) > 0 {
			dryRuns++
			preview := d.DeepCopy()
			preview.Spec.Template.Spec.Containers[1].Image = image
			return true, preview, nil
		}
		patches++
		return false, nil, nil
	})
	entry := f.s.cat.Lookup("test-b", "deployment", "cyan-api")
	if err := f.s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-shadow", BusinessGroup: "cyan", JenkinsJob: entry.JenkinsJob}); err != nil {
		t.Fatal(err)
	}
	options := autoCall(t, f.s, f.token, "GET", "/automation/apps/test-b/deployment/cyan-api/release-options", "", 200)["data"].(map[string]any)
	if options["releaseMethod"] != "kubernetes-image" || options["container"] != "app" || options["canPublish"] != true {
		t.Fatalf("legacy/app-specific image route missing: %v", options)
	}
	tg := automationTarget{ClusterID: "test", Namespace: "test-b", Kind: "deployment", Name: "cyan-api"}
	input := func(ref string) string {
		b, _ := json.Marshal(automationPlanInput{Target: tg, Image: ref, Reason: "verified test"})
		return string(b)
	}
	autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input(host+"/common/proxy@"+digest), 400)
	autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input(""), 400)
	plan := autoCall(t, f.s, f.token, "POST", "/automation/release-plans", input(host+"/cyan/cyan-api:release-tag"), 200)["data"].(map[string]any)
	if dryRuns != 1 || patches != 0 || plan["container"] != "app" || plan["image"] != image {
		t.Fatalf("preview should pin the tag and only run Kubernetes dry-run")
	}
	req := fmt.Sprintf(`{"planId":%q,"requestId":"image-release-verify-01"}`, plan["id"])
	result := autoCall(t, f.s, f.token, "POST", "/automation/releases", req, 200)["data"].(map[string]any)
	autoCall(t, f.s, f.token, "POST", "/automation/releases", req, 200)
	if result["workloadImage"] != image || f.calls.Load() != 0 || patches != 1 {
		t.Fatal("legacy image release dispatched to Jenkins or wrote twice")
	}
	actual, err := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-api", metav1.GetOptions{})
	if err != nil || actual.Spec.Template.Spec.Containers[0].Image != d.Spec.Template.Spec.Containers[0].Image ||
		actual.Spec.Template.Spec.Containers[1].Image != image || actual.Spec.Template.Spec.Containers[1].Env[0].Value != "test-b" || *actual.Spec.Replicas != 0 {
		t.Fatal("image release changed unrelated workload state", err)
	}
	record, _ := f.s.releases.Get("image-release-verify-01")
	if verified := f.s.resolveRelease(ctx, record); verified.Status.Phase != "success" {
		t.Fatalf("explicitly stopped workload version was not verified: %#v", verified.Status)
	}
}
