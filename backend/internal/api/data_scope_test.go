package api

import (
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/k8s"
	"k3s-ops/backend/internal/registry"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scopeFixture(t *testing.T) (*Server, string) {
	t.Helper()
	s, _, token := accessFixture(t)
	perms := []string{}
	for _, p := range auth.Capabilities() {
		perms = append(perms, p.ID)
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "课程 test-b", Permissions: perms, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	f := informers.NewSharedInformerFactory(fake.NewSimpleClientset(), 0)
	c := &k8s.Cache{}
	f.Core().V1().Nodes().Informer()
	c.Nodes = f.Core().V1().Nodes().Lister()
	f.Core().V1().Namespaces().Informer()
	c.Namespaces = f.Core().V1().Namespaces().Lister()
	f.Core().V1().Pods().Informer()
	c.Pods = f.Core().V1().Pods().Lister()
	f.Core().V1().Services().Informer()
	c.Services = f.Core().V1().Services().Lister()
	f.Core().V1().PersistentVolumeClaims().Informer()
	c.PVCs = f.Core().V1().PersistentVolumeClaims().Lister()
	f.Core().V1().PersistentVolumes().Informer()
	c.PVs = f.Core().V1().PersistentVolumes().Lister()
	f.Core().V1().ConfigMaps().Informer()
	c.ConfigMaps = f.Core().V1().ConfigMaps().Lister()
	f.Apps().V1().Deployments().Informer()
	c.Deployments = f.Apps().V1().Deployments().Lister()
	f.Apps().V1().StatefulSets().Informer()
	c.StatefulSets = f.Apps().V1().StatefulSets().Lister()
	f.Apps().V1().ReplicaSets().Informer()
	c.ReplicaSets = f.Apps().V1().ReplicaSets().Lister()
	f.Apps().V1().DaemonSets().Informer()
	c.DaemonSets = f.Apps().V1().DaemonSets().Lister()
	f.Networking().V1().Ingresses().Informer()
	c.Ingresses = f.Networking().V1().Ingresses().Lister()
	f.Storage().V1().StorageClasses().Informer()
	c.StorageClasses = f.Storage().V1().StorageClasses().Lister()
	f.Events().V1().Events().Informer()
	c.Events = f.Events().V1().Events().Lister()

	idx := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	c.SecretMeta = cache.NewGenericLister(idx, schema.GroupResource{Resource: "secrets"})
	s.cache = c
	s.metrics = &k8s.MetricsPoller{}
	root := t.TempDir()
	s.cat, _ = catalog.Load(filepath.Join(root, "catalog.yaml"))
	os.WriteFile(filepath.Join(root, "env.yaml"), []byte("clusterId: test\nenvironments:\n- id: test\n  name: Test\n  kind: business\n  namespaces: [test-a, test-b]\n"), 0600)
	s.reg, _ = registry.Load(filepath.Join(root, "env.yaml"))
	yes := true
	for _, ns := range []string{"test-a", "test-b"} {
		f.Core().V1().Namespaces().Informer().GetStore().Add(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
	}
	for _, v := range []struct{ ns, name, business string }{{"test-b", "cyan-api", "cyan"}, {"test-b", "gold-api", "gold"}, {"test-a", "cyan-api", "cyan"}} {
		meta := metav1.ObjectMeta{Namespace: v.ns, Name: v.name, Labels: map[string]string{"app": v.name, "shared": "yes"}}
		spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "registry.test/project/" + v.name + ":v1-test-b", EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared"}}}, {ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: v.name}}}}}}}
		f.Apps().V1().Deployments().Informer().GetStore().Add(&appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: meta, Spec: spec}}})
		s.cat.Upsert(catalog.Entry{Namespace: v.ns, Kind: "deployment", Name: v.name, BusinessGroup: v.business, JenkinsJob: v.ns + "/" + v.name})
		f.Core().V1().ConfigMaps().Informer().GetStore().Add(&corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{"key": "private-" + v.name}})
		pm := meta
		pm.Name += "-pod"
		pm.OwnerReferences = []metav1.OwnerReference{{Kind: "Deployment", Name: v.name, Controller: &yes}}
		f.Core().V1().Pods().Informer().GetStore().Add(&corev1.Pod{ObjectMeta: pm, Spec: spec})
		f.Events().V1().Events().Informer().GetStore().Add(&eventsv1.Event{ObjectMeta: meta, Regarding: corev1.ObjectReference{Kind: "Pod", Namespace: v.ns, Name: pm.Name}})
	}
	f.Core().V1().ConfigMaps().Informer().GetStore().Add(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "test-b", Name: "shared"}, Data: map[string]string{"key": "both-businesses"}})
	for _, name := range []string{"cyan-api", "gold-api", "shared"} {
		sel := map[string]string{"app": name}
		if name == "shared" {
			sel = map[string]string{"shared": "yes"}
		}
		f.Core().V1().Services().Informer().GetStore().Add(&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "test-b", Name: name}, Spec: corev1.ServiceSpec{Selector: sel}})
	}
	f.Networking().V1().Ingresses().Informer().GetStore().Add(&netv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "test-b", Name: "mixed"}, Spec: netv1.IngressSpec{DefaultBackend: &netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: "shared"}}}})
	return s, token
}
func scopeCall(t *testing.T, r http.Handler, token, method, path, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s -> %d want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.String()
}
func TestDataScopeFiltersListsAggregatesAndSearch(t *testing.T) {
	s, token := scopeFixture(t)
	r := s.Router()
	for _, path := range []string{"/catalog", "/namespaces/test-b/workloads", "/namespaces/test-b/services", "/namespaces/test-b/configmaps", "/search?q=api", "/environments", "/clusters/test/overview"} {
		body := scopeCall(t, r, token, "GET", path, "", 200)
		if strings.Contains(body, "gold-api") || strings.Contains(body, "test-a") || strings.Contains(body, "both-businesses") {
			t.Fatalf("scope leak %s: %s", path, body)
		}
	}
	body := scopeCall(t, r, token, "GET", "/namespaces/test-b/workloads", "", 200)
	var out struct{ Data []workloadRow }
	json.Unmarshal([]byte(body), &out)
	if len(out.Data) != 1 || out.Data[0].Name != "cyan-api" {
		t.Fatal(body)
	}
	scopeCall(t, r, token, "GET", "/namespaces/test-b/configmaps/cyan-api", "", 200)
	for _, path := range []string{"/namespaces/test-b/workloads/deployment/gold-api", "/namespaces/test-a/workloads", "/namespaces/test-b/pods/gold-api-pod/logs", "/namespaces/test-b/pods/gold-api-pod/logs/stream", "/namespaces/test-b/configmaps/shared", "/namespaces/test-b/secrets/unknown", "/clusters/test/nodes", "/clusters/test/nacos/instances", "/clusters/test/prometheus/query?q=up"} {
		scopeCall(t, r, token, "GET", path, "", 403)
	}
	for _, path := range []string{"/namespaces/test-b/workloads/deployment/gold-api/scale", "/namespaces/test-a/workloads/deployment/cyan-api/scale", "/namespaces/test-b/configmaps/shared/changes", "/clusters/test/environment-plans", "/clusters/test/nodes/test/cordon"} {
		scopeCall(t, r, token, "POST", path, `{}`, 403)
	}
	scopeCall(t, r, token, "PUT", "/catalog", `{}`, 403)
}
func TestScopeSharedResourcesAndEmptySelections(t *testing.T) {
	s, _ := scopeFixture(t)
	q := s.newRequestScope(&auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}})
	for _, v := range [][3]string{{"configmap", "test-b", "shared"}, {"service", "test-b", "shared"}, {"ingress", "test-b", "mixed"}, {"pod", "test-b", "gold-api-pod"}, {"event", "test-b", "gold-api"}} {
		if q.allowed(v[0], v[1], v[2]) {
			t.Fatalf("allowed shared/foreign %v", v)
		}
	}
	if !q.allowed("pod", "test-b", "cyan-api-pod") || !q.allowed("event", "test-b", "cyan-api") {
		t.Fatal("lost authorized owner chain")
	}
	both := s.newRequestScope(&auth.DataScope{Businesses: []string{"cyan", "gold"}, Namespaces: []string{"test-b"}})
	if !both.allowed("configmap", "test-b", "shared") || !both.allowed("service", "test-b", "shared") {
		t.Fatal("joint ownership denied despite full grant")
	}
	empty := s.newRequestScope(&auth.DataScope{})
	if empty.allowed("deployment", "test-b", "cyan-api") {
		t.Fatal("empty selection grants all")
	}
	nsOnly := s.newRequestScope(&auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}})
	if !nsOnly.allowed("configmap", "test-b", "shared") || nsOnly.allowed("deployment", "test-a", "cyan-api") {
		t.Fatal("namespace-only scope incorrect")
	}
}
func TestScopeRevocationAndJenkinsTargets(t *testing.T) {
	s, token := scopeFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"property":[{"parameterDefinitions":[{"name":"TEST_ENV","type":"ChoiceParameterDefinition","choices":["test-b","test-a"],"defaultParameterValue":{"value":"test-b"}}]}]}`)
	}))
	defer up.Close()
	s.jenkins = jenkins.New(up.URL, "test", "token")
	r := gin.New()
	hit := 0
	r.POST("/api/v1/clusters/:cid/jenkins/trigger", s.authMiddleware(), s.pageAuthorization(), s.dataAuthorization(), func(c *gin.Context) { hit++; c.Status(204) })
	scopeCall(t, r, token, "POST", "/clusters/test/jenkins/trigger", `{"job":"test-b/cyan-api","params":{"TEST_ENV":"test-b"}}`, 204)
	for _, body := range []string{`{"job":"test-b/gold-api"}`, `{"job":"test-a/cyan-api"}`, `{"job":"test-b/cyan-api","params":{"TEST_ENV":"test-a"}}`, `{"job":"test-b/cyan-api","params":{"NAMESPACE":"test-a"}}`} {
		scopeCall(t, r, token, "POST", "/clusters/test/jenkins/trigger", body, 403)
	}
	if hit != 1 {
		t.Fatal("unauthorized mutation reached handler")
	}
	s.cat.Upsert(catalog.Entry{Namespace: "test-a", Kind: "deployment", Name: "cyan-api", BusinessGroup: "cyan", JenkinsJob: "test-b/cyan-api"})
	scopeCall(t, r, token, "POST", "/clusters/test/jenkins/trigger", `{"job":"test-b/cyan-api"}`, 403)
	role := auth.RoleDefinition{ID: "limited", Name: "revoked", Permissions: []string{"page.applications", "jenkins.read", "jenkins.trigger"}, Scope: &auth.DataScope{}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, token, "POST", "/clusters/test/jenkins/trigger", `{"job":"test-b/cyan-api"}`, 403)
}
