// Package jenkins Jenkins 适配器（设计文档 §5.3：显示 Job、构建状态；
// 触发发布由 Jenkins API 以配置凭据执行，平台只做统一编排与结果关联）。
// 凭据来自启动 flag（-jenkins-user/-jenkins-token），不落盘不日志；
// 未配置时 Enabled=false，相关 API 返回明确的"未配置"而不是伪装数据。
package jenkins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client Jenkins API 客户端。
type Client struct {
	BaseURL string
	User    string
	Token   string

	mu      sync.Mutex
	cache   []Job
	cacheAt time.Time
}

// New 构造；user/token 为空表示未启用。
func New(baseURL, user, token string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), User: user, Token: token}
}

// Enabled 是否已配置凭据。
func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" && c.User != "" && c.Token != "" }

// Job Jenkins 作业（folder 递归一层）。
type Job struct {
	Name      string `json:"name"` // 完整路径 SHOPAPP/job/XXX 形式转成 SHOPAPP/XXX
	FullName  string `json:"fullName"`
	URL       string `json:"url"`
	Color     string `json:"color"` // blue=成功 red=失败 notbuilt disabled abuilt(进行中)
	LastBuild *Build `json:"lastBuild,omitempty"`
	Jobs      []Job  `json:"jobs,omitempty"` // folder 子项
}

// Build 构建摘要。
type Build struct {
	Number    int64  `json:"number"`
	URL       string `json:"url"`
	Timestamp int64  `json:"timestamp"`
	Result    string `json:"result"` // SUCCESS/FAILURE/UNSTABLE/ABORTED/""（进行中）
	Duration  int64  `json:"duration"`
	Building  bool   `json:"building"`
}

func (c *Client) do(method, path string) (int, []byte, error) {
	req, err := http.NewRequest(method, c.BaseURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(c.User, c.Token)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

// tree 查询所有顶层与 folder 内一层的 job。
const jobTree = `jobs[name,url,color,lastBuild[number,url,timestamp,result,duration,building],jobs[name,url,color,lastBuild[number,url,timestamp,result,duration,building]]]`

// Jobs 列出作业（缓存 15s）。k8sOnly=true 时只返回名称含 "K8S" 的发布 Job
// （阶段4c：只同步 K8S 发布脚本，按应用关联，不搬构建历史）。
func (c *Client) Jobs(k8sOnly bool) ([]Job, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("Jenkins 未配置凭据（-jenkins-user/-jenkins-token）")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.cacheAt) < 15*time.Second && c.cache != nil {
		return filterJobs(c.cache, k8sOnly), nil
	}
	code, body, err := c.do("GET", "/api/json?tree="+url.QueryEscape(jobTree))
	if err != nil {
		return nil, fmt.Errorf("连接 Jenkins: %w", err)
	}
	if code != 200 {
		return nil, fmt.Errorf("Jenkins API %d（检查凭据）", code)
	}
	var root struct{ Jobs []Job }
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	flat := flatten(root.Jobs, "")
	c.cache, c.cacheAt = flat, time.Now()
	return filterJobs(flat, k8sOnly), nil
}

func filterJobs(jobs []Job, k8sOnly bool) []Job {
	out := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if !k8sOnly || strings.Contains(strings.ToUpper(j.Name), "K8S") {
			out = append(out, j)
		}
	}
	return out
}

// ParamDef 构建参数定义（渲染发布表单用）。
type ParamDef struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"` // StringParameterDefinition | ChoiceParameterDefinition | BooleanParameterDefinition
	DefaultValue string   `json:"defaultValue"`
	Description  string   `json:"description,omitempty"`
	Choices      []string `json:"choices,omitempty"`
}

