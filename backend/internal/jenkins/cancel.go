package jenkins

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type Cancellation struct {
	Number   int64
	QueueURL string
	Stopped  bool
	Detail   string
}

// CancelExecution only targets this persisted submission. Never use lastBuild
// to choose a build to stop: another user may already have started a newer one.
func (c *Client) CancelExecution(job, queue string, number int64, requestID string) (Cancellation, error) {
	result := Cancellation{Number: number, QueueURL: queue, Detail: "正在确认 Jenkins 已停止"}
	if !c.Enabled() || job == "" {
		return result, fmt.Errorf("Jenkins 连接或任务路径无效")
	}
	for _, part := range strings.Split(job, "/") {
		if part == "" || part == "." || part == ".." {
			return result, fmt.Errorf("Jenkins 任务路径无效")
		}
	}
	if result.Number == 0 && result.QueueURL == "" {
		if requestID == "" {
			return result, fmt.Errorf("缺少本次提交编号，无法安全定位构建")
		}
		q, b, err := c.RecoverSubmission(job, requestID)
		if err != nil {
			return result, err
		}
		result.QueueURL = q
		if b != nil {
			result.Number = b.Number
		}
		if result.Number == 0 && q == "" {
			return result, fmt.Errorf("尚未定位本次提交，继续核对后再停止；不会停止其他构建")
		}
	}
	var queueID int64
	if result.QueueURL != "" {
		var err error
		queueID, err = c.QueueID(result.QueueURL)
		if err != nil {
			return result, err
		}
	}
	if result.Number == 0 {
		path := fmt.Sprintf("/queue/item/%d/api/json", queueID)
		code, raw, err := c.do("GET", path)
		if err != nil {
			return result, err
		}
		if code == http.StatusOK {
			var q struct {
				Cancelled bool `json:"cancelled"`
				Task      struct {
					URL string `json:"url"`
				} `json:"task"`
				Executable struct {
					Number int64 `json:"number"`
				} `json:"executable"`
			}
			if err = json.Unmarshal(raw, &q); err != nil {
				return result, err
			}
			if q.Cancelled {
				result.Stopped = true
				result.Detail = "Jenkins 排队已取消"
				return result, nil
			}
			if q.Executable.Number > 0 {
				result.Number = q.Executable.Number
			} else {
				// The queue is global, so verify its job before sending a mutation.
				if strings.TrimRight(q.Task.URL, "/") != c.BaseURL+jobAPIPath(job) {
					return result, fmt.Errorf("队列不属于本次应用，未发送取消请求")
				}
				if err = c.postStop(fmt.Sprintf("/queue/cancelItem?id=%d", queueID)); err != nil {
					return result, err
				}
				_, why, n, readErr := c.QueueItem(result.QueueURL)
				if readErr == nil && why == "已取消" {
					result.Stopped = true
					result.Detail = "Jenkins 排队已取消"
					return result, nil
				}
				// It may have entered an executor while the cancel POST was in flight.
				if n > 0 {
					result.Number = n
				} else {
					return result, nil
				}
			}
		} else if code != http.StatusNotFound {
			return result, fmt.Errorf("读取 Jenkins 队列 HTTP %d", code)
		}
		if result.Number == 0 {
			build, err := c.BuildByQueueID(job, queueID)
			if err != nil {
				return result, err
			}
			if build == nil {
				// Disappeared queue + no matching build + no running/queued job is
				// safe to release. Any unrelated active build keeps the lock intact.
				if err = c.Idle(job); err != nil {
					return result, err
				}
				result.Stopped = true
				result.Detail = "本次队列已结束，Jenkins 无执行中的构建"
				return result, nil
			}
			result.Number = build.Number
		}
	}
	build, err := c.Build(job, result.Number)
	if err != nil {
		return result, err
	}
	if build.Number != result.Number || queueID > 0 && build.QueueID != queueID {
		return result, fmt.Errorf("构建与本次发布记录不一致，未停止其他构建")
	}
	if build.Building {
		if err = c.postStop(fmt.Sprintf("%s/%d/stop", jobAPIPath(job), result.Number)); err != nil {
			return result, err
		}
		build, err = c.Build(job, result.Number)
		if err != nil {
			return result, err
		}
	}
	if !build.Building && build.Result != "" {
		result.Stopped = true
		result.Detail = fmt.Sprintf("Jenkins #%d 已结束（%s），已取消后续运行验证", result.Number, build.Result)
	}
	return result, nil
}

func (c *Client) postStop(path string) error {
	req, err := http.NewRequest("POST", c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.User, c.Token)
	// Jenkins stop/cancel endpoints normally redirect; never forward credentials.
	client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("停止请求结果待确认：%w", err)
	}
	defer resp.Body.Close()
	if !(resp.StatusCode >= 200 && resp.StatusCode < 300) && resp.StatusCode != 302 && resp.StatusCode != 303 {
		return fmt.Errorf("Jenkins 拒绝停止 HTTP %d（需要取消构建权限）", resp.StatusCode)
	}
	c.mu.Lock()
	c.cacheAt = time.Time{}
	c.mu.Unlock()
	return nil
}
