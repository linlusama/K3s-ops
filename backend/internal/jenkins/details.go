package jenkins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Only display-safe release coordinates are retained. Password and arbitrary
// application parameters never enter release history or browser defaults.
func ReleaseParameters(values map[string]string) map[string]string {
	out := map[string]string{}
	for _, key := range []string{"ACTION", "GIT_BRANCH", "BRANCH", "SECONDARY_BRANCH", "FRONTEND_NODE_VERSION", "TEST_ENV", "TARGET_ENV", "IMAGE_VERSION", "IMAGE_REFERENCE", "BASELINE_VERSION", "REPLICAS", "mode"} {
		if value, ok := values[key]; ok && len(value) <= 2048 && !strings.ContainsAny(value, "\r\n\x00") {
			out[key] = value
		}
	}
	return out
}
func Branch(values map[string]string) string {
	for _, key := range []string{"GIT_BRANCH", "BRANCH"} {
		if value := strings.TrimSpace(values[key]); value != "" {
			return value
		}
	}
	return ""
}

type BuildDetails struct {
	BuildInfo
	Parameters map[string]string `json:"parameters"`
	Actor      string            `json:"actor"`
	CheckOnly  bool              `json:"-"`
}

const buildDetailsFields = "number,queueId,building,result,timestamp,duration,actions[parameters[name,value],causes[userId,userName]]"

type jenkinsBuild struct {
	BuildInfo
	Actions []struct {
		Parameters []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"parameters"`
		Causes []struct {
			ID   string `json:"userId"`
			Name string `json:"userName"`
		} `json:"causes"`
	} `json:"actions"`
}

// Reading existing jobs also supports production Docker and nested folder jobs.
// Keep the stricter managed-pipeline validator for mutations such as deletion.
func validReadJob(job string) bool {
	if len(job) == 0 || len(job) > 1024 || strings.ContainsAny(job, "\\:?#%\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(job, "/") {
		if strings.TrimSpace(part) == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (c *Client) Details(ctx context.Context, job string, number int64) (*BuildDetails, error) {
	if !c.Enabled() || !validReadJob(job) || number < 0 {
		return nil, fmt.Errorf("Jenkins 任务或构建号无效")
	}
	part := "lastBuild"
	if number > 0 {
		part = strconv.FormatInt(number, 10)
	}
	path := jobAPIPath(job) + "/" + part + "/api/json?tree=" + url.QueryEscape(buildDetailsFields)
	var body jenkinsBuild
	if err := c.readBuildJSON(ctx, path, &body); err != nil {
		return nil, err
	}
	if body.Number <= 0 || number > 0 && body.Number != number {
		return nil, fmt.Errorf("Jenkins 构建详情无效")
	}
	out := body.details(c.JobURL(job))
	return &out, nil
}

func (c *Client) BuildHistory(ctx context.Context, job string, limit int) ([]BuildDetails, error) {
	if !c.Enabled() || !validReadJob(job) || limit < 1 || limit > 100 {
		return nil, fmt.Errorf("Jenkins 任务或历史读取范围无效")
	}
	tree := fmt.Sprintf("builds[%s]{0,%d}", buildDetailsFields, limit)
	path := jobAPIPath(job) + "/api/json?tree=" + url.QueryEscape(tree)
	var body struct {
		Builds []jenkinsBuild `json:"builds"`
	}
	if err := c.readBuildJSON(ctx, path, &body); err != nil {
		return nil, err
	}
	if body.Builds == nil {
		return nil, fmt.Errorf("Jenkins 构建历史未返回列表")
	}
	out := make([]BuildDetails, 0, min(len(body.Builds), limit))
	for _, row := range body.Builds[:min(len(body.Builds), limit)] {
		if row.Number > 0 && row.Timestamp > 0 {
			out = append(out, row.details(c.JobURL(job)))
		}
	}
	return out, nil
}

func (c *Client) readBuildJSON(ctx context.Context, path string, target any) error {
	request, err := http.NewRequestWithContext(ctx, "GET", c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	request.SetBasicAuth(c.User, c.Token)
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("Jenkins 构建历史暂不可达")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return fmt.Errorf("Jenkins 构建记录读取 HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, target) != nil {
		return fmt.Errorf("Jenkins 构建记录无效")
	}
	return nil
}

func (body jenkinsBuild) details(jobURL string) BuildDetails {
	body.URL = jobURL + strconv.FormatInt(body.Number, 10) + "/"
	values := map[string]string{}
	who := ""
	for _, action := range body.Actions {
		for _, p := range action.Parameters {
			switch value := p.Value.(type) {
			case string:
				values[p.Name] = value
			case bool:
				values[p.Name] = strconv.FormatBool(value)
			case float64:
				values[p.Name] = strconv.FormatFloat(value, 'f', -1, 64)
			}
		}
		for _, cause := range action.Causes {
			if who == "" {
				who = cause.Name
				if who == "" {
					who = cause.ID
				}
			}
		}
	}
	return BuildDetails{BuildInfo: body.BuildInfo, Parameters: ReleaseParameters(values), Actor: who, CheckOnly: strings.EqualFold(values["CHECK_ONLY"], "true")}
}
