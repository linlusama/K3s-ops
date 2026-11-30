package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"k3s-ops/backend/internal/audit"
	"k3s-ops/backend/internal/auth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func revealFixture(t *testing.T) (*Server, string) {
	t.Helper()
	s, token, client := filesFixture(t)
	log, err := audit.Open(filepath.Join(t.TempDir(), "audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	s.audit = log
	t.Cleanup(func() { log.Close() })
	ctx := context.Background()
	// volume items → 文件列表里出现单键文件 Secret/shared-secret/KEY；envFrom 的整体引用保持为键名清单。
	d, _ := client.AppsV1().Deployments("test-b").Get(ctx, "cyan-new-api", metav1.GetOptions{})
	d.Spec.Template.Spec.Volumes = append(d.Spec.Template.Spec.Volumes, corev1.Volume{Name: "token", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "shared-secret", Items: []corev1.KeyToPath{{Key: "KEY", Path: "token"}}}}})
	d.Spec.Template.Spec.Containers[0].VolumeMounts = append(d.Spec.Template.Spec.Containers[0].VolumeMounts, corev1.VolumeMount{Name: "token", MountPath: "/etc/app/token", SubPath: "token"})
	_, _ = client.AppsV1().Deployments("test-b").Update(ctx, d, metav1.UpdateOptions{})
	_, _ = client.CoreV1().Secrets("test-b").Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "binary-secret", Namespace: "test-b"}, Data: map[string][]byte{"blob": {0x00, 0xff, 0xfe}}}, metav1.CreateOptions{})
	return s, token
}

func revealUser(t *testing.T, s *Server, id string, permissions []string, scope *auth.DataScope) string {
	t.Helper()
	if err := s.auth.PutRole(auth.RoleDefinition{ID: auth.Role("reveal-" + id), Name: "reveal " + id, Permissions: permissions, Scope: scope}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.auth.PutUser("admin", auth.User{Username: "reveal-" + id, Role: auth.Role("reveal-" + id)}, "Test-password-123", true); err != nil {
		t.Fatal(err)
	}
	token, _, _ := s.auth.Login("reveal-"+id, "Test-password-123")
	return token
}

func findFile(t *testing.T, s *Server, token, source, kind, resource, key string) applicationFile {
	t.Helper()
	var seen []string
	for _, f := range filesIndex(t, s, token, source).Files {
		if f.Kind == kind && f.Resource == resource && f.Key == key {
			return f
		}
		seen = append(seen, f.Kind+"/"+f.Resource+"/"+f.Key)
	}
	t.Fatalf("file %s/%s/%q not found; have %s", kind, resource, key, strings.Join(seen, ", "))
	return applicationFile{}
}

func revealCall(t *testing.T, s *Server, token, path string, want int) secretReveal {
	t.Helper()
	body := scopeCall(t, s.Router(), token, "POST", path, `{"purpose":"copy"}`, want)
	if want != 200 {
		return secretReveal{}
	}
	var out struct{ Data secretReveal }
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out.Data
}

func TestSecretRevealApplicationFilesPlaintextWhilePreviewStaysHidden(t *testing.T) {
	s, admin := revealFixture(t)
	key := findFile(t, s, admin, "config", "Secret", "shared-secret", "KEY")
	if out := revealCall(t, s, admin, applicationFilesPath+"/"+key.ID+"/reveal?source=config", 200); out.Value != "shared-private-value" || out.Encoding != "utf-8" || out.Key != "KEY" || out.Kind != "Secret" {
		t.Fatal(out)
	}
	if preview := filesContent(t, s, admin, "config", key.ID); !preview.Redacted || preview.Content != "[REDACTED]\n" || !strings.Contains(preview.Notice, "始终隐藏") {
		t.Fatal("preview leaked or lost notice", preview)
	}
	// envFrom 的整体 Secret 只给键名清单，不提供“一键导出全部明文”。
	whole := findFile(t, s, admin, "config", "Secret", "shared-secret", "")
	revealCall(t, s, admin, applicationFilesPath+"/"+whole.ID+"/reveal?source=config", 400)
	if preview := filesContent(t, s, admin, "config", whole.ID); !preview.Redacted || strings.Contains(preview.Content, "shared-private-value") {
		t.Fatal(preview)
	}
	// ConfigMap 单键（卷挂载的文件键）与整体清单。
	cmWhole := findFile(t, s, admin, "config", "ConfigMap", "shared-endpoints", "")
	if out := revealCall(t, s, admin, applicationFilesPath+"/"+cmWhole.ID+"/reveal?source=config", 200); !strings.Contains(out.Value, "ACCESS_TOKEN: config-secret") || !strings.Contains(out.Value, "kind: ConfigMap") {
		t.Fatal(out)
	}
	mounted := findFile(t, s, admin, "config", "ConfigMap", "app-settings", "application.yml")
	if out := revealCall(t, s, admin, applicationFilesPath+"/"+mounted.ID+"/reveal?source=config", 200); !strings.Contains(out.Value, "multiline-private") {
		t.Fatal(out)
	}
	if preview := filesContent(t, s, admin, "config", mounted.ID); !preview.Redacted || strings.Contains(preview.Content, "multiline-private") || !strings.Contains(preview.Notice, "按权限获取明文") {
		t.Fatal(preview)
	}
	// 集群资源清单不开放明文。
	deployment := findFile(t, s, admin, "runtime", "Deployment", "cyan-new-api", "")
	revealCall(t, s, admin, applicationFilesPath+"/"+deployment.ID+"/reveal?source=runtime", 409)
	if preview := filesContent(t, s, admin, "runtime", deployment.ID); !preview.Redacted || strings.Contains(preview.Content, "legacy-plain-secret") || !strings.Contains(preview.Notice, "脱敏内容") {
		t.Fatal(preview)
	}
	scopeCall(t, s.Router(), admin, "POST", applicationFilesPath+"/deadbeef/reveal?source=config", "", 409)

	// 审计：记录动作与“哪个键”，从不记录值。
	p, err := s.audit.Search(audit.Filter{Event: "operation"})
	if err != nil {
		t.Fatal(err)
	}
	reveals := 0
	for _, e := range p.Entries {
		if e.Action != "secret.reveal" {
			continue
		}
		reveals++
		if e.Actor != "admin" || e.Namespace != "test-b" {
			t.Fatal(e)
		}
		// 成功的取值必须写明“哪个键 / 值不记录”；被拒绝的请求（如不开放的清单类型）按通用失败摘要记录。
		if e.Result == "ok" && (!strings.Contains(e.Summary, "值不记录") || !strings.Contains(e.Summary, "明文")) {
			t.Fatal(e)
		}
	}
	if reveals < 5 {
		t.Fatal("reveal operations not audited", reveals)
	}
	encoded, _ := json.Marshal(p)
	for _, secret := range []string{"shared-private-value", "config-secret", "multiline-private", "legacy-plain-secret"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal("plaintext value in audit log")
		}
	}
}

