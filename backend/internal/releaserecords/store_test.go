package releaserecords

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func sampleContent() Content {
	return Content{Title: "生产 Docker 发布", Business: "gold", Environment: "生产", DeploymentType: "docker", Server: "aliyun-prod-01", Operator: "publisher", Status: "published", Projects: []Project{{Name: "course-api", Source: "git", Branch: "release/2026-11"}}, SQL: []SQLChange{{Database: "prod_course", Dialect: "mysql", Content: "UPDATE course SET state=1 WHERE id=42", Audit: AuditSQL("UPDATE course SET state=1 WHERE id=42", "mysql")}}}
}
func TestRecordStorePersistsHistoryAndRejectsLostUpdates(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	content := sampleContent()
	first, err := store.Create(content, "admin", "request-unique-1234")
	if err != nil {
		t.Fatal(err)
	}
	same, err := store.Create(content, "admin", "request-unique-1234")
	if err != nil || same.ID != first.ID || len(store.List()) != 1 {
		t.Fatal(same, err)
	}
	changed := content
	changed.Title = "变更后的发布单"
	if _, err = store.Create(changed, "admin", "request-unique-1234"); !errors.Is(err, ErrConflict) {
		t.Fatal("reused request accepted", err)
	}
	updated, err := store.Update(first.ID, 1, changed, "operator")
	if err != nil || updated.Version != 2 || updated.CreatedBy != "admin" || updated.UpdatedBy != "operator" {
		t.Fatal(updated, err)
	}
	if _, err = store.Update(first.ID, 1, content, "admin"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale edit overwritten", err)
	}
	old, err := store.Version(first.ID, 1)
	if err != nil || old.Title != content.Title || old.SQL[0].Content != content.SQL[0].Content {
		t.Fatal("history lost", old, err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := reopened.Get(first.ID)
	if err != nil || r.Version != 2 || r.Title != changed.Title {
		t.Fatal(r, err)
	}
	for _, file := range []string{filepath.Join(dir, first.ID+".json"), filepath.Join(dir, "history", first.ID+"-v1.json")} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("private file permissions", info, err)
		}
	}
	if _, err = store.Get("../../accounts"); err == nil {
		t.Fatal("invalid record path accepted")
	}
	rows := store.List()
	rows[0].Projects[0].Branch = "tampered"
	again, _ := store.Get(first.ID)
	if again.Projects[0].Branch == "tampered" {
		t.Fatal("list aliased persisted record")
	}
}
func TestSQLRulesDoNotConfuseCommentsOrQuotedTextWithCommands(t *testing.T) {
	cases := []struct {
		sql   string
		count int
		code  string
	}{
		{"UPDATE account SET name='WHERE; DROP DATABASE x'", 1, "missing-where"},
		{"UPDATE account SET n=(SELECT n FROM other WHERE id=1)", 1, "missing-where"},
		{"DELETE FROM account WHERE id=42", 1, "affected-rows"},
		{"SELECT 'DROP TABLE x; DELETE FROM y'; -- a comment\n SELECT 1", 2, ""},
		{"/* comment ; */ ALTER TABLE `account` ADD COLUMN enabled INT;", 1, "schema-change"},
		{"/*!50000 DROP DATABASE prod */ SELECT 1", 1, "executable-comment"},
		{"UPDATE account SET n=1 WHERE 1=1", 1, "constant-where"},
		{"WITH x AS (SELECT id FROM t WHERE id=1) DELETE FROM account", 1, "missing-where"},
		{"SELECT 'unfinished", 1, "unclosed-string"},
	}
	for _, item := range cases {
		t.Run(item.code+item.sql[:6], func(t *testing.T) {
			audit := AuditSQL(item.sql, "mysql")
			if len(audit.Statements) != item.count || len(audit.SHA256) != 64 {
				t.Fatal(audit)
			}
			if item.code != "" {
				found := false
				for _, f := range audit.Findings {
					found = found || f.Code == item.code
				}
				for _, s := range audit.Statements {
					for _, f := range s.Findings {
						found = found || f.Code == item.code
					}
				}
				if !found {
					t.Fatal("expected risk missing", item.code, audit)
				}
			}
		})
	}
	if result := AuditSQL("SELECT 1", "other"); result.Risk != "unknown" || len(result.Statements) != 0 {
		t.Fatal("unsupported dialect declared safe", result)
	}
}
