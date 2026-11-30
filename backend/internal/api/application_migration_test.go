package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jenkins"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	ktesting "k8s.io/client-go/testing"
)

type migrationJenkins struct {
	mu     sync.Mutex
	raw    string
	writes int
}

func migrationFixture(t *testing.T) (*Server, string, *fake.Clientset, *migrationJenkins) {
	t.Helper()
	s, token, _ := deploymentFixture(t)
	s.cfg.DataDir = t.TempDir()
	spec := newApplicationSpec()
	spec.Exposure = "both"
	spec.IngressHost = "cyan.example.test"
	spec.IngressClass = "traefik"
	spec.ReadinessPath = "/health"
	plan, e := appdeploy.Render(spec, appdeploy.Target{Kubeconfig: "/ops/test-b", NamespaceCAUID: "ca"})
	if e != nil {
		t.Fatal(e)
	}
	raw := appdeploy.ConfigXML(plan)
	manifest, _ := appdeploy.ReadManagedManifest(raw, spec)
	var d appsv1.Deployment
	json.Unmarshal(manifest, &d)
	d.UID = "original-deployment"
	d.ResourceVersion = "1"
	d.Generation = 1
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, ReadyReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
	objects := []runtime.Object{&d}
	network, _ := appdeploy.ReadManagedNetwork(raw, spec)
	for _, r := range network {
		switch r.Kind {
		case "service":
			var v corev1.Service
			json.Unmarshal(r.JSON, &v)
			v.UID = "original-service"
			v.ResourceVersion = "1"
			v.Spec.ClusterIP = "10.0.0.1"
			v.Spec.Ports[0].NodePort = 31001
			objects = append(objects, &v)
		case "ingress":
			var v netv1.Ingress
			json.Unmarshal(r.JSON, &v)
			v.UID = "original-ingress"
			v.ResourceVersion = "1"
			objects = append(objects, &v)
		}
	}
	c := fake.NewSimpleClientset(objects...)
	s.clientset = c
	s.metadata = metadatafake.NewSimpleMetadataClient(metadatafake.NewTestScheme())
	c.PrependReactor("*", "*", func(a ktesting.Action) (bool, runtime.Object, error) {
		switch v := a.(type) {
		case ktesting.CreateActionImpl:
			if len(a.(ktesting.CreateActionImpl).GetCreateOptions().DryRun) > 0 {
				return true, v.GetObject().DeepCopyObject(), nil
			}
			obj := v.GetObject().DeepCopyObject()
			switch resource := obj.(type) {
			case *appsv1.Deployment:
				resource.UID = "new-deployment"
				resource.ResourceVersion = "1"
				resource.Generation = 1
				resource.Status = appsv1.DeploymentStatus{ObservedGeneration: 1, ReadyReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1}
			case *corev1.Service:
				resource.UID = "new-service"
				resource.ResourceVersion = "1"
				resource.Spec.ClusterIP = "10.0.0.2"
				resource.Spec.Ports[0].NodePort = 31002
			case *netv1.Ingress:
				resource.UID = "new-ingress"
				resource.ResourceVersion = "1"
			}
			if err := c.Tracker().Create(a.GetResource(), obj, a.GetNamespace()); err != nil {
				return true, nil, err
			}
			return true, obj, nil
		case ktesting.UpdateActionImpl:
			if len(a.(ktesting.UpdateActionImpl).GetUpdateOptions().DryRun) > 0 {
				return true, v.GetObject().DeepCopyObject(), nil
			}
		case ktesting.DeleteActionImpl:
			if len(v.GetDeleteOptions().DryRun) > 0 {
				return true, nil, nil
			}
		}
		return false, nil, nil
	})
	j := &migrationJenkins{raw: raw}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		j.mu.Lock()
		defer j.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "config.xml"):
			if r.Method == "POST" {
				b, _ := io.ReadAll(r.Body)
				j.raw = string(b)
				j.writes++
			}
			fmt.Fprint(w, j.raw)
		case strings.HasSuffix(r.URL.Path, "api/json"):
			fmt.Fprint(w, `{"inQueue":false,"lastBuild":{"number":4,"building":false,"result":"SUCCESS"}}`)
		case r.URL.Path == "/pipeline-model-converter/validate":
			fmt.Fprint(w, "Jenkinsfile successfully validated.")
		default:
			t.Errorf("unexpected Jenkins mutation: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(up.Close)
	s.jenkins = jenkins.New(up.URL, "user", "token")
	s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: spec.Name, BusinessGroup: "cyan", JenkinsJob: plan.Job, Owner: "owner"})
	return s, token, c, j
}
func migrationInput() applicationMigrationInput {
	return applicationMigrationInput{NewName: "cyan-renamed-api", DisplayName: "课程新业务", KeepAliases: true, Reason: "统一资源命名"}
}
func migrationPreview(t *testing.T, s *Server, token string, req applicationMigrationInput) applicationMigrationPlan {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "POST", managementPath+"/migration-plans", managementJSON(req), 200)
	if strings.Contains(body, "containers") || strings.Contains(body, "KUBECONFIG") || strings.Contains(body, "SOURCE_CREDENTIAL") {
		t.Fatal("private manifest or Jenkins configuration exposed")
	}
	var result struct{ Data applicationMigrationPlan }
	json.Unmarshal([]byte(body), &result)
	return result.Data
}
func migrationSubmit(t *testing.T, s *Server, token string, req applicationMigrationInput, p applicationMigrationPlan, id string) {
	t.Helper()
	req.Fingerprint = p.Fingerprint
	req.RequestID = id
	req.Confirmation = "test-b/cyan-new-api -> " + req.NewName
	scopeCall(t, s.Router(), token, "POST", managementPath+"/migrations", managementJSON(req), 200)
}
func waitMigration(t *testing.T, s *Server, id string) {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		s.deployment.mu.Lock()
		running := s.deployment.running[id]
		s.deployment.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("migration worker did not finish")
}

