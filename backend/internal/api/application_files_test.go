package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"k3s-ops/backend/internal/appdeploy"
	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/catalog"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

const applicationFilesPath = "/namespaces/test-b/workloads/deployment/cyan-new-api/files"

func filesFixture(t *testing.T) (*Server, string, *fake.Clientset) {
	t.Helper()
	s, token, client := environmentFixture(t)
	ctx := context.Background()
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Annotations = map[string]string{"kubectl.kubernetes.io/last-applied-configuration": `{"password":"last-apply-private"}`, "k3s-ops.io/environment-overrides": `{"private":"override-private"}`}
	d.Spec.Template.Spec.Containers[0].Args = []string{"--password", "command-private"}
	d.Spec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "files", MountPath: "/etc/app/application.yml", SubPath: "application.yml"}}
	d.Spec.Template.Spec.Volumes = []corev1.Volume{{Name: "files", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-settings"}}}}}
	_, _ = client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	_, _ = client.CoreV1().ConfigMaps("test-b").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app-settings", Namespace: "test-b"}, Data: map[string]string{"application.yml": "# runtime settings\nserver:\n  port: 8080\nspring:\n  datasource:\n    password: |\n      multiline-private\n      second-line-private\n", "unused.yml": "other: true"}}, metav1.CreateOptions{})
	_, _ = client.CoreV1().ConfigMaps("test-b").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: "test-b"}, Data: map[string]string{"private.yml": "unrelated-private"}}, metav1.CreateOptions{})
	return s, token, client
}

func filesIndex(t *testing.T, s *Server, token, source string) applicationFileIndex {
	t.Helper()
	var response struct{ Data applicationFileIndex }
	if err := json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"?source="+source, "", 200)), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}
func filesContent(t *testing.T, s *Server, token, source, id string) applicationFileContent {
	t.Helper()
	var response struct{ Data applicationFileContent }
	if err := json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"/"+id+"?source="+source, "", 200)), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestApplicationFilesFollowMountsAndNeverReturnSecretValues(t *testing.T) {
	s, token, client := filesFixture(t)
	client.ClearActions()
	index := filesIndex(t, s, token, "config")
	if len(index.Files) == 0 || index.UID == "" {
		t.Fatal("empty inventory")
	}
	seen := map[string]bool{}
	for _, file := range index.Files {
		if file.Resource == "unrelated" || file.Key == "unused.yml" {
			t.Fatal("unmounted/unrelated file exposed", file)
		}
		body := filesContent(t, s, token, "config", file.ID)
		for _, secret := range []string{"shared-private-value", "config-secret", "multiline-private", "second-line-private", base64.StdEncoding.EncodeToString([]byte("shared-private-value"))} {
			if strings.Contains(body.Content, secret) {
				t.Fatal("secret leaked", file.Name)
			}
		}
		if file.Name == "application.yml" {
			seen["mount"] = true
			if !strings.Contains(strings.Join(file.Usages, " "), "/etc/app/application.yml") || !strings.Contains(body.Content, "8080") || !strings.Contains(body.Content, "# runtime settings") || !body.Redacted {
				t.Fatal("mount context or safe contents lost", body)
			}
		}
		if file.Kind == "Secret" {
			seen["secret"] = true
			if !body.Redacted || !strings.Contains(body.Notice, "始终隐藏") {
				t.Fatal(body)
			}
		}
	}
	if !seen["mount"] || !seen["secret"] {
		t.Fatal(seen)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() != "get" && action.GetVerb() != "list" {
			t.Fatal("viewer mutated cluster", action)
		}
	}
}

func TestApplicationFilesRuntimeOwnershipAndSanitization(t *testing.T) {
	s, token, client := filesFixture(t)
	ctx := context.Background()
	yes := true
	_, _ = client.CoreV1().Services("test-b").Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "missing-empty-label", Namespace: "test-b"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"nonexistent-label": ""}}}, metav1.CreateOptions{})
	_, _ = client.CoreV1().Pods("test-b").Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "same-label-other-owner", Namespace: "test-b", Labels: map[string]string{"app": "cyan-new-api"}, OwnerReferences: []metav1.OwnerReference{{UID: "foreign-uid", Controller: &yes}}}}, metav1.CreateOptions{})
	index := filesIndex(t, s, token, "runtime")
	seen := map[string]bool{}
	for _, file := range index.Files {
		if file.Resource == "same-label-other-owner" || file.Resource == "gold-api" || file.Resource == "missing-empty-label" {
			t.Fatal("unowned resource exposed")
		}
		seen[file.Kind] = true
		body := filesContent(t, s, token, "runtime", file.ID)
		for _, secret := range []string{"legacy-plain-secret", "json-secret", "command-private", "last-apply-private", "override-private", "managedFields:", "status:"} {
			if strings.Contains(body.Content, secret) {
				t.Fatal("unsafe runtime YAML", secret)
			}
		}
		if file.Kind == "Deployment" && (!strings.Contains(body.Content, "apiVersion: apps/v1") || !strings.Contains(body.Content, "kind: Deployment") || !strings.Contains(body.Content, "[REDACTED]")) {
			t.Fatal("invalid deployment YAML")
		}
	}
	if !seen["Deployment"] || !seen["Pod"] || !seen["Service"] || !seen["Ingress"] {
		t.Fatal("missing related resources", seen)
	}
	oldID := index.Files[0].ID
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.UID = types.UID("rebuilt-app-uid")
	_, _ = client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"/"+oldID+"?source=runtime", "", 409)
}

