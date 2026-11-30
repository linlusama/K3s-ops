// Package nacos Nacos 配置中心适配器（设计文档 §5.3：1.4.1/2.5.3 配置浏览与发布）。
// 凭据来自环境变量（K3SOPS_NACOS*_URL/USER/PASS），仅驻内存；
// 发布走平台任务状态机（diff 预览→执行→审计），失败可回滚旧内容。
package nacos

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Instance 一个 Nacos 实例的连接配置。
type Instance struct {
	ID      string `json:"id"`      // nacos-1 | nacos-2
	Version string `json:"version"` // 1.4.1 | 2.5.3
	BaseURL string `json:"url"`     // https://nacos.example.com/nacos
	Console string `json:"console"` // 浏览器控制台地址
	user    string
	pass    string

	mu      sync.Mutex
	token   string
	tokenAt time.Time
}

// Registry 实例集合。
type Registry struct{ Instances []*Instance }

type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("Nacos HTTP %d", e.StatusCode) }

// NewRegistry 按环境变量构建；无凭据的实例不注册。
func NewRegistry() *Registry {
	r := &Registry{}
	add := func(id, ver, urlEnv string) {
		base := envOr(urlEnv, "")
		user := envOr("K3SOPS_"+idUpper(id)+"_USER", "")
		pass := envOr("K3SOPS_"+idUpper(id)+"_PASS", "")
		if base == "" || user == "" || pass == "" {
			return
		}
		r.Instances = append(r.Instances, &Instance{ID: id, Version: ver, BaseURL: strings.TrimRight(base, "/"), Console: strings.TrimRight(base, "/") + "/index.html", user: user, pass: pass})
	}
	add("nacos1", "1.4.1", "K3SOPS_NACOS1_URL")
	add("nacos2", "2.5.3", "K3SOPS_NACOS2_URL")
	add("nacos-dev", "2.5.3", "K3SOPS_NACOS_DEV_URL")
	return r
}

func NewInstance(id, version, base, user, pass string) *Instance {
	return &Instance{ID: id, Version: version, BaseURL: strings.TrimRight(base, "/"), user: user, pass: pass}
}

type NamingInstance struct {
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Healthy bool   `json:"healthy"`
	Enabled bool   `json:"enabled"`
}

func (i *Instance) NamingInstances(tenant, group, service string) ([]NamingInstance, error) {
	body, err := i.get("/v1/ns/instance/list", url.Values{"namespaceId": {tenant}, "groupName": {group}, "serviceName": {service}, "healthyOnly": {"false"}})
	if err != nil {
		return nil, err
	}
	var result struct {
		Hosts []NamingInstance `json:"hosts"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return result.Hosts, nil
}

func idUpper(id string) string {
	return strings.ToUpper(strings.Join(strings.Split(id, "-"), "_"))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Get 按 ID 取实例。
func (r *Registry) Get(id string) (*Instance, error) {
	for _, i := range r.Instances {
		if i.ID == id {
			return i, nil
		}
	}
	return nil, fmt.Errorf("Nacos 实例 %s 未配置（环境变量 K3SOPS_%s_*）", id, idUpper(id))
}

// login 获取 accessToken（缓存 15 分钟，Nacos token 默认 18000s）。
func (i *Instance) login() (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.token != "" && time.Since(i.tokenAt) < 15*time.Minute {
		return i.token, nil
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(i.BaseURL+"/v1/auth/login", "application/x-www-form-urlencoded",
		strings.NewReader(url.Values{"username": {i.user}, "password": {i.pass}}.Encode()))
	if err != nil {
		return "", fmt.Errorf("登录 Nacos: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("登录 Nacos HTTP %d", resp.StatusCode)
	}
	var r struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.AccessToken == "" {
		return "", fmt.Errorf("登录响应异常（检查账号密码）")
	}
	i.token, i.tokenAt = r.AccessToken, time.Now()
	return i.token, nil
}

func (i *Instance) get(path string, q url.Values) ([]byte, error) {
	return i.getContext(context.Background(), path, q)
}

func (i *Instance) getContext(ctx context.Context, path string, q url.Values) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tok, err := i.login()
	if err != nil {
		return nil, err
	}
	q.Set("accessToken", tok)
	req, err := http.NewRequestWithContext(ctx, "GET", i.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("Nacos 请求地址无效")
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// url.Error includes the token-bearing query string. Keep it private.
		return nil, fmt.Errorf("无法连接 Nacos")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, &HTTPError{StatusCode: resp.StatusCode}
	}
	return body, nil
}

// Namespace Nacos 命名空间。
type Namespace struct {
	NamespaceID string `json:"namespaceId"`
	Name        string `json:"namespaceName"`
	Description string `json:"namespaceDesc,omitempty"`
}

// Namespaces 列出命名空间（1.4.1 与 2.5.3 的字段名差异兼容）。
func (i *Instance) Namespaces() ([]Namespace, error) {
	return i.namespacesContext(context.Background())
}

func (i *Instance) namespacesContext(ctx context.Context) ([]Namespace, error) {
	body, err := i.getContext(ctx, "/v1/console/namespaces", url.Values{})
	if err != nil {
		return nil, err
	}
	var r struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	var out []Namespace
	for _, m := range r.Data {
		id := str(m, "namespace", "namespaceId", "tenant")
		name := str(m, "namespaceShowName", "name", "namespaceName")
		if id == "" {
			continue
		}
		out = append(out, Namespace{NamespaceID: id, Name: name, Description: str(m, "namespaceDesc", "description")})
	}
	return out, nil
}

// ConfigItem 配置条目。
type ConfigItem struct {
	DataID  string `json:"dataId"`
	Group   string `json:"group"`
	Tenant  string `json:"tenant,omitempty"`
	AppName string `json:"appName,omitempty"`
	Type    string `json:"type,omitempty"`
}

// ListConfigs 分页列出配置（search=blur 全量分页）。
func (i *Instance) ListConfigs(tenant string, page, size int) ([]ConfigItem, int, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	q := url.Values{"search": {"blur"}, "dataId": {""}, "group": {""}, "pageNo": {fmt.Sprint(page)}, "pageSize": {fmt.Sprint(size)}}
	if tenant != "" {
		q.Set("tenant", tenant)
	}
	body, err := i.get("/v1/cs/configs", q)
	if err != nil {
		return nil, 0, err
	}
	var r struct {
		TotalCount int          `json:"totalCount"`
		PageItems  []ConfigItem `json:"pageItems"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, 0, err
	}
	return r.PageItems, r.TotalCount, nil
}

