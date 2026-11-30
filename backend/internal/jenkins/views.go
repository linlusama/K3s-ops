package jenkins

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"k3s-ops/backend/internal/jenkinsxml"
	"k3s-ops/backend/internal/pipelinelayout"
)

var environmentViews sync.Mutex

func (c *Client) JobURL(job string) string { return c.BaseURL + jobAPIPath(job) + "/" }
func (c *Client) EnsurePipelineFolder(job string) error {
	if !pipelinelayout.Valid(job) {
		return fmt.Errorf("Jenkins 业务目录或任务命名无效")
	}
	folder := strings.Split(job, "/")[0]
	config, exists, err := c.Config(folder)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("关联的 Jenkins 业务目录 %s 不存在", folder)
	}
	var root struct{ XMLName xml.Name }
	if xml.Unmarshal(jenkinsxml.Compatible(config), &root) != nil || root.XMLName.Local != "com.cloudbees.hudson.plugins.folder.Folder" {
		return fmt.Errorf("%s 不是可管理的 Jenkins 业务文件夹", folder)
	}
	return nil
}
func viewPath(job, namespace string) string {
	return jobAPIPath(strings.Split(job, "/")[0]) + "/view/" + url.PathEscape(pipelinelayout.View(namespace))
}
func (c *Client) EnsureEnvironmentView(job, namespace string) error {
	if !pipelinelayout.Valid(job) || !strings.HasPrefix(strings.Split(job, "/")[1], pipelinelayout.View(namespace)+"-") {
		return fmt.Errorf("任务与环境视图不匹配")
	}
	environmentViews.Lock()
	defer environmentViews.Unlock()
	path := viewPath(job, namespace)
	code, body, err := c.do("GET", path+"/config.xml")
	if err != nil {
		return err
	}
	if code == 200 {
		var root struct{ XMLName xml.Name }
		if xml.Unmarshal(jenkinsxml.Compatible(string(body)), &root) != nil || root.XMLName.Local != "hudson.model.ListView" {
			return fmt.Errorf("同名环境视图已存在，但不是列表视图")
		}
		return nil
	}
	if code != 404 {
		return fmt.Errorf("读取 Jenkins 环境视图 HTTP %d（需要对应目录的视图读取权限）", code)
	}
	name := pipelinelayout.View(namespace)
	content := `<hudson.model.ListView><name>` + name + `</name><description>K3s Ops · ` + namespace + `</description><filterExecutors>false</filterExecutors><filterQueue>false</filterQueue><properties class="hudson.model.View$PropertyList"/><jobNames><comparator class="hudson.util.CaseInsensitiveComparator"/></jobNames><includeRegex>^` + name + `-.*-K8S$</includeRegex><recurse>false</recurse><columns><hudson.views.StatusColumn/><hudson.views.WeatherColumn/><hudson.views.JobColumn/><hudson.views.LastSuccessColumn/><hudson.views.LastFailureColumn/><hudson.views.LastDurationColumn/><hudson.views.BuildButtonColumn/></columns><jobFilters/></hudson.model.ListView>`
	err = c.postConfig(jobAPIPath(strings.Split(job, "/")[0])+"/createView?name="+url.QueryEscape(name), content)
	if err != nil {
		if code, _, e := c.do("GET", path+"/config.xml"); e == nil && code == 200 {
			return nil
		}
		return fmt.Errorf("创建 Jenkins %s 视图失败，需要该业务目录的 View/Create 权限: %w", name, err)
	}
	return nil
}

// Existing hand-maintained views are preserved: add this job without replacing their filters or members.
func (c *Client) IncludeInEnvironmentView(job, namespace string) error {
	if !pipelinelayout.Valid(job) {
		return fmt.Errorf("任务路径无效")
	}
	path := viewPath(job, namespace)
	name := strings.Split(job, "/")[1]
	included := func() bool {
		code, body, err := c.do("GET", path+"/api/json?tree=jobs%5Bname%5D")
		if err != nil || code != 200 {
			return false
		}
		var v struct{ Jobs []struct{ Name string } }
		if json.Unmarshal(body, &v) != nil {
			return false
		}
		for _, j := range v.Jobs {
			if j.Name == name {
				return true
			}
		}
		return false
	}
	if included() {
		return nil
	}
	err := c.postConfig(path+"/addJobToView?name="+url.QueryEscape(name), "")
	if included() {
		return nil
	}
	if err != nil {
		return fmt.Errorf("将任务加入 %s 视图失败: %w", pipelinelayout.View(namespace), err)
	}
	return fmt.Errorf("Jenkins 任务已生成，但环境视图尚未包含任务，请检查 View/Configure 权限")
}
