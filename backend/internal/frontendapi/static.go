package frontendapi

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

var baseAddress = regexp.MustCompile("(?i)(?:[\"'`]?)((?:browser)?baseURL|axiosBaseURL|base_url|base_api|api_base|api_base_url|apiServer|apiUrl|api_url|backendUrl|backend_url|serverUrl|request_url|(?:VITE|VUE_APP|NEXT_PUBLIC)_[A-Z0-9_]*API[A-Z0-9_]*)(?:[\"'`]?)\\s*[:=]\\s*[\"'`]((?:https?://)[^\"'`\\s]+)[\"'`]")

// Only explicit HTTP client/base-address declarations count as interface
// evidence. Generic links, CDN references and documentation URLs are ignored.
func StaticRoutes(text, source string) []Route {
	text = strings.ReplaceAll(text, `\/`, `/`)
	out := []Route{}
	seen := map[string]bool{}
	for _, hit := range baseAddress.FindAllStringSubmatchIndex(text, 100) {
		name, raw := text[hit[2]:hit[3]], text[hit[4]:hit[5]]
		if strings.Contains(raw, "$") {
			continue
		}
		if decoded, e := strconv.Unquote(`"` + raw + `"`); e == nil {
			raw = decoded
		}
		address := SafeURL(raw)
		if address == "" || seen[address] {
			continue
		}
		seen[address] = true
		out = append(out, Route{Path: name, Match: "配置键", Upstream: address, File: source, Line: strings.Count(text[:hit[0]], "\n") + 1})
	}
	return out
}

// Only public script assets on the selected Service are fetched. The caller
// does not follow redirects or use a URL's host, query or credentials.
func ScriptAssets(text, proxyPrefix string) []string {
	tokenizer := html.NewTokenizer(strings.NewReader(text))
	seen := map[string]bool{}
	out := []string{}
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		token := tokenizer.Token()
		if token.Data != "script" && token.Data != "link" {
			continue
		}
		if token.Data == "link" {
			script := false
			for _, a := range token.Attr {
				script = script || (a.Key == "as" && a.Val == "script") || (a.Key == "rel" && a.Val == "modulepreload")
			}
			if !script {
				continue
			}
		}
		for _, a := range token.Attr {
			if (token.Data == "script" && a.Key == "src") || (token.Data == "link" && a.Key == "href") {
				if asset := ScriptPath(a.Val, proxyPrefix); asset != "" && !seen[asset] {
					seen[asset] = true
					out = append(out, asset)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		score := func(p string) int {
			if strings.Contains(p, "config") {
				return 0
			}
			if strings.Contains(p, "app.") || strings.Contains(p, "index-") || strings.Contains(p, "entry.") {
				return 1
			}
			if strings.Contains(p, "vendor") || strings.Contains(p, "chunk") {
				return 3
			}
			return 2
		}
		return score(out[i]) < score(out[j])
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func ScriptPath(raw, proxyPrefix string) string {
	if len(raw) > 1000 || strings.ContainsAny(raw, "\\\r\n\x00") {
		return ""
	}
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	p := u.Path
	if strings.HasPrefix(p, proxyPrefix) {
		p = strings.TrimPrefix(p, proxyPrefix)
	} else if u.IsAbs() || u.Host != "" {
		return ""
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "." {
			return ""
		}
	}
	p = "/" + strings.TrimPrefix(p, "/")
	if !strings.HasSuffix(strings.ToLower(p), ".js") || path.Clean(p) != p {
		return ""
	}
	return p
}

func ExternalScripts(text string) []string {
	t := html.NewTokenizer(strings.NewReader(text))
	out := []string{}
	seen := map[string]bool{}
	for {
		kind := t.Next()
		if kind == html.ErrorToken {
			break
		}
		if kind != html.StartTagToken {
			continue
		}
		token := t.Token()
		if token.Data != "script" {
			continue
		}
		for _, a := range token.Attr {
			if a.Key != "src" {
				continue
			}
			safe := SafeURL(a.Val)
			u, e := url.Parse(safe)
			if e != nil || safe == "" || strings.Contains(u.Path, "/api/v1/namespaces/") {
				continue
			}
			if !seen[safe] {
				seen[safe] = true
				out = append(out, safe)
			}
		}
	}
	return out
}
