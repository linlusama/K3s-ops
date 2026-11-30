// Package mcpbridge contains the unprivileged local Ops MCP adapter.
package mcpbridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

type Profile struct {
	Server     string `json:"server"`
	CAFile     string `json:"caFile,omitempty"`
	TokenFile  string `json:"tokenFile"`
	ProjectDir string `json:"projectDir,omitempty"`
}
type Client struct {
	base       string
	token      string
	HTTP       *http.Client
	ProjectDir string
}
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("Ops %d / %s: %s", e.Status, e.Code, e.Message) }
func DefaultProfile() string {
	if path := os.Getenv("OPS_MCP_PROFILE"); path != "" {
		return path
	}
	dir, e := os.UserConfigDir()
	if e != nil {
		return "ops-mcp-profile.json"
	}
	return filepath.Join(dir, "ops-mcp", "profile.json")
}
func ReadProfile(path string) (Profile, error) {
	var p Profile
	b, e := readPrivate(path)
	if e != nil {
		return p, fmt.Errorf("请先执行 ops-mcp login")
	}
	if json.Unmarshal(b, &p) != nil {
		return p, fmt.Errorf("本机 MCP 配置格式无效")
	}
	return p, nil
}
func readPrivate(path string) ([]byte, error) {
	f, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !f.Mode().IsRegular() || (runtime.GOOS != "windows" && f.Mode().Perm()&0077 != 0) {
		return nil, fmt.Errorf("凭据文件必须是本人可读的普通文件（chmod 600）")
	}
	return os.ReadFile(path)
}
func WritePrivate(path string, data []byte) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".ops-mcp-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = secureCredentialFile(f); e == nil {
		_, e = f.Write(data)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), path)
	}
	return e
}
func NewClient(p Profile, token string) (*Client, error) {
	u, e := url.Parse(p.Server)
	if e != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("Ops 地址必须是无账号、参数和路径的 HTTP 或 HTTPS 根地址")
	}
	if !regexp.MustCompile(`^ops_pat_[a-f0-9]{24}_[a-f0-9]{64}$`).MatchString(token) {
		return nil, fmt.Errorf("个人 Token 格式无效")
	}
	pool, e := x509.SystemCertPool()
	if e != nil {
		pool = x509.NewCertPool()
	}
	if u.Scheme == "https" && p.CAFile != "" {
		b, e := os.ReadFile(p.CAFile)
		if e != nil || !pool.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("无法读取有效的 Ops CA 证书")
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	return &Client{base: strings.TrimRight(p.Server, "/"), token: token, ProjectDir: p.ProjectDir, HTTP: &http.Client{Timeout: 60 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func FromProfile(path string) (*Client, error) {
	p, e := ReadProfile(path)
	if e != nil {
		return nil, e
	}
	b, e := readPrivate(p.TokenFile)
	if e != nil {
		return nil, fmt.Errorf("无法读取本人的 Token 文件")
	}
	return NewClient(p, strings.TrimSpace(string(b)))
}
func (c *Client) Call(ctx context.Context, method, path string, query url.Values, input any) (map[string]any, error) {
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.ContainsAny(path, "?#\\") {
		return nil, fmt.Errorf("工具请求路径无效")
	}
	status, _, b, err := c.request(ctx, method, "/api/v1/automation"+path, query, input)
	if err != nil {
		return nil, err
	}
	out, err := apiData(status, b)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(out, &data); err != nil || data == nil {
		return nil, fmt.Errorf("Ops 响应没有有效数据")
	}
	return data, nil
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, input any) (int, string, []byte, error) {
	var body io.Reader
	if input != nil {
		b, e := json.Marshal(input)
		if e != nil {
			return 0, "", nil, e
		}
		body = bytes.NewReader(b)
	}
	endpoint := c.base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		return 0, "", nil, fmt.Errorf("无法创建 Ops 请求")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-Ops-MCP-Client", "ops-mcp")
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.HTTP.Do(req)
	if e != nil {
		return 0, "", nil, fmt.Errorf("连接 Ops 失败，请执行 ops-mcp doctor 检查地址、网络及接入配置")
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if e != nil {
		return 0, "", nil, fmt.Errorf("读取 Ops 响应失败")
	}
	if len(b) > 1024*1024 {
		return 0, "", nil, fmt.Errorf("结果超过 1MiB，请缩小查询范围")
	}
	if c.token != "" {
		b = bytes.ReplaceAll(b, []byte(c.token), []byte("[REDACTED]"))
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), b, nil
}

func apiData(status int, raw []byte) (json.RawMessage, error) {
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code    int    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, fmt.Errorf("Ops 返回非协议响应（HTTP %d）", status)
	}
	if status < 200 || status >= 300 {
		return nil, &APIError{status, envelope.Error.Type, envelope.Error.Message}
	}
	if envelope.Data == nil {
		return nil, fmt.Errorf("Ops 响应没有有效数据")
	}
	return envelope.Data, nil
}
