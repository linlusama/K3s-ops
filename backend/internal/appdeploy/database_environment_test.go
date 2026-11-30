package appdeploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequiredDatabaseEnvironmentOnlyUsesUnconditionalActiveValues(t *testing.T) {
	content := `# example: ${DB_COMMENT}
spring:
  datasource:
    url: ${DB_JDBC_URL}
    username: ${DB_USERNAME}
    password: ${DB_PASSWORD}
  optional: ${DB_OTHER_URL:jdbc:mysql://${DB_HOST}:${DB_PORT}/example}
  internal: ${spring.application.name}
`
	if got := strings.Join(RequiredDatabaseEnvironment(content, "yaml"), ","); got != "DB_JDBC_URL,DB_PASSWORD,DB_USERNAME" {
		t.Fatal("Required database variables do not match active configuration", got)
	}
	properties := "# ${DB_COMMENT}\nspring.datasource.url=${MYSQL_URL}\nspring.datasource.password=${MYSQL_PASSWORD:default}\n"
	if got := strings.Join(RequiredDatabaseEnvironment(properties, "properties"), ","); got != "MYSQL_URL" {
		t.Fatal("Properties defaults or comments became mandatory", got)
	}
}

func TestEnvironmentOverlayRejectsUnboundDatabasePresetsBeforeDeployment(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	dir := t.TempDir()
	script, desired := filepath.Join(dir, "overlay.py"), filepath.Join(dir, "desired.json")
	os.WriteFile(script, []byte(environmentOverlayScript), 0600)
	annotation := `{"target":{"requiredEnv":["DB_JDBC_URL","DB_PASSWORD"]}}`
	document := map[string]any{"metadata": map[string]any{"annotations": map[string]string{"k3s-ops.io/nacos": annotation}},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "app", "env": []any{
			map[string]any{"name": "DB_JDBC_URL", "valueFrom": map[string]any{"configMapKeyRef": map[string]any{"name": "middleware-optional-env", "key": "DB_JDBC_URL", "optional": true}}},
			map[string]any{"name": "DB_PASSWORD", "value": "do-not-log-this"},
		}}}}}}}
	raw, _ := json.Marshal(document)
	os.WriteFile(desired, raw, 0600)
	output, err := exec.Command(python, script, desired, filepath.Join(dir, "missing.json")).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "DB_JDBC_URL") || strings.Contains(string(output), "do-not-log-this") {
		t.Fatal("An unbound database preset passed or a credential was printed")
	}
	container := document["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	container["env"] = []any{
		map[string]any{"name": "DB_HOST", "value": "mysql.dev.svc.cluster.local"},
		map[string]any{"name": "DB_JDBC_URL", "value": "jdbc:mysql://$(DB_HOST):3306/app"},
		map[string]any{"name": "DB_PASSWORD", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "db-auth", "key": "password"}}},
	}
	raw, _ = json.Marshal(document)
	os.WriteFile(desired, raw, 0600)
	if output, err := exec.Command(python, script, desired, filepath.Join(dir, "missing.json")).CombinedOutput(); err != nil {
		t.Fatalf("Valid database references rejected: %v %s", err, output)
	}
}
