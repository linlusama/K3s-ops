package jenkins

import (
	"encoding/xml"
	"fmt"
	"k3s-ops/backend/internal/jenkinsxml"
	"time"
)

func samePipelineDefinition(a, b string) bool {
	type definition struct {
		Description string `xml:"description"`
		DisplayName string `xml:"displayName"`
		Disabled    bool   `xml:"disabled"`
		Definition  struct {
			Script  string `xml:"script"`
			Sandbox bool   `xml:"sandbox"`
		} `xml:"definition"`
	}
	var x, y definition
	return xml.Unmarshal(jenkinsxml.Compatible(a), &x) == nil && xml.Unmarshal(jenkinsxml.Compatible(b), &y) == nil && x.Definition.Sandbox && y.Definition.Sandbox && x == y
}

// UpdatePipelineConfig uses compare-before-write and confirms the exact script.
// Jenkins has no conditional config.xml POST; the application serializes its own
// updates and preserves a private backup before this boundary.
func (c *Client) UpdatePipelineConfig(job, previous, next string) error {
	_, err := c.UpdatePipelineConfigSnapshot(job, previous, next)
	return err
}

// Return the exact normalized readback for a later compare-before-restore.
func (c *Client) UpdatePipelineConfigSnapshot(job, previous, next string) (string, error) {
	if !validPipelineItem(job) {
		return "", fmt.Errorf("流水线目录无效")
	}
	current, exists, err := c.Config(job)
	if err != nil || !exists {
		return "", fmt.Errorf("无法读取当前 Jenkins 流水线")
	}
	if current != previous {
		return "", fmt.Errorf("Jenkins 流水线已变化，请重新核对配置")
	}
	err = c.postConfig(jobAPIPath(job)+"/config.xml", string(jenkinsxml.Compatible(next)))
	actual, exists, readErr := c.Config(job)
	if readErr == nil && exists && samePipelineDefinition(actual, next) {
		c.mu.Lock()
		c.cacheAt = time.Time{}
		c.mu.Unlock()
		return actual, nil
	}
	if err != nil {
		return "", fmt.Errorf("流水线配置提交结果待核对：%w", err)
	}
	return "", fmt.Errorf("Jenkins 配置读回不一致，未触发发布")
}