// GetConfig 读单个配置内容。
// 注意版本差异：1.4.1 带 show=all 返回 JSON 元数据包装（含 content 字段），
// 直接不带 show 则返回纯文本但 group 必须精确；2.5.3 两者均返回纯文本。
// 统一策略：不带 show 拿纯文本；若拿到的仍是 JSON 包装（个别版本行为），解包提取 content。
func (i *Instance) GetConfig(tenant, group, dataID string) (string, error) {
	return i.GetConfigContext(context.Background(), tenant, group, dataID)
}

func (i *Instance) GetConfigContext(ctx context.Context, tenant, group, dataID string) (string, error) {
	q := url.Values{"dataId": {dataID}, "group": {group}}
	if tenant != "" {
		q.Set("tenant", tenant)
	}
	body, err := i.getContext(ctx, "/v1/cs/configs", q)
	if err != nil {
		return "", err
	}
	content := string(body)
	// 检测 JSON 包装并解包（1.4.1 show=all 风格：{"dataId":..,"content":".."}）
	if strings.HasPrefix(strings.TrimSpace(content), "{") {
		var wrap struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(body, &wrap) == nil && wrap.Content != "" {
			return wrap.Content, nil
		}
	}
	return content, nil
}

// Publish 发布配置（写操作，由平台任务引擎调用）。
func (i *Instance) Publish(tenant, group, dataID, content, configType string) error {
	tok, err := i.login()
	if err != nil {
		return err
	}
	form := url.Values{
		"dataId": {dataID}, "group": {group}, "content": {content},
		"type": {configType}, "accessToken": {tok},
	}
	if tenant != "" {
		form.Set("tenant", tenant)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(i.BaseURL+"/v1/cs/configs", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("发布: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(strings.ToLower(string(body)), "true") {
		return fmt.Errorf("Nacos 发布失败 HTTP %d", resp.StatusCode)
	}
	return nil
}

func (i *Instance) DeleteConfig(tenant, group, dataID string) error {
	token, err := i.login()
	if err != nil {
		return err
	}
	q := url.Values{"tenant": {tenant}, "group": {group}, "dataId": {dataID}, "accessToken": {token}}
	request, _ := http.NewRequest(http.MethodDelete, i.BaseURL+"/v1/cs/configs?"+q.Encode(), nil)
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("删除 Nacos 配置失败")
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
	if response.StatusCode != 200 || strings.TrimSpace(string(body)) != "true" {
		return fmt.Errorf("删除 Nacos 配置失败 HTTP %d", response.StatusCode)
	}
	return nil
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