func TestApplicationMigrationCreatesNewIdentityPreservesAccessAndRetargetsJenkins(t *testing.T) {
	s, token, c, jk := migrationFixture(t)
	req := migrationInput()
	p := migrationPreview(t, s, token, req)
	jk.mu.Lock()
	if jk.writes != 0 {
		t.Fatal("preview changed Jenkins")
	}
	jk.mu.Unlock()
	assertNoRemoval(t, c)
	id := "application-migrate-test-0001"
	migrationSubmit(t, s, token, req, p, id)
	waitMigration(t, s, id)
	job, _ := s.jobs.Get(id)
	if job.State != jobstore.StateSucceeded {
		t.Fatalf("migration failed: %+v", job)
	}
	ctx := context.Background()
	newDep, e := c.AppsV1().Deployments("test-b").Get(ctx, req.NewName, metav1.GetOptions{})
	if e != nil || newDep.UID != "new-deployment" {
		t.Fatal("new Deployment missing", e)
	}
	if _, e = c.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{}); e == nil {
		t.Fatal("old Deployment remains")
	}
	oldService, _ := c.CoreV1().Services("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	newService, _ := c.CoreV1().Services("test-b").Get(ctx, req.NewName, metav1.GetOptions{})
	if oldService.Spec.Ports[0].NodePort != 31001 || newService.Spec.Ports[0].NodePort != 31002 || oldService.Spec.Selector["k3s-ops.io/deployment-id"] != newDep.Spec.Selector.MatchLabels["k3s-ops.io/deployment-id"] {
		t.Fatal("compatibility access did not switch safely")
	}
	if _, e = c.NetworkingV1().Ingresses("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{}); e == nil {
		t.Fatal("old Ingress remains")
	}
	newIngress, e := c.NetworkingV1().Ingresses("test-b").Get(ctx, req.NewName, metav1.GetOptions{})
	if e != nil || newIngress.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Name != req.NewName {
		t.Fatal("Ingress backend not retargeted")
	}
	entry := s.cat.Lookup("test-b", "deployment", req.NewName)
	if entry.DisplayName != req.DisplayName || entry.JenkinsJob == "" || entry.Owner != "owner" || entry.ImageRepository != "registry.test/cyan/api" {
		t.Fatalf("catalog migration incomplete %+v", entry)
	}
	jk.mu.Lock()
	actual := jk.raw
	writes := jk.writes
	jk.mu.Unlock()
	if paused, e := appdeploy.PipelineDisabled(actual); e != nil || paused {
		t.Fatal("pipeline remains disabled")
	}
	if _, e = appdeploy.ReadManagedManifest(actual, appdeploy.Spec{Namespace: "test-b", Kind: "deployment", Name: req.NewName, Business: "cyan"}); e != nil {
		t.Fatal("future Jenkins deployment still targets old identity", e)
	}
	migrationSubmit(t, s, token, req, p, id)
	jk.mu.Lock()
	defer jk.mu.Unlock()
	if jk.writes != writes {
		t.Fatal("idempotent request repeated external writes")
	}
}