func TestApplicationFilesEnforceActionScopeAndSecretPermission(t *testing.T) {
	s, _, client := filesFixture(t)
	for _, test := range []struct {
		id          string
		permissions []string
		scope       *auth.DataScope
		status      int
	}{
		{"viewer", []string{"page.applications", "config.read"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}, 200},
		{"wrong-business", []string{"page.applications", "config.read"}, &auth.DataScope{Businesses: []string{"gold"}, Namespaces: []string{"test-b"}}, 403},
		{"wrong-namespace", []string{"page.applications", "config.read"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}, 403},
		{"no-config", []string{"page.applications"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}, 403},
	} {
		t.Run(test.id, func(t *testing.T) {
			if err := s.auth.PutRole(auth.RoleDefinition{ID: auth.Role("file-" + test.id), Name: test.id, Permissions: test.permissions, Scope: test.scope}, true); err != nil {
				t.Fatal(err)
			}
			if err := s.auth.PutUser("admin", auth.User{Username: "file-" + test.id, Role: auth.Role("file-" + test.id)}, "Test-password-123", true); err != nil {
				t.Fatal(err)
			}
			token, _, _ := s.auth.Login("file-"+test.id, "Test-password-123")
			client.ClearActions()
			scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"?source=config", "", test.status)
			if test.status == 200 {
				for _, f := range filesIndex(t, s, token, "config").Files {
					if f.Kind == "Secret" {
						if f.Available {
							t.Fatal("Secret read widened")
						}
						scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"/"+f.ID+"?source=config", "", 403)
					}
				}
				for _, a := range client.Actions() {
					if a.GetResource().Resource == "secrets" {
						t.Fatal("Secret API read without permission")
					}
				}
			} else if len(client.Actions()) != 0 {
				t.Fatal("read forbidden app before authorization")
			}
		})
	}
}

func TestApplicationFilesStatefulSetAndInvalidTargets(t *testing.T) {
	s, token, client := filesFixture(t)
	ctx := context.Background()
	_, _ = client.AppsV1().StatefulSets("test-b").Create(ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "cyan-stateful", Namespace: "test-b", UID: "stateful-files-uid"}, Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cyan-stateful"}}}}}, metav1.CreateOptions{})
	var response struct{ Data applicationFileIndex }
	p := "/namespaces/test-b/workloads/statefulset/cyan-stateful/files"
	_ = json.Unmarshal([]byte(scopeCall(t, s.Router(), token, "GET", p+"?source=runtime", "", 200)), &response)
	if len(response.Data.Files) != 1 || response.Data.Files[0].Kind != "StatefulSet" {
		t.Fatal(response)
	}
	scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"?source=unknown", "", 400)
	scopeCall(t, s.Router(), token, "GET", strings.ReplaceAll(applicationFilesPath, "deployment", "pod"), "", 400)
	scopeCall(t, s.Router(), token, "GET", strings.ReplaceAll(applicationFilesPath, "cyan-new-api", "missing"), "", 404)
	if index := filesIndex(t, s, token, "template"); len(index.Files) != 0 || len(index.Warnings) == 0 {
		t.Fatal("unlinked application should not invent a template")
	}
}

