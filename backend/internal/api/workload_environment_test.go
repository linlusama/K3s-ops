package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/jobstore"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

const environmentPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/environment"

func environmentFixture(t *testing.T) (*Server, string, *fake.Clientset) {
	t.Helper()
	s, _, client := failedPodFixture(t)
	token, _, err := s.auth.Login("admin", "Test-password-123")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.DataDir = t.TempDir()
	s.environmentWriter = func(namespace string) (kubernetes.Interface, error) {
		if namespace != "test-b" {
			return nil, fmt.Errorf("unexpected writer namespace")
		}
		return client, nil
	}
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.ResourceVersion = "11"
	d.Generation = 3
	d.Labels = map[string]string{"app": "cyan-new-api"}
	if len(d.Spec.Template.Spec.Containers) == 0 {
		d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "app", Image: "registry.test/cyan/api:unchanged"}}
	}
	d.Spec.Template.Spec.Containers[0].Name = "app"
	d.Spec.Template.Spec.Containers[0].EnvFrom = []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared-endpoints"}}}, {Prefix: "SHARED_", SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "shared-secret"}}}}
	d.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "HOST", Value: "192.0.2.15"}, {Name: "PASSWORD", Value: "legacy-plain-secret"}, {Name: "CREDENTIAL_JSON", Value: `{"password":"json-secret"}`}, {Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}}}
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	client.CoreV1().ConfigMaps("test-b").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared-endpoints", ResourceVersion: "7"}, Data: map[string]string{"HOST": "shared-host", "URL": "http://shared.invalid", "ACCESS_TOKEN": "config-secret"}}, metav1.CreateOptions{})
	client.CoreV1().Secrets("test-b").Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "shared-secret", ResourceVersion: "8"}, Data: map[string][]byte{"KEY": []byte("shared-private-value")}}, metav1.CreateOptions{})
	client.PrependReactor("patch", "deployments", func(a ktesting.Action) (bool, runtime.Object, error) {
		request := a.(ktesting.PatchAction)
		current, err := client.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), a.GetNamespace(), request.GetName())
		if err != nil {
			return true, nil, err
		}
		before, _ := json.Marshal(current)
		patch, err := jsonpatch.DecodePatch(request.GetPatch())
		if err != nil {
			return true, nil, err
		}
		data, err := patch.Apply(before)
		if err != nil {
			return true, nil, err
		}
		var updated appsv1.Deployment
		if err = json.Unmarshal(data, &updated); err != nil {
			return true, nil, err
		}
		if len(a.(ktesting.PatchActionImpl).GetPatchOptions().DryRun) > 0 {
			return true, &updated, nil
		}
		updated.ResourceVersion = "12"
		updated.Generation = 4
		updated.Status.ObservedGeneration = 4
		updated.Status.Replicas, updated.Status.UpdatedReplicas, updated.Status.ReadyReplicas, updated.Status.AvailableReplicas = 1, 1, 1, 1
		err = client.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), &updated, a.GetNamespace())
		return true, &updated, err
	})
	client.PrependReactor("create", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
		create := a.(ktesting.CreateAction)
		if len(a.(ktesting.CreateActionImpl).GetCreateOptions().DryRun) > 0 {
			return true, create.GetObject().DeepCopyObject(), nil
		}
		return false, nil, nil
	})
	return s, token, client
}

