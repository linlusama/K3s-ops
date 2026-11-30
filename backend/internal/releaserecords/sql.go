// Package releaserecords stores deployment documentation. It never dispatches
// builds, connects to a database, or executes submitted scripts.
package releaserecords

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
)

type Finding struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
type SQLStatement struct {
	Number    int       `json:"number"`
	Operation string    `json:"operation"`
	Tables    []string  `json:"tables"`
	Findings  []Finding `json:"findings"`
}
type SQLAudit struct {
	SHA256     string         `json:"sha256"`
	Mode       string         `json:"mode"`
	Statements []SQLStatement `json:"statements"`
	Findings   []Finding      `json:"findings"`
	Risk       string         `json:"risk"`
	Note       string         `json:"note"`
}
type sqlToken struct {
	value   string
	quoted  bool
	literal bool
}

func AuditSQL(script, dialect string) SQLAudit {
	sum := sha256.Sum256([]byte(script))
	out := SQLAudit{SHA256: hex.EncodeToString(sum[:]), Mode: "static-rules", Statements: []SQLStatement{}, Findings: []Finding{}, Risk: "none", Note: "静态规则检查，不连接数据库、不执行 SQL；不包含语法完整性、权限、索引、锁表和实际影响行数验证。"}
	if strings.TrimSpace(script) == "" {
		out.Risk = "unknown"
		return out
	}
	if dialect != "mysql" && dialect != "mariadb" {
		out.Findings = append(out.Findings, Finding{"warning", "dialect", "当前方言仅登记原文，未运行 MySQL 规则检查"})
		out.Risk = "unknown"
		return out
	}
	statements, findings := sqlTokens(script)
	out.Findings = findings
	for i, tokens := range statements {
		if i >= 200 {
			out.Findings = append(out.Findings, Finding{"high", "statement-limit", "超过 200 条语句，仅检查前 200 条，请拆分 SQL 记录"})
			break
		}
		if len(tokens) == 0 {
			continue
		}
		statement := SQLStatement{Number: i + 1, Operation: strings.ToUpper(tokens[0].value), Tables: []string{}, Findings: []Finding{}}
		depth := 0
		top := []string{}
		for n, token := range tokens {
			word := strings.ToUpper(token.value)
			if token.value == "(" {
				depth++
			}
			if depth == 0 && !token.literal && !token.quoted {
				top = append(top, word)
			}
			if token.value == ")" {
				depth--
			}
			if !token.literal && !token.quoted && n+1 < len(tokens) && (word == "FROM" || word == "JOIN" || word == "INTO" || word == "UPDATE" || word == "TABLE") {
				next := tokens[n+1]
				upper := strings.ToUpper(next.value)
				if next.value != "(" && !next.literal && upper != "IF" && upper != "SELECT" {
					statement.Tables = appendUnique(statement.Tables, next.value)
				}
			}
		}
		if statement.Operation == "WITH" {
			for _, word := range top {
				if word == "SELECT" || word == "UPDATE" || word == "DELETE" || word == "INSERT" {
					statement.Operation = word
					break
				}
			}
		}
		has := func(word string) bool {
			for _, v := range top {
				if v == word {
					return true
				}
			}
			return false
		}
		add := func(level, code, message string) {
			statement.Findings = append(statement.Findings, Finding{level, code, message})
		}
		switch statement.Operation {
		case "UPDATE", "DELETE":
			if !has("WHERE") {
				add("critical", "missing-where", "没有顶层 WHERE 条件，可能修改或删除整表数据")
			} else {
				add("warning", "affected-rows", "请在目标数据库确认匹配行数、索引和事务/回滚方案")
			}
			for n, word := range top {
				if word == "WHERE" && n+1 < len(top) {
					rest := top[n+1:]
					if rest[0] == "TRUE" || len(rest) == 1 && rest[0] == "1" || len(rest) >= 3 && rest[0] == "1" && rest[1] == "=" && rest[2] == "1" {
						add("high", "constant-where", "WHERE 中包含恒真条件，需人工核对实际影响范围")
					}
				}
			}
		case "DROP", "TRUNCATE":
			add("critical", "destructive-ddl", "破坏性结构/数据操作；执行前确认备份、依赖和可恢复方案")
		case "ALTER", "RENAME":
			add("high", "schema-change", "结构变更可能锁表、重建表或影响已有数据，请确认变更窗口与回滚方案")
		case "CREATE":
			add("info", "create-object", "请确认对象命名、字符集、索引和重复执行策略")
		case "INSERT", "REPLACE":
			add("warning", "data-change", "请核对列名、唯一键、数据量与重复执行影响")
		case "GRANT", "REVOKE":
			add("high", "privilege-change", "涉及数据库权限调整，需核对授权对象与最小权限")
		case "PREPARE", "EXECUTE", "CALL", "DO", "LOAD":
			add("high", "dynamic-sql", "动态 SQL / 存储程序的实际行为不在静态检查范围内")
		case "SET", "USE", "BEGIN", "START", "COMMIT", "ROLLBACK", "SAVEPOINT", "SELECT", "SHOW", "EXPLAIN", "DESC", "DESCRIBE":
		default:
			add("warning", "unclassified", "未识别的语句类型，仅保留原文，请人工核对")
		}
		if has("OUTFILE") || has("DUMPFILE") {
			add("high", "file-write", "包含服务器文件写出操作")
		}
		out.Statements = append(out.Statements, statement)
	}
	rank := map[string]int{"none": 0, "info": 1, "warning": 2, "high": 3, "critical": 4, "unknown": 2}
	for _, f := range out.Findings {
		if rank[f.Level] > rank[out.Risk] {
			out.Risk = f.Level
		}
	}
	for _, s := range out.Statements {
		for _, f := range s.Findings {
			if rank[f.Level] > rank[out.Risk] {
				out.Risk = f.Level
			}
		}
	}
	return out
}
func appendUnique(values []string, value string) []string {
	for _, v := range values {
		if v == value {
			return values
		}
	}
	return append(values, value)
}
func sqlTokens(script string) ([][]sqlToken, []Finding) {
	statements := [][]sqlToken{}
	current := []sqlToken{}
	findings := []Finding{}
	depth := 0
	for i := 0; i < len(script); {
		c := script[i]
		if c <= 32 {
			i++
			continue
		}
		if c == '#' || c == '-' && i+1 < len(script) && script[i+1] == '-' && (i+2 == len(script) || script[i+2] <= 32) {
			for i < len(script) && script[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(script) && script[i+1] == '*' {
			end := strings.Index(script[i+2:], "*/")
			if end < 0 {
				findings = append(findings, Finding{"high", "unclosed-comment", "存在未闭合注释，检查结果可能不完整"})
				break
			}
			if i+2 < len(script) && (script[i+2] == '!' || script[i+2] == 'M') {
				findings = append(findings, Finding{"high", "executable-comment", "包含可执行/版本化注释，其内部行为需人工核对"})
			}
			i += end + 4
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote := c
			start := i
			i++
			closed := false
			for i < len(script) {
				if script[i] == '\\' && quote != '`' {
					i += 2
					continue
				}
				if script[i] == quote {
					if i+1 < len(script) && script[i+1] == quote {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if i > len(script) {
				i = len(script)
			}
			if !closed {
				findings = append(findings, Finding{"high", "unclosed-string", "存在未闭合字符串或标识符，检查结果可能不完整"})
			}
			value := "?"
			if quote == '`' && closed {
				value = script[start+1 : i-1]
			}
			current = append(current, sqlToken{value: value, quoted: quote == '`', literal: quote != '`'})
			continue
		}
		if c == ';' {
			if len(current) > 0 {
				statements = append(statements, current)
				current = []sqlToken{}
			}
			i++
			continue
		}
		if c == '(' {
			depth++
		}
		if c == ')' {
			depth--
		}
		if depth < 0 || depth > 128 {
			findings = append(findings, Finding{"high", "parentheses", "括号结构异常或嵌套过深，需人工核对"})
			break
		}
		if c == '(' || c == ')' || strings.ContainsRune("=<>!+*/,-", rune(c)) {
			current = append(current, sqlToken{value: string(c)})
			i++
			continue
		}
		start := i
		for i < len(script) {
			ch := script[i]
			if ch <= 32 || strings.ContainsRune(";()=<>!+*/,-'\"`#", rune(ch)) {
				break
			}
			i++
		}
		if i == start {
			i++
			continue
		}
		value := script[start:i]
		if len(value) > 512 {
			value = fmt.Sprintf("标识符过长(%d字节)", len(value))
		}
		current = append(current, sqlToken{value: value})
		if len(current) > 50000 {
			findings = append(findings, Finding{"high", "token-limit", "语句过大，仅完成部分规则检查"})
			break
		}
	}
	if len(current) > 0 {
		statements = append(statements, current)
	}
	if depth != 0 {
		findings = append(findings, Finding{"high", "unclosed-parentheses", "括号未完整闭合，检查结果可能不完整"})
	}
	if strings.IndexFunc(script, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
		findings = append(findings, Finding{"warning", "control-characters", "脚本包含控制字符，请核对原始文件"})
	}
	return statements, findings
}
