package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	metadatafake "k8s.io/client-go/metadata/fake"
	ktesting "k8s.io/client-go/testing"
)

const managementPath = "/namespaces/test-b/applications/deployment/cyan-new-api"

func managementFixture(t *testing.T) (*Server, string, *fake.Clientset) {
	t.Helper()
	s, token, _ := deploymentFixture(t)
	s.cfg.DataDir = t.TempDir()
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "test-b", UID: types.UID(name + "-uid"), ResourceVersion: "1"}
	}
	deploy := func(name string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: meta(name), Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name, "shared": "yes"}}}}}
	}
	ingress := func(name string, backends ...string) *netv1.Ingress {
		v := &netv1.Ingress{ObjectMeta: meta(name)}
		for _, backend := range backends {
			v.Spec.Rules = append(v.Spec.Rules, netv1.IngressRule{IngressRuleValue: netv1.IngressRuleValue{HTTP: &netv1.HTTPIngressRuleValue{Paths: []netv1.HTTPIngressPath{{Backend: netv1.IngressBackend{Service: &netv1.IngressServiceBackend{Name: backend}}}}}}})
		}
		return v
	}
	client := fake.NewSimpleClientset(deploy("cyan-new-api"), deploy("gold-api"),
		&corev1.Service{ObjectMeta: meta("private"), Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "cyan-new-api"}}},
		&corev1.Service{ObjectMeta: meta("shared"), Spec: corev1.ServiceSpec{Selector: map[string]string{"shared": "yes"}}},
		ingress("private-route", "private"), ingress("mixed-route", "private", "shared"),
		&corev1.PersistentVolumeClaim{ObjectMeta: meta("keep-data")}, &corev1.ConfigMap{ObjectMeta: meta("keep-config")}, &corev1.Secret{ObjectMeta: meta("keep-secret"), Data: map[string][]byte{"password": []byte("do-not-expose")}})
	// Fake clients do not implement Kubernetes dry-run; no object may be removed during review.
	client.PrependReactor("delete", "*", func(a ktesting.Action) (bool, runtime.Object, error) {
		if len(a.(ktesting.DeleteAction).GetDeleteOptions().DryRun) > 0 {
			return true, nil, nil
		}
		return false, nil, nil
	})
	s.clientset = client
	s.metadata = metadatafake.NewSimpleMetadataClient(metadatafake.NewTestScheme())
	if err := s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-new-api", BusinessGroup: "cyan", Owner: "owner", MinReplicas: 1, MaxReplicas: 5}); err != nil {
		t.Fatal(err)
	}
	return s, token, client
}
func managementJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func managementPlan(t *testing.T, s *Server, token string) applicationRemovalPlan {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{"reason":"停止旧应用"}`, 200)
	if strings.Contains(body, "do-not-expose") || strings.Contains(body, "containers") {
		t.Fatal("manifest or secret leaked")
	}
	var result struct{ Data applicationRemovalPlan }
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}
func removalRequest(p applicationRemovalPlan, id string) string {
	return managementJSON(map[string]any{"reason": p.Reason, "fingerprint": p.Fingerprint, "requestId": id, "confirmation": "test-b/cyan-new-api"})
}
func assertNoRemoval(t *testing.T, c *fake.Clientset) {
	t.Helper()
	for _, a := range c.Actions() {
		if a.GetVerb() == "delete" && len(a.(ktesting.DeleteAction).GetDeleteOptions().DryRun) == 0 {
			t.Fatal("unexpected resource deletion")
		}
	}
}

func TestApplicationRenamePersistsWithoutChangingIdentityOrAssociation(t *testing.T) {
	s, token, c := managementFixture(t)
	body := scopeCall(t, s.Router(), token, "GET", managementPath+"/identity", "", 200)
	var before struct{ Data applicationIdentity }
	json.Unmarshal([]byte(body), &before)
	scopeCall(t, s.Router(), token, "PUT", managementPath+"/identity", managementJSON(map[string]string{"displayName": "课程机构端", "revision": before.Data.Revision}), 200)
	entry := s.cat.Lookup("test-b", "deployment", "cyan-new-api")
	if entry.DisplayName != "课程机构端" || entry.Owner != "owner" || entry.BusinessGroup != "cyan" || entry.MaxReplicas != 5 || entry.Name != "cyan-new-api" {
		t.Fatalf("unexpected rename: %+v", entry)
	}
	scopeCall(t, s.Router(), token, "PUT", managementPath+"/identity", managementJSON(map[string]string{"displayName": "stale", "revision": before.Data.Revision}), 409)
	for _, a := range c.Actions() {
		if a.GetVerb() != "get" {
			t.Fatalf("rename wrote Kubernetes: %s", a.GetVerb())
		}
	}
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-a/applications/deployment/cyan-api/identity", "", 403)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/applications/deployment/gold-api/identity", "", 403)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "只读", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "PUT", managementPath+"/identity", `{}`, 403)
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{}`, 403)
}