func TestSecretRevealRequiresPermissionAndHonoursScope(t *testing.T) {
	s, admin := revealFixture(t)
	key := findFile(t, s, admin, "config", "Secret", "shared-secret", "KEY")
	for _, test := range []struct {
		id          string
		permissions []string
		scope       *auth.DataScope
		status      int
	}{
		{"reader-without-reveal", []string{"page.applications", "page.config", "config.read", "secrets.read"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}, 403},
		{"reveal-wrong-business", []string{"page.applications", "page.config", "config.read", "secrets.read", "secrets.reveal"}, &auth.DataScope{Businesses: []string{"gold"}, Namespaces: []string{"test-b"}}, 403},
		{"reveal-wrong-namespace", []string{"page.applications", "page.config", "config.read", "secrets.read", "secrets.reveal"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"dev"}}, 403},
		{"reveal-allowed", []string{"page.applications", "page.config", "config.read", "secrets.read", "secrets.reveal"}, &auth.DataScope{AllBusinesses: true, Namespaces: []string{"test-b"}}, 200},
	} {
		t.Run(test.id, func(t *testing.T) {
			token := revealUser(t, s, test.id, test.permissions, test.scope)
			revealCall(t, s, token, applicationFilesPath+"/"+key.ID+"/reveal?source=config", test.status)
			revealCall(t, s, token, "/namespaces/test-b/secrets/shared-secret/keys/KEY/reveal", test.status)
			// 没有 secrets.reveal 的账号仍能看脱敏预览（secrets.read 未被放宽或收紧）；
			// 数据范围不符的账号连预览也不可见，与既有 config.read 行为一致。
			previewStatus := 200
			if test.status == 403 && test.id != "reader-without-reveal" {
				previewStatus = 403
			}
			preview := scopeCall(t, s.Router(), token, "GET", applicationFilesPath+"/"+key.ID+"?source=config", "", previewStatus)
			if strings.Contains(preview, "shared-private-value") {
				t.Fatal("preview leaked")
			}
		})
	}
	revealCall(t, s, admin, "/namespaces/test-b/secrets/shared-secret/keys/missing/reveal", 404)
	revealCall(t, s, admin, "/namespaces/test-b/secrets/unknown/keys/KEY/reveal", 404)
	if out := revealCall(t, s, admin, "/namespaces/test-b/secrets/binary-secret/keys/blob/reveal", 200); out.Encoding != "base64" || out.Value != base64.StdEncoding.EncodeToString([]byte{0x00, 0xff, 0xfe}) {
		t.Fatal(out)
	}
}

func TestSecretRevealBuiltinRolesAndRoleValidation(t *testing.T) {
	s, _, _ := filesFixture(t)
	if !s.auth.Can("admin", "secrets.reveal") {
		t.Fatal("admin must be able to reveal")
	}
	for _, username := range []string{"operator", "viewer"} {
		if s.auth.Can(username, "secrets.reveal") {
			t.Fatal(username, "must not reveal by default")
		}
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "reveal-without-read", Name: "缺 secrets.read", Permissions: []string{"page.config", "secrets.reveal"}, Scope: &auth.DataScope{AllBusinesses: true}}, true); err == nil {
		t.Fatal("secrets.reveal without secrets.read must be rejected")
	}
}