func TestApplicationFileTextRedactsStructuredAndInlineCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		private   []string
	}{
		{"application.yaml", "safe: 8080\npassword: >\n  first-private\n  second-private\n---\nlist:\n - name: DB_PASSWORD\n   value: env-private\n", []string{"first-private", "second-private", "env-private"}},
		{"settings.json", `{"host":"safe","password":"json-private","url":"mysql://user:url-private@host/db"}`, []string{"json-private", "url-private"}},
		{"oauth.json", `{"accessToken":"camel-token-private","secretAccessKey":"camel-key-private","DB_PASS":"short-pass-private","secretName":"public-reference"}`, []string{"camel-token-private", "camel-key-private", "short-pass-private"}},
		{"app.properties", "port=8080\ndb.password=properties-private with spaces \\\n  continuation-private\n", []string{"properties-private", "with spaces", "continuation-private"}},
		{"application.xml", `<beans><property name="db.password" value="xml-private"/><password>text-private</password><port>8080</port></beans>`, []string{"xml-private", "text-private"}},
		{"private.key", "-----BEGIN PRIVATE KEY-----\nkey-private\n-----END PRIVATE KEY-----", []string{"key-private"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			safe, redacted := applicationFileText(tc.name, tc.raw)
			if !redacted {
				t.Fatal("redaction not marked")
			}
			for _, value := range tc.private {
				if strings.Contains(safe, value) {
					t.Fatal("credential exposed", value, safe)
				}
			}
		})
	}
	text, truncated := applicationFileTruncate(strings.Repeat("中", applicationFileLimit))
	if !truncated || len(text) > applicationFileLimit+100 {
		t.Fatal("file limit not enforced")
	}
}

func TestApplicationFilesShowStoredTemplateWithoutPublishing(t *testing.T) {
	s, token, upstream, _ := publishConfigurationFixture(t, true)
	token, _, _ = s.auth.Login("admin", "Test-password-123")
	index := filesIndex(t, s, token, "template")
	if len(index.Files) != 1 {
		t.Fatal("managed template missing", index.Warnings)
	}
	content := filesContent(t, s, token, "template", index.Files[0].ID)
	if !strings.Contains(content.Content, "kind: Deployment") || !strings.Contains(content.Notice, "执行时渲染") {
		t.Fatal("template source unclear", content.Notice)
	}
	for _, private := range []string{"<flow-definition", "workload.b64", "private-git-credential", "/kube/config"} {
		if strings.Contains(content.Content, private) {
			t.Fatal("pipeline internals leaked", private)
		}
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if upstream.posts != 0 || upstream.builds != 0 {
		t.Fatal("viewing triggered a publish")
	}
}

func TestApplicationFilesNacosUsesOnlyBoundBusinessProfileWithoutProvisioning(t *testing.T) {
	s, _, upstream := deploymentNacosFixture(t)
	if err := s.cat.Upsert(catalog.Entry{Namespace: "test-b", Kind: "deployment", Name: "cyan-new-api", BusinessGroup: "cyan"}); err != nil {
		t.Fatal(err)
	}
	token, _, _ := s.auth.Login("admin", "Test-password-123")
	profile := applicationNacosProfiles()["test-b-cyan"]
	plan := &appdeploy.NacosPlan{Binding: *boundNacosSpec().Nacos, Target: appdeploy.NacosTarget{Instance: profile.Instance, Tenant: profile.Tenant, Group: profile.Group, Secret: profile.Secret}}
	raw, _ := json.Marshal(plan)
	client := s.clientset
	_, err := client.AppsV1().Deployments("test-b").Create(context.Background(), &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "cyan-new-api", Namespace: "test-b", UID: "nacos-file-app"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"k3s-ops.io/nacos": string(raw)}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "registry/cyan/app:test"}}}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	upstream.mu.Lock()
	upstream.content = "server:\n  port: 8080\npassword: nacos-private-value\n"
	upstream.mu.Unlock()
	index := filesIndex(t, s, token, "config")
	if len(index.Files) != 1 || index.Files[0].Kind != "Nacos" {
		t.Fatal(index)
	}
	content := filesContent(t, s, token, "config", index.Files[0].ID)
	if strings.Contains(content.Content, "nacos-private-value") || !strings.Contains(content.Content, "8080") || !content.Redacted {
		t.Fatal(content)
	}
	plan.Binding.Configs[0].Group = "FOREIGN_GROUP"
	raw, _ = json.Marshal(plan)
	d, _ := client.AppsV1().Deployments("test-b").Get(context.Background(), "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Annotations["k3s-ops.io/nacos"] = string(raw)
	client.AppsV1().Deployments("test-b").Update(context.Background(), d, metav1.UpdateOptions{})
	index = filesIndex(t, s, token, "config")
	if index.Files[0].Available {
		t.Fatal("foreign Nacos group exposed")
	}
	scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"/"+index.Files[0].ID+"?source=config", "", 403)
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if len(upstream.permissions) != 0 {
		t.Fatal("read-only file access provisioned Nacos permissions")
	}
}