func TestApplicationDeletionPreservesSharedResourcesDataAndHistory(t *testing.T) {
	s, token, c := managementFixture(t)
	s.jobs.Create(&jobstore.Job{ID: "original-create", Type: "application-create", Namespace: "test-b", Target: "deployment/cyan-new-api", Params: map[string]any{"business": "cyan"}})
	s.jobs.SetState("original-create", jobstore.StateFailedVerify, "old failure")
	p := managementPlan(t, s, token)
	want := map[string]string{"deployment/cyan-new-api": "delete", "service/private": "delete", "ingress/private-route": "delete", "service/shared": "retain", "ingress/mixed-route": "retain"}
	if len(p.Resources) != len(want) {
		t.Fatalf("bad plan: %+v", p.Resources)
	}
	for _, r := range p.Resources {
		if want[r.Kind+"/"+r.Name] != r.Action {
			t.Fatal("incorrect resource classification", r)
		}
	}
	assertNoRemoval(t, c)
	id := "application-delete-test-0001"
	body := removalRequest(p, id)
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", body, 200)
	waitApplicationWorker(t, s, id)
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StateSucceeded {
		t.Fatalf("delete did not finish: %+v", j)
	}
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", body, 200)
	count := 0
	for _, a := range c.Actions() {
		if a.GetVerb() == "delete" {
			opt := a.(ktesting.DeleteAction).GetDeleteOptions()
			if len(opt.DryRun) == 0 {
				count++
				if opt.Preconditions == nil || opt.Preconditions.UID == nil || opt.Preconditions.ResourceVersion == nil {
					t.Fatal("missing concurrency precondition")
				}
			}
		}
	}
	if count != 3 {
		t.Fatalf("duplicate or excessive deletion: %d", count)
	}
	ctx := context.Background()
	if _, e := c.CoreV1().Services("test-b").Get(ctx, "shared", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.NetworkingV1().Ingresses("test-b").Get(ctx, "mixed-route", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.CoreV1().PersistentVolumeClaims("test-b").Get(ctx, "keep-data", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.CoreV1().ConfigMaps("test-b").Get(ctx, "keep-config", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.CoreV1().Secrets("test-b").Get(ctx, "keep-secret", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if _, e := c.AppsV1().Deployments("test-b").Get(ctx, "gold-api", metav1.GetOptions{}); e != nil {
		t.Fatal(e)
	}
	if old, _ := s.jobs.Get("original-create"); old.State != jobstore.StateFailedVerify {
		t.Fatal("history lost")
	}
	rows := scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments", "", 200)
	if strings.Contains(rows, "cyan-new-api") {
		t.Fatal("deleted application resurrected from creation history")
	}
	s.jobs.Create(&jobstore.Job{ID: "new-create", Type: "application-create", Namespace: "test-b", Target: "deployment/cyan-new-api", Params: map[string]any{"business": "cyan"}})
	if !strings.Contains(scopeCall(t, s.Router(), token, "GET", "/clusters/test/application-deployments", "", 200), "new-create") {
		t.Fatal("new deployment incorrectly hidden")
	}
	info, e := os.Stat(filepath.Join(s.cfg.DataDir, "application-deletions", id, "resources.json"))
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private backup missing")
	}
}

func TestApplicationDeletionRejectsStalePlanAndBusyTarget(t *testing.T) {
	s, token, c := managementFixture(t)
	p := managementPlan(t, s, token)
	v, _ := c.CoreV1().Services("test-b").Get(context.Background(), "private", metav1.GetOptions{})
	v.Spec.Selector = map[string]string{"shared": "yes"}
	c.CoreV1().Services("test-b").Update(context.Background(), v, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, "application-stale-test-0001"), 409)
	assertNoRemoval(t, c)
	s.jobs.Create(&jobstore.Job{ID: "busy", Type: "application-config", Namespace: "test-b", Target: "deployment/cyan-new-api"})
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{"reason":"停止旧应用"}`, 409)
	assertNoRemoval(t, c)
}

func TestApplicationDeletionProtectsAutomaticPVCCollection(t *testing.T) {
	s, token, c := managementFixture(t)
	yes := true
	c.AppsV1().ReplicaSets("test-b").Create(context.Background(), &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "child", UID: "rs", OwnerReferences: []metav1.OwnerReference{{UID: "cyan-new-api-uid", Controller: &yes}}}}, metav1.CreateOptions{})
	c.CoreV1().Pods("test-b").Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "child", UID: "pod", OwnerReferences: []metav1.OwnerReference{{UID: "rs", Controller: &yes}}}}, metav1.CreateOptions{})
	v, _ := c.CoreV1().PersistentVolumeClaims("test-b").Get(context.Background(), "keep-data", metav1.GetOptions{})
	v.OwnerReferences = []metav1.OwnerReference{{UID: "pod"}}
	c.CoreV1().PersistentVolumeClaims("test-b").Update(context.Background(), v, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{"reason":"停止旧应用"}`, 409)
	assertNoRemoval(t, c)
}

func TestApplicationDeletionAdmissionRejectionDoesNotRemoveResources(t *testing.T) {
	s, token, c := managementFixture(t)
	c.PrependReactor("delete", "services", func(a ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "private", nil)
	})
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{"reason":"停止旧应用"}`, 409)
	assertNoRemoval(t, c)
}

func TestApplicationRemovalRejectsRecreatedResourceButAllowsStatusRefresh(t *testing.T) {
	s, token, c := managementFixture(t)
	p := managementPlan(t, s, token)
	var workload applicationRemovalResource
	for _, r := range p.Resources {
		if r.Kind == "deployment" {
			workload = r
		}
	}
	ctx := context.Background()
	d, _ := c.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	workload = removalResource("deployment", d, d.Spec, d.DeepCopy())
	d.UID = "replacement-uid"
	c.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	if err := s.removeApplicationResource(ctx, "test-b", workload, false); err == nil {
		t.Fatal("deleted replacement object")
	}
	assertNoRemoval(t, c)
	d.UID = workload.UID
	d.ResourceVersion = "2"
	d.Status.ReadyReplicas = 1
	c.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	if err := s.removeApplicationResource(ctx, "test-b", workload, false); err != nil {
		t.Fatal("status-only update prevented deletion", err)
	}
	last := c.Actions()[len(c.Actions())-1].(ktesting.DeleteAction)
	if *last.GetDeleteOptions().Preconditions.ResourceVersion != "2" {
		t.Fatal("stale version used for delete")
	}
}

func TestApplicationDeletionForDraftOnlyRemovesDirectoryRecord(t *testing.T) {
	s, token, c := managementFixture(t)
	c.Tracker().Delete(appsv1.SchemeGroupVersion.WithResource("deployments"), "test-b", "cyan-new-api")
	p := managementPlan(t, s, token)
	if p.Identity.Exists || len(p.Resources) != 0 {
		t.Fatal("draft inferred ownership of leftover resources")
	}
	id := "draft-delete-test-00001"
	scopeCall(t, s.Router(), token, "POST", managementPath+"/deletions", removalRequest(p, id), 200)
	waitApplicationWorker(t, s, id)
	j, _ := s.jobs.Get(id)
	if j.State != jobstore.StateSucceeded {
		t.Fatal(j)
	}
	assertNoRemoval(t, c)
	admin, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), admin, "GET", managementPath+"/identity", "", 404)
}

func TestApplicationDeletionProtectsConfigurationUsingMetadataOnly(t *testing.T) {
	for _, resource := range []string{"configmaps", "secrets"} {
		t.Run(resource, func(t *testing.T) {
			s, token, c := managementFixture(t)
			c.PrependReactor("list", resource, func(a ktesting.Action) (bool, runtime.Object, error) {
				t.Fatal("configuration contents must not be loaded for ownership checks")
				return true, nil, nil
			})
			s.metadata.(*metadatafake.FakeMetadataClient).PrependReactor("list", resource, func(a ktesting.Action) (bool, runtime.Object, error) {
				meta := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: "keep-owned", Namespace: "test-b", OwnerReferences: []metav1.OwnerReference{{UID: "cyan-new-api-uid"}}}}
				return true, &metav1.List{Items: []runtime.RawExtension{{Object: meta}}}, nil
			})
			scopeCall(t, s.Router(), token, "POST", managementPath+"/deletion-plans", `{"reason":"停止旧应用"}`, 409)
			assertNoRemoval(t, c)
		})
	}
}
