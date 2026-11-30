package skywalking

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

type TraceParameter struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Source   string `json:"source"`
	Redacted bool   `json:"redacted"`
}
type TraceRequest struct {
	Method         string           `json:"method,omitempty"`
	URL            string           `json:"url,omitempty"`
	StatusCode     string           `json:"statusCode,omitempty"`
	Parameters     []TraceParameter `json:"parameters"`
	ParameterState string           `json:"parameterState"`
	Body           string           `json:"body,omitempty"`
	BodyFormat     string           `json:"bodyFormat,omitempty"`
	BodySource     string           `json:"bodySource,omitempty"`
	BodyState      string           `json:"bodyState"`
	Truncated      bool             `json:"truncated"`
}

var credentialText = regexp.MustCompile(`(?i)(["']?(?:password|passwd|pwd|secret|client[_-]?secret|access[_-]?token|refresh[_-]?token|token|authorization|api[_-]?key|session[_-]?id|cookie)["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s&,;\]}]+)`)
var bearerText = regexp.MustCompile(`(?i)\bBearer\s+[^\s,"'\]}]+`)
var basicText = regexp.MustCompile(`(?i)\bBasic\s+[^\s,"'\]}]+`)
var urlCredentialText = regexp.MustCompile(`(?i)https?://[^\s/@]+@`)
var jwtText = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`)

func credentialKey(key string) bool {
	n := strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(key))
	for _, part := range []string{"password", "passwd", "secret", "token", "authorization", "apikey", "accesskey", "sessionid", "cookie", "credential", "privatekey"} {
		if strings.Contains(n, part) {
			return true
		}
	}
	return n == "pwd"
}
func requestText(s string, limit int) (string, bool) {
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…", true
	}
	return s, false
}
func maskedText(s string) string {
	if credentialText.MatchString(s) || bearerText.MatchString(s) || basicText.MatchString(s) || urlCredentialText.MatchString(s) || jwtText.MatchString(s) {
		return "[含敏感信息，已隐藏]"
	}
	return s
}
func sanitizeJSON(value any, depth int, truncated *bool) any {
	if depth > 8 {
		*truncated = true
		return "[内容层级过深]"
	}
	switch v := value.(type) {
	case map[string]any:
		result := map[string]any{}
		for k, item := range v {
			if credentialKey(k) {
				result[k] = "[已隐藏]"
			} else {
				result[k] = sanitizeJSON(item, depth+1, truncated)
			}
		}
		return result
	case []any:
		if len(v) > 100 {
			v = v[:100]
			*truncated = true
		}
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = sanitizeJSON(item, depth+1, truncated)
		}
		return result
	case []string:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = sanitizeJSON(item, depth+1, truncated)
		}
		return result
	case string:
		if strings.HasPrefix(strings.TrimSpace(v), "{") || strings.HasPrefix(strings.TrimSpace(v), "[") {
			if nested, ok := decodedJSON(v); ok {
				safe, _ := json.Marshal(sanitizeJSON(nested, depth+1, truncated))
				v = string(safe)
			}
		}
		s, cut := requestText(maskedText(v), 2048)
		*truncated = *truncated || cut
		return s
	default:
		return value
	}
}
func decodedJSON(text string) (any, bool) {
	if !json.Valid([]byte(text)) {
		return nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, false
	}
	return value, true
}

// Only structured HTTP/RPC request data is returned. Headers, SQL and arbitrary
// span tags remain excluded, and masking happens before any display truncation.
func RequestForSpan(span Span) *TraceRequest {
	r := &TraceRequest{Parameters: []TraceParameter{}, ParameterState: "notCaptured", BodyState: "notCaptured"}
	tags := map[string]string{}
	for _, tag := range span.Tags {
		tags[strings.ToLower(tag.Key)] = tag.Value
	}
	r.Method = tags["http.method"]
	for _, key := range []string{"http.status_code", "http.statuscode", "http.status.code"} {
		if tags[key] != "" {
			r.StatusCode = tags[key]
			break
		}
	}
	add := func(name, value, source string) {
		if len(r.Parameters) >= 50 {
			r.Truncated = true
			return
		}
		redacted := credentialKey(name)
		if redacted {
			value = "[已隐藏]"
		} else if structured, ok := decodedJSON(value); ok {
			valueBytes, _ := json.Marshal(sanitizeJSON(structured, 0, &r.Truncated))
			value = string(valueBytes)
		} else {
			value = maskedText(value)
		}
		var cut bool
		name, _ = requestText(name, 128)
		value, cut = requestText(value, 1024)
		r.Truncated = r.Truncated || cut
		r.Parameters = append(r.Parameters, TraceParameter{Name: name, Value: value, Source: source, Redacted: redacted})
		r.ParameterState = "captured"
	}
	for _, key := range []string{"http.url", "url", "http.request.url"} {
		value := tags[key]
		if value == "" {
			continue
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https" && !(u.Scheme == "" && strings.HasPrefix(value, "/"))) {
			continue
		}
		query, parseErr := url.ParseQuery(u.RawQuery)
		if parseErr != nil {
			r.Truncated = true
		}
		keys := make([]string, 0, len(query))
		for name := range query {
			keys = append(keys, name)
		}
		sort.Strings(keys)
		for _, name := range keys {
			for _, v := range query[name] {
				add(name, v, "query")
			}
		}
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		u.ForceQuery = false
		r.URL, _ = requestText(u.String(), 2048)
		break
	}
	for _, key := range []string{"http.params", "http.request.params", "http.request.query"} {
		value := tags[key]
		if value == "" {
			continue
		}
		if len(value) > 32768 {
			r.Truncated = true
			r.ParameterState = "incomplete"
			continue
		}
		if structured, ok := decodedJSON(value); ok {
			if object, ok := structured.(map[string]any); ok {
				keys := make([]string, 0, len(object))
				for name := range object {
					keys = append(keys, name)
				}
				sort.Strings(keys)
				for _, name := range keys {
					v, _ := json.Marshal(object[name])
					add(name, string(v), "parameters")
				}
				continue
			}
		}
		// The Java agent serializes servlet parameters as one name=[values] per line.
		if strings.Contains(value, "\n") || strings.Contains(value, "=[") {
			for _, line := range strings.Split(value, "\n") {
				name, v, ok := strings.Cut(line, "=")
				if ok && strings.TrimSpace(name) != "" {
					add(strings.TrimSpace(name), strings.TrimSpace(v), "parameters")
				} else {
					r.Truncated = true
				}
			}
		} else if strings.Contains(value, "=") {
			values, err := url.ParseQuery(value)
			if err != nil {
				r.Truncated = true
			}
			keys := make([]string, 0, len(values))
			for name := range values {
				keys = append(keys, name)
			}
			sort.Strings(keys)
			for _, name := range keys {
				for _, v := range values[name] {
					add(name, v, "parameters")
				}
			}
		} else {
			r.ParameterState = "incomplete"
		}
	}
	bodyKeys := []string{"http.request.body", "http.request_body", "http.body", "request.body", "http.request.parameters", "rpc.arguments", "dubbo.arguments", "rpc.request"}
	isRPC := strings.EqualFold(span.Layer, "RPCFramework") || strings.Contains(strings.ToLower(span.Component), "dubbo")
	if isRPC {
		bodyKeys = append(bodyKeys, "arguments")
	}
	for _, key := range bodyKeys {
		body := tags[key]
		if body == "" {
			continue
		}
		r.BodyState = "unavailable"
		if len(body) > 65536 {
			r.Truncated = true
			r.BodyState = "tooLarge"
			break
		}
		if value, ok := decodedJSON(body); ok {
			if tags["k3sops.request.body.source"] == "decoded-argument" {
				r.BodySource = "decoded-argument"
				if object, ok := value.(map[string]any); ok && object["_captureTruncated"] == true {
					r.Truncated = true
				}
			}
			safe := sanitizeJSON(value, 0, &r.Truncated)
			data, _ := json.MarshalIndent(safe, "", "  ")
			r.Body = string(data)
			r.BodyFormat = "json"
			r.BodyState = "captured"
		} else if isRPC && strings.Contains(body, "=") {
			r.Body = maskedText(body)
			r.BodyFormat = "text"
			r.BodyState = "captured"
		} else if strings.Contains(body, "=") && !strings.ContainsAny(body, "{}<>") {
			values, err := url.ParseQuery(body)
			if err == nil {
				safe := map[string]any{}
				for name, v := range values {
					if credentialKey(name) {
						safe[name] = "[已隐藏]"
					} else {
						safe[name] = sanitizeJSON(v, 0, &r.Truncated)
					}
				}
				data, _ := json.MarshalIndent(safe, "", "  ")
				r.Body = string(data)
				r.BodyFormat = "form"
				r.BodyState = "captured"
			}
		}
		if text, cut := requestText(r.Body, 8192); cut {
			r.Body = text
			r.Truncated = true
		}
		break
	}
	r.Method, _ = requestText(r.Method, 16)
	r.StatusCode, _ = requestText(r.StatusCode, 8)
	if r.URL == "" && r.Method == "" && r.ParameterState == "notCaptured" && r.BodyState == "notCaptured" && !strings.EqualFold(span.Layer, "Http") && !strings.EqualFold(span.Layer, "RPCFramework") {
		return nil
	}
	return r
}

func EndpointLabel(name string) string {
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	label, _ := requestText(maskedText(name), 512)
	return label
}
