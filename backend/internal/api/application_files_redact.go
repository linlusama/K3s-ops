package api

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
	"k8s.io/client-go/tools/clientcmd"
	clientconfig "k8s.io/client-go/tools/clientcmd/api"
)

const applicationFileLimit = 256 * 1024
const applicationFileHidden = "[REDACTED]"

var fileSecretKey = regexp.MustCompile(`(?i)password|passwd|(^|[_.-])(pwd|pass)$|access.?key|private.?key|signing.?key|encryption.?key|client.?(secret|key|certificate)|api.?key|credential|token$|secret$|auth.?token|authorization|cookie`)
var fileSecretPairs = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|pwd|secret|token|api[-_]?key|authorization|cookie)[A-Za-z0-9_.-]*["']?\s*[:=]\s*)("(?:\\.|[^"\\])*"|'[^']*'|[^\s,;]+)`)
var fileURLCredentials = regexp.MustCompile(`(://)[^/@\s]+:[^/@\s]+@`)
var filePrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)
var fileXMLSecret = regexp.MustCompile(`(?is)(<(?:password|passwd|secret|token|apiKey)[^>]*>).*?(</(?:password|passwd|secret|token|apiKey)>)`)
var filePropertySecret = regexp.MustCompile(`(?i)^(\s*(?:export\s+)?[A-Za-z0-9_.-]*(?:password|passwd|pwd|secret|token|api[-_]?key|authorization|cookie)[A-Za-z0-9_.-]*\s*[:=]\s*)`)

func applicationFileRedactString(s string) string {
	lines := strings.Split(s, "\n")
	for i := 0; i < len(lines); i++ {
		prefix := filePropertySecret.FindString(lines[i])
		if prefix == "" {
			continue
		}
		continuation := strings.HasSuffix(strings.TrimSpace(lines[i]), "\\")
		lines[i] = prefix + applicationFileHidden
		for continuation && i+1 < len(lines) {
			i++
			continuation = strings.HasSuffix(strings.TrimSpace(lines[i]), "\\")
			lines[i] = ""
		}
	}
	s = strings.Join(lines, "\n")
	s = filePrivateKey.ReplaceAllString(s, applicationFileHidden)
	s = fileURLCredentials.ReplaceAllString(s, "${1}[REDACTED]@")
	s = automationBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = automationPAT.ReplaceAllString(s, applicationFileHidden)
	s = fileSecretPairs.ReplaceAllString(s, "${1}[REDACTED]")
	return fileXMLSecret.ReplaceAllString(s, "${1}[REDACTED]${2}")
}

// Redact before truncating or sending content to the browser, including exports.
func applicationFileRedactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		name, _ := x["name"].(string)
		for key, value := range x {
			if _, ok := value.(string); ok && (fileSecretKey.MatchString(key) || key == "value" && fileSecretKey.MatchString(name)) {
				x[key] = applicationFileHidden
			} else {
				x[key] = applicationFileRedactValue(value)
			}
		}
		for _, key := range []string{"args", "command"} {
			if values, ok := x[key].([]any); ok {
				for i := 1; i < len(values); i++ {
					previous, _ := values[i-1].(string)
					if strings.HasPrefix(previous, "-") && !strings.Contains(previous, "=") && fileSecretKey.MatchString(previous) {
						values[i] = applicationFileHidden
					}
				}
			}
		}
		return x
	case []any:
		for i := range x {
			x[i] = applicationFileRedactValue(x[i])
		}
		return x
	case string:
		var structured any
		if (strings.HasPrefix(strings.TrimSpace(x), "{") || strings.HasPrefix(strings.TrimSpace(x), "[")) && json.Unmarshal([]byte(x), &structured) == nil {
			data, _ := json.Marshal(applicationFileRedactValue(structured))
			return string(data)
		}
		return applicationFileRedactString(x)
	default:
		return x
	}
}

func applicationFileCleanManifest(object map[string]any) map[string]any {
	delete(object, "status")
	if metadata, ok := object["metadata"].(map[string]any); ok {
		for _, key := range []string{"managedFields", "resourceVersion", "uid", "creationTimestamp", "generation", "selfLink"} {
			delete(metadata, key)
		}
		if annotations, ok := metadata["annotations"].(map[string]any); ok {
			for key, value := range annotations {
				text, _ := value.(string)
				if key == "kubectl.kubernetes.io/last-applied-configuration" || strings.HasPrefix(key, "k3s-ops.io/") && (strings.HasPrefix(strings.TrimSpace(text), "{") || len(text) > 512) {
					delete(annotations, key)
				}
			}
		}
	}
	return applicationFileRedactValue(object).(map[string]any)
}