func readEnvironment(t *testing.T, s *Server, token string) workloadEnvironment {
	t.Helper()
	var result struct{ Data workloadEnvironment }
	if err := json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", environmentPath, "", 200)), &result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}

func environmentRequest(state workloadEnvironment) environmentInput {
	return environmentInput{Revision: state.Revision, Action: "save-restart", Changes: []environmentChange{{Container: "app", Name: "HOST", Source: "value", Value: "new-host"}}, Reason: "更新测试配置", RequestID: "environment-test-12345"}
}
func environmentJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestEnvironmentReadResolvesPrecedenceAndNeverReturnsSecretValues(t *testing.T) {
	s, token, _ := environmentFixture(t)
	text := scopeCall(t, s.Router(), token, "GET", environmentPath, "", 200)
	for _, secret := range []string{"legacy-plain-secret", "json-secret", "shared-private-value", "config-secret"} {
		if strings.Contains(text, secret) {
			t.Fatal("secret leaked", text)
		}
	}
	state := readEnvironment(t, s, token)
	if !state.Editable || state.Managed || state.Revision == "" {
		t.Fatal(state)
	}
	rows := map[string]environmentVariable{}
	for _, r := range state.Containers[0].Variables {
		rows[r.Name] = r
	}
	if rows["HOST"].Value != "192.0.2.15" || rows["HOST"].Inherited || !rows["URL"].Inherited || !rows["SHARED_KEY"].Masked || !rows["POD_NAME"].Generated {
		t.Fatal(rows)
	}
}

func TestEnvironmentPlanRejectsStaleSharedResourceAndUnsafeChangesWithoutWrites(t *testing.T) {
	for _, mode := range []string{"stale", "duplicate", "field", "missing-key", "service-token", "plain-secret", "empty-secret", "delete-inherited", "bad-container", "delete-generated-env", "frozen", "paused", "shared-version"} {
		t.Run(mode, func(t *testing.T) {
			s, token, client := environmentFixture(t)
			state := readEnvironment(t, s, token)
			req := environmentRequest(state)
			status := 400
			switch mode {
			case "stale":
				req.Revision = "stale"
				status = 409
			case "duplicate":
				req.Changes = append(req.Changes, req.Changes[0])
			case "field":
				req.Changes[0].Source = "field"
			case "missing-key":
				req.Changes[0].Source = "configmap"
				req.Changes[0].Resource = "shared-endpoints"
				req.Changes[0].Key = "missing"
				status = 409
			case "service-token":
				client.CoreV1().Secrets("test-b").Create(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sa-token"}, Type: corev1.SecretTypeServiceAccountToken, Data: map[string][]byte{"token": []byte("cluster-secret")}}, metav1.CreateOptions{})
				req.Changes[0].Source = "secret"
				req.Changes[0].Resource = "sa-token"
				req.Changes[0].Key = "token"
				status = 409
			case "plain-secret":
				req.Changes[0].Name = "DB_PASSWORD"
			case "empty-secret":
				req.Changes[0].Source = "sensitive"
				req.Changes[0].Value = ""
			case "delete-inherited":
				req.Changes[0].Name = "URL"
				req.Changes[0].Delete = true
			case "bad-container":
				req.Changes[0].Container = "other"
			case "delete-generated-env":
				req.Changes[0].Name = "POD_NAME"
				req.Changes[0].Delete = true
				status = 409
			case "frozen":
				s.reg.SetState("test", "frozen")
				status = 403
			case "paused":
				d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
				d.Spec.Paused = true
				client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
				status = 403
			case "shared-version":
				cm, _ := client.CoreV1().ConfigMaps("test-b").Get(context.Background(), "shared-endpoints", metav1.GetOptions{})
				cm.ResourceVersion = "99"
				client.CoreV1().ConfigMaps("test-b").Update(context.Background(), cm, metav1.UpdateOptions{})
				status = 409
			}
			client.ClearActions()
			scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), status)
			for _, a := range client.Actions() {
				if a.GetVerb() != "get" && a.GetVerb() != "list" {
					t.Fatal("preview mutated cluster", a)
				}
			}
		})
	}
}

func TestEnvironmentSaveAndRestartIsIdempotentScopedAndKeepsSharedValues(t *testing.T) {
	s, token, client := environmentFixture(t)
	state := readEnvironment(t, s, token)
	req := environmentRequest(state)
	req.Changes = append(req.Changes,
		environmentChange{Container: "app", Name: "NEW_PASSWORD", Source: "sensitive", Value: "new-private-value"},
		environmentChange{Container: "app", Name: "POD_NAME", Source: "value", Value: "fixed-pod-alias"},
	)
	var preview struct{ Data environmentPlan }
	text := scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), 200)
	if strings.Contains(text, "new-private-value") || strings.Contains(text, "legacy-plain-secret") {
		t.Fatal("secret exposed by preview")
	}
	json.Unmarshal([]byte(text), &preview)
	req.Fingerprint = preview.Data.Fingerprint
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes", environmentJSON(req), 200)
	deadline := time.Now().Add(4 * time.Second)
	var task *jobstore.Job
	for time.Now().Before(deadline) {
		task, _ = s.jobs.Get(req.RequestID)
		if task != nil && task.State.Terminal() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if task == nil || task.State != jobstore.StateSucceeded {
		t.Fatal("environment update not completed", task)
	}
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-changes", environmentJSON(req), 200)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	if d.Spec.Template.Spec.Containers[0].Image != state.Containers[0].Image || *d.Spec.Replicas != 1 || len(d.Spec.Template.Spec.Containers[0].EnvFrom) != 2 {
		t.Fatal("unrelated runtime fields changed")
	}
	rows := map[string]corev1.EnvVar{}
	for _, v := range d.Spec.Template.Spec.Containers[0].Env {
		rows[v.Name] = v
	}
	if rows["HOST"].Value != "new-host" || rows["NEW_PASSWORD"].ValueFrom == nil || rows["NEW_PASSWORD"].Value != "" {
		t.Fatal(rows)
	}
	if rows["POD_NAME"].Value != "fixed-pod-alias" || rows["POD_NAME"].ValueFrom != nil {
		t.Fatal("runtime field was not overridden")
	}
	secret, _ := client.CoreV1().Secrets("test-b").Get(context.Background(), rows["NEW_PASSWORD"].ValueFrom.SecretKeyRef.Name, metav1.GetOptions{})
	if string(secret.Data[rows["NEW_PASSWORD"].ValueFrom.SecretKeyRef.Key]) != "new-private-value" || len(secret.OwnerReferences) != 1 || secret.OwnerReferences[0].UID != d.UID {
		t.Fatal("secret is not workload owned")
	}
	cm, _ := client.CoreV1().ConfigMaps("test-b").Get(context.Background(), "shared-endpoints", metav1.GetOptions{})
	if cm.Data["HOST"] != "shared-host" {
		t.Fatal("shared config was rewritten")
	}
	publicTask := environmentJSON(task)
	if strings.Contains(publicTask, "new-private-value") || strings.Contains(publicTask, "legacy-plain-secret") {
		t.Fatal("secret exposed in task history")
	}
	backup, err := os.Stat(filepath.Join(s.cfg.DataDir, "application-environment-backups", req.RequestID+".json"))
	if err != nil || backup.Mode().Perm() != 0600 {
		t.Fatal("backup not private", err)
	}
	if len(s.jobs.List(100)) != 1 {
		t.Fatal("repeated submission created duplicate jobs")
	}
}

