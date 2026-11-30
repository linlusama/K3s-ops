package jenkins

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"k3s-ops/backend/internal/jenkinsxml"
	"k3s-ops/backend/internal/pipelinelayout"
)

var legacyPipelineName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

func validPipelineItem(job string) bool {
	parts := strings.Split(job, "/")
	return pipelinelayout.Valid(job) || len(parts) == 2 && parts[0] == "K3S-PLATFORM" && legacyPipelineName.MatchString(parts[1])
}

// DeletePipeline only removes the exact disabled leaf pipeline whose snapshot
// the caller has backed up and validated. It never deletes folders or retries a
// mutation. An uncertain response is resolved by reading the item back.
func (c *Client) DeletePipeline(job, previous string) error {
	var expected struct {
		XMLName  xml.Name
		Disabled bool `xml:"disabled"`
	}
	if !validPipelineItem(job) || xml.Unmarshal(jenkinsxml.Compatible(previous), &expected) != nil || expected.XMLName.Local != "flow-definition" || !expected.Disabled {
		return fmt.Errorf("仅允许清理已停用并核对归属的专属流水线")
	}
	current, exists, err := c.Config(job)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if current != previous {
		return fmt.Errorf("Jenkins 流水线已变化，未删除，请重新核对")
	}
	if err := c.Idle(job); err != nil {
		return err
	}
	// Check again after the queue/build read to reject concurrent re-enabling.
	if current, exists, err = c.Config(job); err != nil || !exists || current != previous {
		return fmt.Errorf("Jenkins 流水线状态发生变化，未提交删除")
	}
	req, err := http.NewRequest("POST", c.BaseURL+jobAPIPath(job)+"/doDelete", nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.User, c.Token)
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, postErr := client.Do(req)
	status := 0
	if response != nil {
		status = response.StatusCode
		io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
		response.Body.Close()
	}
	_, exists, readErr := c.Config(job)
	if readErr == nil && !exists {
		c.mu.Lock()
		c.cacheAt = time.Time{}
		c.mu.Unlock()
		return nil
	}
	if status == http.StatusForbidden || status == http.StatusUnauthorized {
		return fmt.Errorf("清理 Jenkins 流水线需要该任务的 Item/Delete 权限（HTTP %d）；任务保持停用，可修复权限后重新删除应用", status)
	}
	if postErr != nil || readErr != nil {
		return fmt.Errorf("Jenkins 删除结果暂未确认，请刷新核对后重试；未重复提交删除")
	}
	return fmt.Errorf("Jenkins 流水线尚未确认删除（HTTP %d），请核对任务状态", status)
}
