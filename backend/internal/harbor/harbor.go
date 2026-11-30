// Package harbor Harbor 镜像仓库适配器（浏览 projects → repositories → tags）。
// 凭据来自环境变量（K3SOPS_HARBOR_URL/USER/PASS）；未配置时 Enabled=false 并降级提示。
package harbor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Client Harbor API v2 客户端。
type Client struct {
	BaseURL string
	user    string
	pass    string
}

// New 从环境变量构建。
func New() *Client {
	return &Client{
		BaseURL: strings.TrimRight(os.Getenv("K3SOPS_HARBOR_URL"), "/"),
		user:    os.Getenv("K3SOPS_HARBOR_USER"),
		pass:    os.Getenv("K3SOPS_HARBOR_PASS"),
	}
}

// Enabled 是否已配置。
func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" && c.user != "" }

func (c *Client) get(path string, q url.Values, out any) error {
	if !c.Enabled() {
		return fmt.Errorf("Harbor 未配置凭据（K3SOPS_HARBOR_URL/USER/PASS）")
	}
	if q == nil {
		q = url.Values{}
	}
	req, err := http.NewRequest("GET", c.BaseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.user, c.pass)
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Harbor HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Project Harbor 项目。
type Project struct {
	Name string `json:"name"`
	ID   int64  `json:"project_id"`
}

// Projects 列出项目。
func (c *Client) Projects() ([]Project, error) {
	return listPages[Project](c, "/api/v2.0/projects", nil)
}

// Repository 镜像仓库。
type Repository struct {
	Name       string `json:"name"`
	PullCount  int64  `json:"pull_count"`
	TagsCount  int64  `json:"artifact_count"`
	UpdateTime string `json:"update_time"`
}

// Repositories 列出项目下的镜像仓库（name 需 URL 编码）。
func (c *Client) Repositories(project string) ([]Repository, error) {
	return listPages[Repository](c, "/api/v2.0/projects/"+url.PathEscape(project)+"/repositories", nil)
}

// Artifact 镜像版本。
type Artifact struct {
	Digest string `json:"digest"`
	Tags   []struct {
		Name     string `json:"name"`
		PullTime string `json:"pull_time"`
		PushTime string `json:"push_time"`
	} `json:"tags"`
	PullTime string `json:"pull_time"`
	PushTime string `json:"push_time"`
	Size     int64  `json:"size"`
}

// Artifacts 列出镜像的 tags（repo 形如 project/repo）。
func (c *Client) Artifacts(repo string) ([]Artifact, error) {
	project, name, ok := strings.Cut(repo, "/")
	if !ok || project == "" || name == "" {
		return nil, fmt.Errorf("镜像路径需为 project/repository")
	}
	path := "/api/v2.0/projects/" + url.PathEscape(project) + "/repositories/" + url.PathEscape(url.PathEscape(name)) + "/artifacts"
	return listPages[Artifact](c, path, url.Values{"with_tag": {"true"}, "sort": {"-push_time"}})
}

// Harbor caps pages at 100. Fetch every page so current images and older tags remain discoverable.
func listPages[T any](c *Client, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("page_size", "100")
	out := make([]T, 0)
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var items []T
		if err := c.get(path, q, &items); err != nil {
			return nil, err
		}
		out = append(out, items...)
		if len(items) < 100 {
			return out, nil
		}
	}
}

// ArtifactAt resolves a tag or digest immediately before an operation.
func (c *Client) ArtifactAt(repo, reference string) (*Artifact, error) {
	project, name, ok := strings.Cut(repo, "/")
	if !ok || project == "" || name == "" {
		return nil, fmt.Errorf("镜像仓库无效")
	}
	path := "/api/v2.0/projects/" + url.PathEscape(project) + "/repositories/" + url.PathEscape(url.PathEscape(name)) + "/artifacts/" + url.PathEscape(reference)
	var a Artifact
	if err := c.get(path, nil, &a); err != nil {
		return nil, err
	}
	return &a, nil
}