func applicationFileText(name, raw string) (string, bool) {
	if isKubeconfigPreview(name, raw) {
		return kubeconfigPreview(raw), true
	}
	if fileSecretKey.MatchString(name) {
		return applicationFileHidden + "\n", true
	}
	// YAML nodes preserve comments and block style. JSON is rendered as JSON.
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		safe, _ := json.MarshalIndent(applicationFileRedactValue(value), "", "  ")
		return string(safe) + "\n", strings.Contains(string(safe), applicationFileHidden)
	}
	if strings.HasSuffix(strings.ToLower(name), ".xml") {
		decoder := xml.NewDecoder(strings.NewReader(raw))
		var result bytes.Buffer
		encoder := xml.NewEncoder(&result)
		stack := []bool{}
		hidden := false
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "配置文件格式无法安全解析，暂不展示正文。\n", true
			}
			switch element := token.(type) {
			case xml.StartElement:
				sensitive := fileSecretKey.MatchString(element.Name.Local)
				for _, attribute := range element.Attr {
					if attribute.Name.Local == "name" && fileSecretKey.MatchString(attribute.Value) {
						sensitive = true
					}
				}
				for i := range element.Attr {
					if fileSecretKey.MatchString(element.Attr[i].Name.Local) || sensitive && element.Attr[i].Name.Local == "value" {
						element.Attr[i].Value = applicationFileHidden
						hidden = true
					} else {
						safe := applicationFileRedactString(element.Attr[i].Value)
						hidden = hidden || safe != element.Attr[i].Value
						element.Attr[i].Value = safe
					}
				}
				if len(stack) > 0 {
					sensitive = sensitive || stack[len(stack)-1]
				}
				stack = append(stack, sensitive)
				token = element
			case xml.EndElement:
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			case xml.CharData:
				text := string(element)
				safe := applicationFileRedactString(text)
				if len(stack) > 0 && stack[len(stack)-1] && strings.TrimSpace(text) != "" {
					safe = applicationFileHidden
				}
				hidden = hidden || safe != text
				token = xml.CharData([]byte(safe))
			}
			if encoder.EncodeToken(token) != nil {
				return "配置文件无法安全预览。\n", true
			}
		}
		_ = encoder.Flush()
		return result.String(), hidden
	}
	if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
		decoder := yaml.NewDecoder(strings.NewReader(raw))
		var result bytes.Buffer
		encoder := yaml.NewEncoder(&result)
		encoder.SetIndent(2)
		valid, changed := true, false
		for {
			var node yaml.Node
			if err := decoder.Decode(&node); err != nil {
				valid = err == io.EOF
				break
			}
			var redactNode func(*yaml.Node)
			redactNode = func(n *yaml.Node) {
				if n.Kind == yaml.AliasNode {
					n.Kind, n.Tag, n.Value, n.Alias = yaml.ScalarNode, "!!str", applicationFileHidden, nil
					changed = true
					return
				}
				if n.Kind == yaml.MappingNode {
					secretName := false
					for i := 0; i+1 < len(n.Content); i += 2 {
						if n.Content[i].Value == "name" && fileSecretKey.MatchString(n.Content[i+1].Value) {
							secretName = true
						}
					}
					for i := 0; i+1 < len(n.Content); i += 2 {
						if fileSecretKey.MatchString(n.Content[i].Value) || secretName && n.Content[i].Value == "value" {
							v := n.Content[i+1]
							*v = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: applicationFileHidden}
							changed = true
						}
					}
				}
				if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
					safe := applicationFileRedactString(n.Value)
					changed = changed || safe != n.Value
					n.Value = safe
				}
				for _, child := range n.Content {
					redactNode(child)
				}
			}
			redactNode(&node)
			if err := encoder.Encode(&node); err != nil {
				valid = false
				break
			}
		}
		_ = encoder.Close()
		if valid && result.Len() > 0 {
			return result.String(), changed
		}
		// A malformed structured file may conceal folded or multiline secrets.
		return "配置文件格式无法安全解析，暂不展示正文。\n", true
	}
	safe := applicationFileRedactString(raw)
	return safe, safe != raw
}

func isKubeconfigPreview(name, raw string) bool {
	return strings.Contains(strings.ToLower(name), "kubeconfig") ||
		strings.Contains(raw, "current-context") && strings.Contains(raw, "clusters") && strings.Contains(raw, "contexts")
}

// Build the preview from allowed metadata, without copying authentication
// providers, client certificates, keys, inline tokens, or exec configuration.
func kubeconfigPreview(raw string) string {
	cfg, err := clientcmd.Load([]byte(raw))
	if err != nil {
		return "Kubeconfig 无法安全解析，凭据已隐藏。\n"
	}
	public := clientconfig.NewConfig()
	public.CurrentContext = cfg.CurrentContext
	for name, cluster := range cfg.Clusters {
		if cluster == nil {
			continue
		}
		safe := clientconfig.NewCluster()
		if u, err := url.Parse(cluster.Server); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			safe.Server = u.Scheme + "://" + u.Host
		}
		public.Clusters[name] = safe
	}
	for name, ctx := range cfg.Contexts {
		if ctx != nil {
			public.Contexts[name] = &clientconfig.Context{Cluster: ctx.Cluster, Namespace: ctx.Namespace}
		}
	}
	b, err := clientcmd.Write(*public)
	if err != nil {
		return "Kubeconfig 元数据无法预览。\n"
	}
	return string(b)
}

func applicationFileTruncate(content string) (string, bool) {
	if len(content) <= applicationFileLimit {
		return content, false
	}
	content = content[:applicationFileLimit]
	for !utf8.ValidString(content) {
		content = content[:len(content)-1]
	}
	return content + "\n…（内容过长，已截断）\n", true
}
