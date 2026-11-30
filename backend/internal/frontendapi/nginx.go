// Package frontendapi extracts declared HTTP destinations without executing
// configuration, fetching URLs, or exposing unrelated headers and credentials.
package frontendapi

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type Route struct {
	Path     string `json:"path"`
	Match    string `json:"match,omitempty"`
	Upstream string `json:"upstream"`
	Rewrite  string `json:"rewrite,omitempty"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

type token struct {
	text, file string
	line       int
}
type node struct {
	name     string
	args     []string
	children []node
	file     string
	line     int
}

func lex(text, source string) ([]token, error) {
	if len(text) > 512*1024 {
		return nil, fmt.Errorf("代理配置超过可读取大小")
	}
	var tokens []token
	line := 1
	for i := 0; i < len(text); {
		if text[i] == '\n' {
			line++
			i++
			continue
		}
		if unicode.IsSpace(rune(text[i])) {
			i++
			continue
		}
		if text[i] == '#' {
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				break
			}
			comment := text[i : i+end]
			if strings.HasPrefix(comment, "# configuration file ") {
				source = strings.TrimSuffix(strings.TrimPrefix(comment, "# configuration file "), ":")
				line = 0
			}
			i += end
			continue
		}
		startLine := line
		if strings.ContainsRune("{};", rune(text[i])) {
			tokens = append(tokens, token{string(text[i]), source, startLine})
			i++
			continue
		}
		var word strings.Builder
		quote := byte(0)
		for i < len(text) {
			c := text[i]
			if quote == 0 && (unicode.IsSpace(rune(c)) || strings.ContainsRune("{};#", rune(c))) {
				break
			}
			if c == '\\' && i+1 < len(text) {
				// Preserve regex and rewrite escapes; only remove quote escaping.
				if text[i+1] != quote && text[i+1] != '\\' {
					word.WriteByte(c)
				}
				word.WriteByte(text[i+1])
				i += 2
				continue
			}
			if c == '\'' || c == '"' {
				if quote == 0 {
					quote = c
					i++
					continue
				}
				if quote == c {
					quote = 0
					i++
					continue
				}
			}
			if c == '\n' {
				line++
			}
			word.WriteByte(c)
			i++
		}
		if quote != 0 {
			return nil, fmt.Errorf("代理配置包含未闭合的引号")
		}
		if word.Len() > 0 {
			tokens = append(tokens, token{word.String(), source, startLine})
		}
		if len(tokens) > 60000 {
			return nil, fmt.Errorf("代理配置过于复杂")
		}
	}
	return tokens, nil
}

func parse(tokens []token, index *int, depth int) ([]node, error) {
	if depth > 30 {
		return nil, fmt.Errorf("代理配置嵌套过深")
	}
	out := []node{}
	for *index < len(tokens) {
		t := tokens[*index]
		*index++
		if t.text == "}" {
			if depth == 0 {
				return nil, fmt.Errorf("代理配置括号不匹配")
			}
			return out, nil
		}
		if t.text == ";" {
			continue
		}
		n := node{name: t.text, file: t.file, line: t.line}
		closed := false
		for *index < len(tokens) {
			v := tokens[*index]
			*index++
			if v.text == ";" {
				closed = true
				break
			}
			if v.text == "{" {
				var err error
				n.children, err = parse(tokens, index, depth+1)
				if err != nil {
					return nil, err
				}
				closed = true
				break
			}
			if v.text == "}" {
				return nil, fmt.Errorf("代理配置指令不完整")
			}
			n.args = append(n.args, v.text)
		}
		if !closed {
			return nil, fmt.Errorf("代理配置指令未结束")
		}
		out = append(out, n)
	}
	if depth > 0 {
		return nil, fmt.Errorf("代理配置括号未闭合")
	}
	return out, nil
}

var variable = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)

func expand(s string, vars map[string]string) string {
	for i := 0; i < 5; i++ {
		next := variable.ReplaceAllStringFunc(s, func(key string) string {
			if v, ok := vars[key]; ok {
				return v
			}
			return key
		})
		if next == s {
			break
		}
		s = next
	}
	return s
}

// SafeURL removes user information, query strings and fragments, including
// credentials mistakenly embedded in frontend configuration.
func SafeURL(raw string) string {
	if len(raw) > 2048 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	return u.String()
}

func Parse(text, source string) ([]Route, error) {
	tokens, err := lex(text, source)
	if err != nil {
		return nil, err
	}
	i := 0
	nodes, err := parse(tokens, &i, 0)
	if err != nil {
		return nil, err
	}
	upstreams := map[string][]string{}
	var groups func([]node)
	groups = func(nodes []node) {
		for _, n := range nodes {
			if n.name == "upstream" && len(n.args) == 1 {
				for _, s := range n.children {
					if s.name == "server" && len(s.args) > 0 && !strings.Contains(s.args[0], "$") {
						upstreams[n.args[0]] = append(upstreams[n.args[0]], s.args[0])
					}
				}
			}
			groups(n.children)
		}
	}
	groups(nodes)
	out := []Route{}
	var visit func([]node, map[string]string, string, string, string)
	visit = func(nodes []node, inherited map[string]string, path, match, rewrite string) {
		vars := map[string]string{}
		for k, v := range inherited {
			vars[k] = v
		}
		seen := map[string]bool{}
		for _, n := range nodes {
			if n.name == "set" && len(n.args) == 2 {
				key := n.args[0]
				if seen[key] && vars[key] != n.args[1] {
					vars[key] = key
				} else {
					vars[key] = n.args[1]
				}
				seen[key] = true
			}
			if n.name == "rewrite" {
				args := append([]string{}, n.args...)
				for i, v := range args {
					if strings.Contains(v, "://") {
						args[i] = SafeURL(v)
					}
				}
				rewrite = strings.Join(args, " ")
			}
		}
		for _, n := range nodes {
			if n.name == "location" && len(n.args) > 0 {
				p, m := n.args[len(n.args)-1], "prefix"
				if len(n.args) > 1 {
					m = n.args[0]
				}
				visit(n.children, vars, p, m, "")
				continue
			}
			if n.name == "proxy_pass" && len(n.args) == 1 && path != "" {
				value := expand(n.args[0], vars)
				if strings.Contains(value, "$") {
					out = append(out, Route{Path: path, Match: match, Upstream: "", Rewrite: rewrite, File: n.file, Line: n.line})
					continue
				}
				if safe := SafeURL(value); safe != "" {
					u, _ := url.Parse(safe)
					addresses := []string{safe}
					if hosts := upstreams[u.Host]; len(hosts) > 0 {
						addresses = nil
						for _, host := range hosts {
							v := *u
							v.Host = host
							if value := SafeURL(v.String()); value != "" {
								addresses = append(addresses, value)
							}
						}
					}
					for _, address := range addresses {
						v, _ := url.Parse(address)
						if path == "/" && (v.Hostname() == "127.0.0.1" || v.Hostname() == "localhost" || v.Hostname() == "::1") {
							continue
						}
						out = append(out, Route{Path: path, Match: match, Upstream: address, Rewrite: rewrite, File: n.file, Line: n.line})
					}
				}
			}
			if n.name != "upstream" && len(n.children) > 0 {
				visit(n.children, vars, path, match, rewrite)
			}
		}
	}
	visit(nodes, nil, "", "", "")
	unique := map[string]Route{}
	for _, r := range out {
		unique[r.Match+" "+r.Path+" "+r.Upstream] = r
	}
	out = out[:0]
	for _, r := range unique {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path == out[j].Path {
			return out[i].Upstream < out[j].Upstream
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}