func TestApplicationMigrationKeepsDedicatedNodePortWithoutLegacyAliases(t *testing.T) {
	s, token, client, _ := migrationFixture(t)
	ctx := context.Background()
	deployments := client.AppsV1().Deployments("test-b")
	old, err := deployments.Get(ctx, "cyan-new-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mapping := &corev1.Service{ObjectMeta: metav1.ObjectMeta{
		Name: "ops-nodeport-example", Namespace: old.Namespace, UID: "mapping-uid", ResourceVersion: "1",
		Labels:          map[string]string{appNodePortLabel: "true"},
		OwnerReferences: []metav1.OwnerReference{nodePortOwner("deployment", old.Name, old.UID)},
	}, Spec: corev1.ServiceSpec{
		Selector: old.Spec.Selector.MatchLabels, Type: corev1.ServiceTypeNodePort,
		Ports: []corev1.ServicePort{{Name: "tcp", Protocol: corev1.ProtocolTCP, Port: 8999, TargetPort: intstr.FromInt32(8999), NodePort: 31077}},
	}}
	if err = client.Tracker().Create(corev1.SchemeGroupVersion.WithResource("services"), mapping, old.Namespace); err != nil {
		t.Fatal(err)
	}
	req := migrationInput()
	req.KeepAliases = false
	plan := migrationPreview(t, s, token, req)
	id := "application-migrate-nodeport-test"
	migrationSubmit(t, s, token, req, plan, id)
	waitMigration(t, s, id)
	job, _ := s.jobs.Get(id)
	if job.State != jobstore.StateSucceeded {
		t.Fatalf("migration failed: %+v", job)
	}
	next, err := deployments.Get(ctx, req.NewName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := client.CoreV1().Services(old.Namespace).Get(ctx, mapping.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ownedNodePort(live, nodePortOwner("deployment", next.Name, next.UID)); !ok ||
		live.UID != mapping.UID || live.Spec.Ports[0].NodePort != 31077 ||
		live.Spec.Selector["k3s-ops.io/deployment-id"] != next.Spec.Selector.MatchLabels["k3s-ops.io/deployment-id"] {
		t.Fatalf("NodePort identity or selection changed incorrectly: %+v", live)
	}
}

func TestApplicationMigrationFailureRestoresOriginalWithoutDeletingOldApp(t *testing.T) {
	s, token, c, jk := migrationFixture(t)
	req := migrationInput()
	p := migrationPreview(t, s, token, req)
	// Make the newly created deployment unreadable after creation, before cutover.
	c.PrependReactor("get", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.(ktesting.GetAction).GetName() == req.NewName {
			if v, e := c.Tracker().Get(a.GetResource(), a.GetNamespace(), req.NewName); e == nil {
				d := v.(*appsv1.Deployment).DeepCopy()
				d.UID = "replaced-outside-console"
				return true, d, nil
			}
		}
		return false, nil, nil
	})
	id := "application-migrate-fail-0001"
	migrationSubmit(t, s, token, req, p, id)
	waitMigration(t, s, id)
	job, _ := s.jobs.Get(id)
	if job.State == jobstore.StateSucceeded {
		t.Fatal("resource replacement silently accepted")
	}
	if _, e := c.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{}); e != nil {
		t.Fatal("old app deleted before new verification")
	}
	entry := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	if entry.JenkinsJob == "" {
		t.Fatal("original catalog lost")
	}
	jk.mu.Lock()
	defer jk.mu.Unlock()
	if paused, _ := appdeploy.PipelineDisabled(jk.raw); paused {
		t.Fatal("safe rollback did not restore original pipeline")
	}
}

func TestApplicationMigrationRejectsStalePlanPersistentVolumeAndMissingCapability(t *testing.T) {
	s, token, c, jk := migrationFixture(t)
	req := migrationInput()
	p := migrationPreview(t, s, token, req)
	jk.mu.Lock()
	jk.raw = strings.Replace(jk.raw, "<description>", "<description>changed ", 1)
	jk.mu.Unlock()
	req.Fingerprint = p.Fingerprint
	req.RequestID = "application-stale-migrate-0001"
	req.Confirmation = "test-b/cyan-new-api -> " + req.NewName
	scopeCall(t, s.Router(), token, "POST", managementPath+"/migrations", managementJSON(req), 409)
	assertNoRemoval(t, c)
	dep, _ := c.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	dep.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "business-data"}}}}
	c.AppsV1().Deployments("test-b").Update(context.Background(), dep, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", managementPath+"/migration-plans", managementJSON(req), 409)
	s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只能修改展示名", Permissions: []string{"page.applications", "applications.rename"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false)
	scopeCall(t, s.Router(), token, "POST", managementPath+"/migration-plans", managementJSON(req), 403)
	assertNoRemoval(t, c)
}

func TestApplicationMigrationUnreadyNewPodsRestoresOldAndCleansNewResources(t *testing.T) {
	s, token, c, jk := migrationFixture(t)
	req := migrationInput()
	p := migrationPreview(t, s, token, req)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.deployment.ctx = ctx
	c.PrependReactor("get", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
		if a.(ktesting.GetAction).GetName() == req.NewName {
			if obj, e := c.Tracker().Get(a.GetResource(), a.GetNamespace(), req.NewName); e == nil {
				cancel()
				d := obj.(*appsv1.Deployment).DeepCopy()
				d.Status = appsv1.DeploymentStatus{}
				return true, d, nil
			}
		}
		return false, nil, nil
	})
	id := "application-unready-migrate-0001"
	migrationSubmit(t, s, token, req, p, id)
	waitMigration(t, s, id)
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StateFailedExecute {
		t.Fatalf("unready migration did not roll back: %+v", j)
	}
	if _, e := c.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{}); e != nil {
		t.Fatal("old application was removed")
	}
	if _, e := c.AppsV1().Deployments("test-b").Get(context.Background(), req.NewName, metav1.GetOptions{}); e == nil {
		t.Fatal("new unready application was not cleaned")
	}
	service, _ := c.CoreV1().Services("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	if service.Annotations["k3s-ops.io/migration-alias"] != "" {
		t.Fatal("traffic switched before new Pods were ready")
	}
	jk.mu.Lock()
	defer jk.mu.Unlock()
	if paused, _ := appdeploy.PipelineDisabled(jk.raw); paused {
		t.Fatal("original pipeline not restored")
	}
}
