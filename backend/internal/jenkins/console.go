package jenkins

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type ConsoleChunk struct {
	Text  string `json:"text"`
	Start int64  `json:"start"`
	Next  int64  `json:"next"`
	More  bool   `json:"more"`
}

// Use plain consoleText byte offsets. Jenkins progressiveText offsets refer to
// annotated raw logs and cannot safely be advanced after truncating a response.
// A Range-capable server seeks directly; older Jenkins versions are streamed
// and skipped without buffering the prefix. No browser-supplied URL is used.
func (c *Client) Console(ctx context.Context, job string, number, start int64) (ConsoleChunk, error) {
	out := ConsoleChunk{Start: start, Next: start}
	if !c.Enabled() || !validReadJob(job) || number < 1 || start < 0 || start > 64<<20 {
		return out, fmt.Errorf("日志任务、构建号或偏移无效")
	}
	const limit = 256 << 10
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s%s/%d/consoleText", c.BaseURL, jobAPIPath(job), number), nil)
	if err != nil {
		return out, err
	}
	req.SetBasicAuth(c.User, c.Token)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+limit))
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("Jenkins 日志暂不可达")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return out, nil
	}
	if res.StatusCode != 200 && res.StatusCode != 206 {
		return out, fmt.Errorf("Jenkins 日志读取 HTTP %d，构建可能已被清理或连接账号无权读取", res.StatusCode)
	}
	if res.StatusCode == 200 && start > 0 {
		_, err = io.CopyN(io.Discard, res.Body, start)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return out, fmt.Errorf("日志偏移读取失败")
		}
	}
	if res.StatusCode == 206 {
		prefix := "bytes " + strconv.FormatInt(start, 10) + "-"
		if !strings.HasPrefix(res.Header.Get("Content-Range"), prefix) {
			return out, fmt.Errorf("Jenkins 日志范围不一致，请重新加载")
		}
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return out, fmt.Errorf("Jenkins 日志读取中断，请重试")
	}
	used := len(raw)
	if used > limit {
		out.More = true
		used = limit
		for used > limit-4 && !utf8.Valid(raw[:used]) {
			used--
		}
	}
	// Prefer complete lines so timestamps and redaction patterns remain together.
	if out.More {
		if n := strings.LastIndexByte(string(raw[:used]), '\n'); n > used/2 {
			used = n + 1
		}
	}
	out.Next = start + int64(used)
	out.Text = strings.ToValidUTF8(string(raw[:used]), "�")
	return out, nil
}