func TestEnvironmentRequiresCapabilitiesScopeAndAutomatedStatefulUpdates(t *testing.T) {
	s, _, client := environmentFixture(t)
	token, _, _ := s.auth.Login("limited", "Test-password-123")
	limited := auth.RoleDefinition{ID: "limited", Name: "read only", Permissions: []string{"page.applications", "config.read"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}
	if err := s.auth.PutRole(limited, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", `{}`, 403)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-a/workloads/deployment/cyan-new-api/environment", "", 403)
	scopeCall(t, s.Router(), token, "GET", "/namespaces/test-b/workloads/deployment/gold-api/environment", "", 403)
	admin, _, _ := s.auth.Login("admin", "Test-password-123")
	one := int32(1)
	for _, mode := range []string{"OnDelete", "partition"} {
		d := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "cyan-" + strings.ToLower(mode), Namespace: "test-b", UID: "stateful-uid"}, Spec: appsv1.StatefulSetSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "same"}}}}}}
		if mode == "OnDelete" {
			d.Spec.UpdateStrategy.Type = appsv1.OnDeleteStatefulSetStrategyType
		} else {
			d.Spec.UpdateStrategy.Type = appsv1.RollingUpdateStatefulSetStrategyType
			d.Spec.UpdateStrategy.RollingUpdate = &appsv1.RollingUpdateStatefulSetStrategy{Partition: &one}
		}
		client.AppsV1().StatefulSets("test-b").Create(context.Background(), d, metav1.CreateOptions{})
		var out struct{ Data workloadEnvironment }
		json.Unmarshal([]byte(scopeCall(t, s.Router(), admin, "GET", "/namespaces/test-b/workloads/statefulset/"+d.Name+"/environment", "", 200)), &out)
		if out.Data.Editable {
			t.Fatal("maintenance-only StatefulSet was editable")
		}
	}
	role := auth.RoleDefinition{ID: "limited", Name: "read only", Permissions: []string{"page.applications", "config.read"}, Scope: &auth.DataScope{Namespaces: []string{"test-b"}, Businesses: []string{"cyan"}}}
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	var out struct{ Data workloadEnvironment }
	json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", environmentPath, "", 200)), &out)
	if out.Data.Editable {
		t.Fatal("read-only role could edit")
	}
	role.Permissions = append(role.Permissions, "applications.configure", "jenkins.read", "jenkins.trigger", "pods.restart")
	if err := s.auth.PutRole(role, false); err != nil {
		t.Fatal(err)
	}
	state := readEnvironment(t, s, token)
	if !state.Editable {
		t.Fatal("scoped configuration role could not edit its own service")
	}
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(environmentRequest(state)), 200)
}