// Params 拉取某 Job 的构建参数定义。
func (c *Client) Params(jobPath string) ([]ParamDef, error) {
	if !c.Enabled() {
		return nil, fmt.Errorf("Jenkins 未配置凭据")
	}
	apiPath := jobAPIPath(jobPath) + "/api/json?tree=" + url.QueryEscape(
		`property[parameterDefinitions[name,type,_class,description,defaultParameterValue[value],choices]]`)
	code, body, err := c.do("GET", apiPath)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("Jenkins API %d", code)
	}
	var root struct {
		Property []struct {
			ParameterDefinitions []struct {
				ParamDef
				Class                 string `json:"_class"`
				DefaultParameterValue struct {
					Value any `json:"value"`
				} `json:"defaultParameterValue"`
			} `json:"parameterDefinitions"`
		} `json:"property"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	out := make([]ParamDef, 0)
	positions := make(map[string]int)
	for _, p := range root.Property {
		for _, raw := range p.ParameterDefinitions {
			d := raw.ParamDef
			if d.Type == "" {
				d.Type = raw.Class
			}
			if strings.Contains(d.Type, "Password") {
				d.DefaultValue = ""
			} else if raw.DefaultParameterValue.Value != nil {
				d.DefaultValue = fmt.Sprint(raw.DefaultParameterValue.Value)
			}
			if d.Name == "" {
				continue
			}
			if i, exists := positions[d.Name]; exists {
				previous := out[i]
				// Prefer the full definition over Jenkins' duplicate string stub.
				if paramDefinitionScore(d) >= paramDefinitionScore(previous) {
					if d.Description == "" {
						d.Description = previous.Description
					}
					out[i] = d
				} else if previous.Description == "" {
					out[i].Description = d.Description
				}
			} else {
				positions[d.Name] = len(out)
				out = append(out, d)
			}
		}
	}
	return out, nil
}

func paramDefinitionScore(d ParamDef) int {
	score := 0
	if strings.Contains(d.Type, "Password") {
		score += 100
	}
	if len(d.Choices) > 0 {
		score += 20
	}
	if d.Type != "" && !strings.Contains(d.Type, "String") {
		score += 10
	}
	if d.Description != "" {
		score += 2
	}
	return score
}

// jobAPIPath "A/B" → "/job/A/job/B"。
func jobAPIPath(jobPath string) string {
	parts := strings.Split(jobPath, "/")
	var b strings.Builder
	for _, p := range parts {
		b.WriteString("/job/")
		b.WriteString(url.PathEscape(p))
	}
	return b.String()
}

func flatten(jobs []Job, prefix string) []Job {
	var out []Job
	for _, j := range jobs {
		full := j.Name
		if prefix != "" {
			full = prefix + "/" + j.Name
		}
		kids := j.Jobs
		j.Jobs = nil
		// folder（有子项）不进扁平列表，只递归子项
		if len(kids) > 0 {
			out = append(out, flatten(kids, full)...)
		} else {
			j.FullName = full
			out = append(out, j)
		}
	}
	return out
}

// StatusText 状态中文化。
func (j Job) StatusText() string {
	switch {
	case strings.HasPrefix(j.Color, "red"):
		return "失败"
	case strings.HasPrefix(j.Color, "blue"):
		if strings.HasSuffix(j.Color, "_anime") {
			return "构建中"
		}
		return "成功"
	case j.Color == "notbuilt" || j.Color == "notbuilt_anime":
		return "未构建"
	case j.Color == "disabled":
		return "已禁用"
	case strings.Contains(j.Color, "anime"):
		return "构建中"
	default:
		return "未知(" + j.Color + ")"
	}
}

type TriggerRejection struct{ Message string }

func (e *TriggerRejection) Error() string { return e.Message }
func Rejected(err error) bool             { var rejection *TriggerRejection; return errors.As(err, &rejection) }

// Trigger 触发构建（无参数）。
func (c *Client) Trigger(jobPath string) (string, error) {
	return c.postBuild(jobPath+"/build", nil)
}

// TriggerWithParams 参数化触发（buildWithParameters，form 编码）。
// params 为用户确认后的参数值（如 TARGET_ENV/IMAGE_VERSION）。
func (c *Client) TriggerWithParams(jobPath string, params map[string]string) (string, error) {
	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	return c.postBuild(jobPath+"/buildWithParameters", form)
}

func (c *Client) postBuild(apiSuffix string, form url.Values) (string, error) {
	if !c.Enabled() {
		return "", fmt.Errorf("Jenkins 未配置凭据")
	}
	apiPath := jobAPIPath(strings.Split(apiSuffix, "/build")[0]) + apiSuffix[len(strings.Split(apiSuffix, "/build")[0]):]
	apiPath = strings.TrimSuffix(apiPath, "/")
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest("POST", c.BaseURL+apiPath, body)
	if err != nil {
		return "", err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.SetBasicAuth(c.User, c.Token)
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("触发失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 201 || resp.StatusCode == 200 {
		return resp.Header.Get("Location"), nil
	}
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 400 && strings.Contains(string(raw), "parameter") {
		return "", &TriggerRejection{"该 Job 需要构建参数（请在发布面板填写参数）"}
	}
	if resp.StatusCode == 403 {
		return "", &TriggerRejection{"Jenkins 拒绝（403）：凭据可能无构建权限"}
	}
	if resp.StatusCode == 400 || resp.StatusCode == 401 || resp.StatusCode == 404 || resp.StatusCode == 405 {
		return "", &TriggerRejection{fmt.Sprintf("Jenkins 拒绝提交 HTTP %d", resp.StatusCode)}
	}
	return "", fmt.Errorf("触发失败 HTTP %d", resp.StatusCode)
}

// BuildInfo 单次构建状态（发布跟踪）。
type BuildInfo struct {
	Number    int64  `json:"number"`
	QueueID   int64  `json:"queueId"`
	Building  bool   `json:"building"`
	Result    string `json:"result"` // ""=进行中 SUCCESS/FAILURE/ABORTED
	Timestamp int64  `json:"timestamp"`
	Duration  int64  `json:"duration"`
	URL       string `json:"url"`
}

// Build 查询某构建。
func (c *Client) Build(jobPath string, number int64) (*BuildInfo, error) {
	code, body, err := c.do("GET", fmt.Sprintf("%s/%d/api/json", jobAPIPath(jobPath), number))
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("构建 #%d 查询 HTTP %d", number, code)
	}
	var b BuildInfo
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// QueueItem 查询队列项（触发后拿 executable 构建号）。
// queueURL 为触发返回的 Location（绝对或相对）。
func (c *Client) QueueItem(queueURL string) (blocked bool, why string, buildNumber int64, err error) {
	id, err := c.QueueID(queueURL)
	if err != nil {
		return false, "", 0, err
	}
	// Location commonly ends in '/'; request only the canonical path on our configured server.
	code, raw, err := c.do("GET", fmt.Sprintf("/queue/item/%d/api/json", id))
	if err != nil {
		return false, "", 0, err
	}
	if code != http.StatusOK {
		return false, "", 0, fmt.Errorf("Jenkins 队列查询 HTTP %d", code)
	}
	var q struct {
		Blocked    bool   `json:"blocked"`
		Why        string `json:"why"`
		Cancelled  bool   `json:"cancelled"`
		Executable struct {
			Number int64 `json:"number"`
		} `json:"executable"`
	}
	if err := json.Unmarshal(raw, &q); err != nil {
		return false, "", 0, err
	}
	if q.Cancelled {
		return false, "已取消", 0, nil
	}
	return q.Blocked, q.Why, q.Executable.Number, nil
}

// QueueID validates a Location against the configured Jenkins origin and context path.
func (c *Client) QueueID(location string) (int64, error) {
	base, baseErr := url.Parse(c.BaseURL)
	u, err := url.Parse(location)
	if baseErr != nil || err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return 0, fmt.Errorf("Jenkins 队列地址无效")
	}
	if (u.IsAbs() || u.Host != "") && (u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host)) {
		return 0, fmt.Errorf("Jenkins 队列地址与配置的服务不一致")
	}
	prefix := strings.TrimRight(base.Path, "/") + "/queue/item/"
	if !strings.HasPrefix(u.Path, prefix) {
		return 0, fmt.Errorf("Jenkins 队列路径无效")
	}
	idText := strings.TrimSuffix(strings.TrimPrefix(u.Path, prefix), "/")
	if idText == "" || strings.Trim(idText, "0123456789") != "" {
		return 0, fmt.Errorf("Jenkins 队列编号无效")
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("Jenkins 队列编号无效")
	}
	return id, nil
}

// BuildByQueueID recovers an expired queue item using its exact queueId, never lastBuild.
func (c *Client) BuildByQueueID(jobPath string, queueID int64) (*BuildInfo, error) {
	if queueID <= 0 {
		return nil, fmt.Errorf("Jenkins 队列编号无效")
	}
	const pageSize, maxPages = 100, 10
	for page := 0; page < maxPages; page++ {
		tree := fmt.Sprintf("builds[number,queueId,building,result,timestamp,duration]{%d,%d}", page*pageSize, (page+1)*pageSize)
		code, body, err := c.do("GET", jobAPIPath(jobPath)+"/api/json?tree="+url.QueryEscape(tree))
		if err != nil {
			return nil, err
		}
		if code != http.StatusOK {
			return nil, fmt.Errorf("Jenkins 构建历史查询 HTTP %d", code)
		}
		var history struct {
			Builds []BuildInfo `json:"builds"`
		}
		if err := json.Unmarshal(body, &history); err != nil {
			return nil, err
		}
		for _, b := range history.Builds {
			if b.QueueID == queueID && b.Number > 0 {
				return &b, nil
			}
		}
		if len(history.Builds) < pageSize {
			return nil, nil
		}
	}
	return nil, fmt.Errorf("最近 1000 次构建中未找到对应队列，请到 Jenkins 核对历史记录")
}

// Idle checks the live job, bypassing the dashboard cache before a mutation.
func (c *Client) jobState(job string) (*BuildInfo, bool, error) {
	code, body, err := c.do("GET", jobAPIPath(job)+"/api/json?tree="+url.QueryEscape("inQueue,lastBuild[number,building,result]"))
	if err != nil {
		return nil, false, err
	}
	if code != 200 {
		return nil, false, fmt.Errorf("检查 Jenkins 任务 HTTP %d", code)
	}
	var v struct {
		InQueue   bool       `json:"inQueue"`
		LastBuild *BuildInfo `json:"lastBuild"`
	}
	if err = json.Unmarshal(body, &v); err != nil {
		return nil, false, err
	}
	return v.LastBuild, v.InQueue, nil
}
func (c *Client) Idle(job string) error {
	b, q, e := c.jobState(job)
	if e != nil {
		return e
	}
	if q || b != nil && b.Building {
		return fmt.Errorf("该 Jenkins 任务正在排队或执行，请等待完成")
	}
	return nil
}
func (c *Client) IsLatestCompleted(job string, number int64) error {
	b, q, e := c.jobState(job)
	if e != nil {
		return e
	}
	if q || b == nil || b.Building || b.Number != number {
		return fmt.Errorf("已有其他 Jenkins 构建")
	}
	return nil
}

// RecoverSubmission finds a rollback request by its immutable platform ID after
// an uncertain POST. It never retries the POST and never guesses using lastBuild.
func (c *Client) RecoverSubmission(job, id string) (string, *BuildInfo, error) {
	type action struct {
		Parameters []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"parameters"`
	}
	match := func(actions []action) bool {
		for _, a := range actions {
			for _, p := range a.Parameters {
				if p.Name == "RELEASE_ID" && p.Value == id {
					return true
				}
			}
		}
		return false
	}
	code, body, err := c.do("GET", "/queue/api/json?tree="+url.QueryEscape("items[id,task[url],actions[parameters[name,value]]]"))
	if err == nil && code == 200 {
		var q struct {
			Items []struct {
				ID   int64 `json:"id"`
				Task struct {
					URL string `json:"url"`
				} `json:"task"`
				Actions []action `json:"actions"`
			} `json:"items"`
		}
		if err = json.Unmarshal(body, &q); err == nil {
			for _, i := range q.Items {
				if strings.TrimRight(i.Task.URL, "/") == c.BaseURL+jobAPIPath(job) && match(i.Actions) {
					return fmt.Sprintf("%s/queue/item/%d/", c.BaseURL, i.ID), nil, nil
				}
			}
		}
	}
	code, body, err = c.do("GET", jobAPIPath(job)+"/api/json?tree="+url.QueryEscape("builds[number,queueId,building,result,timestamp,duration,actions[parameters[name,value]]]{0,100}"))
	if err != nil {
		return "", nil, err
	}
	if code != 200 {
		return "", nil, fmt.Errorf("构建历史 HTTP %d", code)
	}
	var list struct {
		Builds []struct {
			BuildInfo
			Actions []action `json:"actions"`
		} `json:"builds"`
	}
	if err = json.Unmarshal(body, &list); err != nil {
		return "", nil, err
	}
	for _, b := range list.Builds {
		if match(b.Actions) {
			v := b.BuildInfo
			return "", &v, nil
		}
	}
	return "", nil, nil
}
