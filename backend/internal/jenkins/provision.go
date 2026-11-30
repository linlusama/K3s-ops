package jenkins

import (
	"bytes"
	"fmt"
	"io"
	"k3s-ops/backend/internal/pipelinelayout"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Config reads a named job without following an untrusted redirect.
func (c *Client) Config(job string) (string, bool, error) {
	code, b, err := c.do("GET", jobAPIPath(job)+"/config.xml")
	// One retry is safe for this read. Never replay a job creation or build POST.
	if err != nil || code == 401 || code == 502 || code == 503 {
		code, b, err = c.do("GET", jobAPIPath(job)+"/config.xml")
	}
	if err != nil {
		return "", false, err
	}
	if code == 404 {
		return "", false, nil
	}
	if code != 200 {
		return "", false, fmt.Errorf("读取 Jenkins 配置 HTTP %d", code)
	}
	return string(b), true, nil
}
func (c *Client) postConfig(path, content string) error {
	req, err := http.NewRequest("POST", c.BaseURL+path, strings.NewReader(content))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/xml; charset=UTF-8")
	req.SetBasicAuth(c.User, c.Token)
	resp, err := (&http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return fmt.Errorf("Jenkins 配置提交结果待核对: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return fmt.Errorf("Jenkins 创建任务 HTTP %d（需要任务创建权限；不会覆盖同名任务）", resp.StatusCode)
	}
	c.mu.Lock()
	c.cacheAt = time.Time{}
	c.mu.Unlock()
	return nil
}
func (c *Client) EnsureManagedFolder() error {
	config, exists, err := c.Config("K3S-PLATFORM")
	if err != nil {
		return err
	}
	if exists {
		if !strings.Contains(config, "com.cloudbees.hudson.plugins.folder.Folder") {
			return fmt.Errorf("K3S-PLATFORM 已存在且不是 Jenkins 文件夹")
		}
		return nil
	}
	err = c.postConfig("/createItem?name=K3S-PLATFORM", `<com.cloudbees.hudson.plugins.folder.Folder><description>K3s Ops 应用部署向导管理的流水线</description></com.cloudbees.hudson.plugins.folder.Folder>`)
	if err != nil {
		config, exists, e := c.Config("K3S-PLATFORM")
		if e == nil && exists && strings.Contains(config, "com.cloudbees.hudson.plugins.folder.Folder") {
			return nil
		}
	}
	return err
}
func (c *Client) CreateManagedPipeline(job, config string) error {
	parts := strings.Split(job, "/")
	if len(parts) != 2 || (parts[0] != "K3S-PLATFORM" && !pipelinelayout.Valid(job)) || parts[1] == "" || strings.ContainsAny(parts[1], "?#\\") {
		return fmt.Errorf("只能在已关联的业务目录创建符合环境命名规则的托管任务")
	}
	if _, exists, err := c.Config(job); err != nil {
		return err
	} else if exists {
		return fmt.Errorf("Jenkins 同名任务已存在，请使用新的应用名称")
	}
	return c.postConfig(jobAPIPath(parts[0])+"/createItem?name="+url.QueryEscape(parts[1]), config)
}
func (c *Client) ValidatePipeline(script string) error {
	req, _ := http.NewRequest("POST", c.BaseURL+"/pipeline-model-converter/validate", bytes.NewBufferString(url.Values{"jenkinsfile": {script}}.Encode()))
	req.SetBasicAuth(c.User, c.Token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Jenkinsfile successfully validated") {
		return fmt.Errorf("Jenkinsfile 校验未通过: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}
