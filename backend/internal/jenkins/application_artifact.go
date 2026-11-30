package jenkins

import (
	"encoding/json"
	"fmt"
)

type ApplicationArtifact struct {
	Image      string `json:"image"`
	Tag        string `json:"tag"`
	Commit     string `json:"commit"`
	Branch     string `json:"branch"`
	ReleaseID  string `json:"releaseId"`
	Repository string `json:"repository"`
}

func (c *Client) ApplicationArtifact(job string, number int64) (*ApplicationArtifact, error) {
	if number < 1 {
		return nil, fmt.Errorf("构建号无效")
	}
	code, body, err := c.do("GET", fmt.Sprintf("%s/%d/artifact/k3s-ops-release.json", jobAPIPath(job), number))
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("构建镜像记录 HTTP %d", code)
	}
	var a ApplicationArtifact
	if len(body) > 65536 || json.Unmarshal(body, &a) != nil {
		return nil, fmt.Errorf("构建镜像记录格式无效")
	}
	return &a, nil
}
