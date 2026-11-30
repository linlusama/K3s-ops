package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/config"
	"k3s-ops/backend/internal/harbor"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/registry"
	"k3s-ops/backend/internal/releases"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

var oldDigest = "sha256:" + strings.Repeat("a", 64)
var newDigest = "sha256:" + strings.Repeat("b", 64)

type rollbackFixture struct {
	s                      *Server
	kube                   *fake.Clientset
	calls                  int
	absent, busy, failPost bool
	result                 string
	repo                   string
}

func fixture(t *testing.T) *rollbackFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	f := &rollbackFixture{result: "SUCCESS"}
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.absent {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `[{"digest":%q,"tags":[{"name":"older-test-b"}],"push_time":"2026-10-09T00:00:00Z"}]`, newDigest)
	}))
	t.Cleanup(h.Close)
	t.Setenv("K3SOPS_HARBOR_URL", h.URL)
	t.Setenv("K3SOPS_HARBOR_USER", "user")
	f.repo = strings.TrimPrefix(h.URL, "http://") + "/business/app"
	j := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			f.calls++
			if f.failPost {
				http.Error(w, "uncertain", 502)
				return
			}
			r.ParseForm()
			if r.Form.Get("TARGET_IMAGE") != f.repo+"@"+newDigest {
				t.Errorf("unpinned target %s", r.Form.Get("TARGET_IMAGE"))
			}
			w.Header().Set("Location", "/queue/item/12/")
			w.WriteHeader(201)
		case strings.Contains(r.URL.Path, "/queue/"):
			fmt.Fprint(w, `{"executable":{"number":7}}`)
		case strings.Contains(r.URL.Path, "/7/"):
			fmt.Fprintf(w, `{"number":7,"building":false,"result":%q}`, f.result)
		default:
			fmt.Fprintf(w, `{"inQueue":%t,"lastBuild":{"number":7,"building":false,"result":"SUCCESS"}}`, f.busy)
		}
	}))
	t.Cleanup(j.Close)
	replicas := int32(2)
	controller := true
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "test-b", UID: types.UID("uid-app"), ResourceVersion: "17", Generation: 1}, Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "app"}}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "app"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: f.repo + ":current"}}}}}, Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 2, ReadyReplicas: 2, UpdatedReplicas: 2, AvailableReplicas: 2}}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "test-b", UID: "uid-rs", Labels: map[string]string{"app": "app"}, OwnerReferences: []metav1.OwnerReference{{UID: dep.UID, Controller: &controller}}}}
	f.kube = fake.NewSimpleClientset(dep, rs)
	for _, name := range []string{"pod1", "pod2"} {
		_, err := f.kube.CoreV1().Pods("test-b").Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"app": "app"}, OwnerReferences: []metav1.OwnerReference{{UID: rs.UID, Controller: &controller}}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "web", Ready: true, ImageID: f.repo + "@" + oldDigest}}}}, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
	}
	cat, _ := catalog.Load(filepath.Join(dir, "catalog.yaml"))
	cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "app", JenkinsJob: "TEAM/app"})
	envPath := filepath.Join(dir, "env.yaml")
	os.WriteFile(envPath, []byte("clusterId: main\nenvironments:\n- id: test-b\n  kind: business\n  namespaces: [test-b]\n"), 0600)
	reg, _ := registry.Load(envPath)
	store, e := releases.Open(filepath.Join(dir, "releases.json"))
	if e != nil {
		t.Fatal(e)
	}
	a, _ := audit.Open(filepath.Join(dir, "audit.jsonl"))
	t.Cleanup(func() { a.Close() })
	base, _, _ := accessFixture(t)
	f.s = &Server{auth: base.auth, cfg: &config.AppConfig{ClusterID: "main"}, state: &k8s.ClusterState{}, clientset: f.kube, cat: cat, reg: reg, releases: store, harbor: harbor.New(), jenkins: jenkins.New(j.URL, "u", "t"), audit: a, rollbackJob: "K3SOPS-IMAGE-ROLLBACK"}
	json.Unmarshal([]byte(fmt.Sprintf(`{"test-b/app":{"container":"web","repository":%q}}`, f.repo)), &f.s.rollbackTargets)
	return f
}
func (f *rollbackFixture) request() rollbackRequest {
	return rollbackRequest{RequestID: "rel-request-one", Job: "TEAM/app", Namespace: "test-b", Name: "app", Digest: newDigest, ExpectedUID: "uid-app", ExpectedVersion: "17", Reason: "恢复已知版本", UnverifiedConfirmed: true}
}
func (f *rollbackFixture) post(q rollbackRequest) *httptest.ResponseRecorder {
	b, _ := json.Marshal(q)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("user", "admin")
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader(string(b)))
	f.s.handleRollback(c)
	return w
}
func TestRollbackPreflightAndIdempotentDispatch(t *testing.T) {
	f := fixture(t)
	q := f.request()
	for i := 0; i < 2; i++ {
		w := f.post(q)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if f.calls != 1 {
		t.Fatal(f.calls)
	}
	r, _ := f.s.releases.Get(q.RequestID)
	if len(r.Before) != 1 || r.Before[0].Replicas != 2 || r.TargetDigest != newDigest {
		t.Fatal(r)
	}
	q.RequestID = "rel-another-one"
	if w := f.post(q); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.calls != 1 {
		t.Fatal("duplicate dispatch")
	}
}
func TestRollbackPreflightRejectsUnsafeOrStaleSelection(t *testing.T) {
	for _, name := range []string{"stale", "uid", "unverified", "missing", "wrong-target", "frozen", "shared-job", "busy", "invalid-digest", "current", "allowlist"} {
		t.Run(name, func(t *testing.T) {
			f := fixture(t)
			q := f.request()
			switch name {
			case "stale":
				q.ExpectedVersion = "16"
			case "uid":
				q.ExpectedUID = "old"
			case "unverified":
				q.UnverifiedConfirmed = false
			case "missing":
				f.absent = true
			case "wrong-target":
				q.Namespace = "prod"
			case "frozen":
				f.s.reg.SetState("test-b", registry.StateFrozen)
			case "shared-job":
				f.s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "other", JenkinsJob: "TEAM/app"})
			case "busy":
				f.busy = true
			case "invalid-digest":
				q.Digest = "latest"
			case "current":
				q.Digest = oldDigest
			case "allowlist":
				f.s.rollbackTargets = nil
			}
			w := f.post(q)
			if w.Code == 200 || f.calls != 0 {
				t.Fatal(w.Code, w.Body.String(), f.calls)
			}
		})
	}
}
func TestUnknownSubmitIsPersistedAndCannotResubmit(t *testing.T) {
	f := fixture(t)
	f.failPost = true
	q := f.request()
	w := f.post(q)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	r, _ := f.s.releases.Get(q.RequestID)
	if r.Status.Phase != "unknown" {
		t.Fatal(r)
	}
	f.post(q)
	if f.calls != 1 {
		t.Fatal("resubmitted uncertain request")
	}
}
func TestRuntimeVerificationRequiresTargetDigestAndAllReplicas(t *testing.T) {
	f := fixture(t)
	q := f.request()
	f.post(q)
	r, _ := f.s.releases.Get(q.RequestID)
	r = f.s.resolveRelease(context.Background(), r)
	if r.Status.Phase != "verifying" {
		t.Fatal(r.Status)
	}
	d, _ := f.kube.AppsV1().Deployments("test-b").Get(context.Background(), "app", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers[0].Image = f.repo + "@" + newDigest
	f.kube.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	r = f.s.resolveRelease(context.Background(), r)
	if r.Status.Phase != "verifying" {
		t.Fatal("spec update alone counted as success", r.Status)
	}
	for _, name := range []string{"pod1", "pod2"} {
		p, _ := f.kube.CoreV1().Pods("test-b").Get(context.Background(), name, metav1.GetOptions{})
		p.Status.ContainerStatuses[0].ImageID = f.repo + "@" + newDigest
		f.kube.CoreV1().Pods("test-b").UpdateStatus(context.Background(), p, metav1.UpdateOptions{})
	}
	r = f.s.resolveRelease(context.Background(), r)
	if r.Status.Phase != "success" || r.FinishedAt == nil {
		t.Fatal(r.Status)
	}
	f.s.releases.Update(q.RequestID, func(v *releases.Record) { *v = r })
	rows, e := f.s.versions(r.After[0])
	if e != nil || len(rows) != 1 || !rows[0].Verified {
		t.Fatal(rows, e)
	}
	d.Spec.Replicas = new(int32)
	*d.Spec.Replicas = 3
	f.kube.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	past := time.Now().Add(-16 * time.Minute)
	r.VerifySince = &past
	r.Status.Phase = "verifying"
	r = f.s.resolveRelease(context.Background(), r)
	if r.Status.Phase != "failure" {
		t.Fatal(r.Status)
	}
}
func TestExternalPodsAndBuildOnlyCannotVerifyVersion(t *testing.T) {
	f := fixture(t)
	p, _ := f.kube.CoreV1().Pods("test-b").Get(context.Background(), "pod1", metav1.GetOptions{})
	p.OwnerReferences = nil
	f.kube.CoreV1().Pods("test-b").Update(context.Background(), p, metav1.UpdateOptions{})
	snap, e := f.s.snapshot(context.Background(), "test-b", "app")
	if e != nil || snap.Ready {
		t.Fatal(snap, e)
	}
	r := releases.Record{Number: 7, ExecutionJob: "TEAM/app", BuildOnly: true}
	r = f.s.resolveRelease(context.Background(), r)
	if r.Status.Phase != "built" {
		t.Fatal(r.Status)
	}
}