func TestEnvironmentWriterNeverFallsBackToObserverOrAnotherNamespace(t *testing.T) {
	s, _, _ := environmentFixture(t)
	s.environmentWriter = nil
	t.Setenv("K3SOPS_ENVIRONMENT_WRITERS", "")
	if _, err := s.environmentWriteClient("test-b"); err == nil {
		t.Fatal("observer was silently reused for writes")
	}
	file := filepath.Join(t.TempDir(), "writer.yaml")
	contents := `apiVersion: v1
kind: Config
clusters:
- name: cluster
  cluster:
    server: https://example.invalid:6443
contexts:
- name: writer
  context:
    cluster: cluster
    user: writer
    namespace: dev
current-context: writer
users:
- name: writer
  user:
    token: fixture-not-a-real-token
`
	if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("K3SOPS_ENVIRONMENT_WRITERS", environmentJSON(map[string]string{"test-b": file, "dev": file}))
	if _, err := s.environmentWriteClient("test-b"); err == nil {
		t.Fatal("foreign namespace writer was accepted")
	}
	if _, err := s.environmentWriteClient("dev"); err != nil {
		t.Fatal(err)
	}
	os.Chmod(file, 0644)
	if _, err := s.environmentWriteClient("dev"); err == nil {
		t.Fatal("publicly readable writer credentials were accepted")
	}
}

func TestEnvironmentRevisionIgnoresHealthUpdatesButRejectsConfigurationChanges(t *testing.T) {
	s, token, client := environmentFixture(t)
	before := readEnvironment(t, s, token)
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.ResourceVersion = "39"
	d.Status.ReadyReplicas = 1
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue}}
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	after := readEnvironment(t, s, token)
	if before.Revision != after.Revision {
		t.Fatal("health-only update invalidated environment revision")
	}
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(environmentRequest(before)), 200)
	d.Spec.Template.Spec.Containers[0].Image = "registry.test/cyan/api:newer"
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(environmentRequest(before)), 409)
}

func TestEnvironmentScopedRevisionKeepsEditorUsableAcrossUnrelatedChanges(t *testing.T) {
	s, token, client := environmentFixture(t)
	before := readEnvironment(t, s, token)
	if before.EnvironmentRevision == "" {
		t.Fatal("environment revision missing from state")
	}
	req := environmentRequest(before)
	req.EnvironmentRevision = before.EnvironmentRevision
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Generation = 12
	d.ResourceVersion = "77"
	d.Annotations = map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}", "k3s-ops.io/runtime-settings": "changed"}
	d.Spec.Template.Spec.Containers[0].Image = "registry.test/cyan/api:published-after-page-load"
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	// Unrelated spec, annotation, generation and resourceVersion churn must not
	// lock the editor out when the environment itself is unchanged.
	w := scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), 200)
	if !strings.Contains(w, "new-host") {
		t.Fatal("plan should stage the edit against the fresh environment")
	}
	// A real environment change (shared ConfigMap content) must still block.
	cm, _ := client.CoreV1().ConfigMaps("test-b").Get(ctx, "shared-endpoints", metav1.GetOptions{})
	cm.Data["HOST"] = "192.0.2.99"
	cm.ResourceVersion = "5"
	client.CoreV1().ConfigMaps("test-b").Update(ctx, cm, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), 409)
}

func TestEnvironmentScopedRevisionStillBlocksEnvironmentEdits(t *testing.T) {
	s, token, client := environmentFixture(t)
	before := readEnvironment(t, s, token)
	req := environmentRequest(before)
	req.EnvironmentRevision = before.EnvironmentRevision
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Containers[0].Env = append(d.Spec.Template.Spec.Containers[0].Env, corev1.EnvVar{Name: "EXTRA", Value: "injected"})
	client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "POST", environmentPath+"-plans", environmentJSON(req), 409)
}

func TestEnvironmentEditAlsoRefreshesOptedInConfigurationRenderer(t *testing.T) {
	s, token, client := environmentFixture(t)
	ctx := context.Background()
	d, err := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d.Spec.Template.Annotations = map[string]string{"k3s-ops.io/environment-init-mirrors": `{"render":"app"}`}
	d.Spec.Template.Spec.InitContainers = []corev1.Container{{Name: "render", Image: "renderer:unchanged", Env: []corev1.EnvVar{{Name: "HOST", Value: "stale"}}}, {Name: "agent", Env: []corev1.EnvVar{{Name: "KEEP", Value: "same"}}}}
	if _, err = client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	state := readEnvironment(t, s, token)
	req := environmentRequest(state)
	plan, code, err := s.planWorkloadEnvironment(ctx, "admin", "test-b", "deployment", "cyan-new-api", req)
	if err != nil || code != 200 {
		t.Fatalf("planning failed: %d %v", code, err)
	}
	main, _ := json.Marshal(plan.template.Spec.Containers[0].Env)
	initializer, _ := json.Marshal(plan.template.Spec.InitContainers[0].Env)
	if string(main) != string(initializer) || plan.template.Spec.InitContainers[0].Image != "renderer:unchanged" || plan.template.Spec.InitContainers[1].Env[0].Value != "same" {
		t.Fatal("saved environment and generated configuration would disagree")
	}
}
