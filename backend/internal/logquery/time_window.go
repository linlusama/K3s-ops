package logquery

import (
	"fmt"
	"strings"
	"time"
)

type TimeWindow struct {
	Range   string     `json:"range"`
	Start   *time.Time `json:"start,omitempty"`
	End     *time.Time `json:"end,omitempty"`
	Seconds int64      `json:"-"`
}

// Blank ranges preserve existing API clients. Explicit bounds use UTC instants,
// while relative windows are resolved once for all containers in a query.
func ParseTimeWindow(mode, start, end string, now time.Time) (TimeWindow, error) {
	w := TimeWindow{Range: mode}
	if mode == "" {
		mode = "all"
		w.Range = mode
	}
	spans := map[string]time.Duration{"5m": 5 * time.Minute, "15m": 15 * time.Minute, "30m": 30 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}
	if mode != "custom" {
		if start != "" || end != "" {
			return w, fmt.Errorf("自定义起止时间须选择 custom 时间范围")
		}
		if mode == "all" {
			return w, nil
		}
		d, ok := spans[mode]
		if !ok {
			return w, fmt.Errorf("日志时间范围取值 5m|15m|30m|1h|6h|24h|7d|all|custom")
		}
		t := now.Add(-d).UTC()
		w.Start = &t
		w.Seconds = int64(d.Seconds())
		return w, nil
	}
	a, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return w, fmt.Errorf("请选择有效的日志开始时间")
	}
	b, err := time.Parse(time.RFC3339Nano, end)
	if err != nil {
		return w, fmt.Errorf("请选择有效的日志结束时间")
	}
	if !a.Before(b) {
		return w, fmt.Errorf("日志开始时间必须早于结束时间")
	}
	if b.After(now.Add(5 * time.Second)) {
		return w, fmt.Errorf("日志结束时间不能晚于当前时间")
	}
	if b.Sub(a) > 7*24*time.Hour {
		return w, fmt.Errorf("单次日志查询的时间跨度不能超过 7 天")
	}
	a = a.UTC()
	b = b.UTC()
	w.Start = &a
	w.End = &b
	return w, nil
}

// Container timestamps are authoritative; application-written timestamps may
// use different clocks, formats, or time zones. Bounds are [start, end).
func (w TimeWindow) ContainsLine(line string) bool {
	if w.Start == nil && w.End == nil {
		return true
	}
	ts, _, ok := strings.Cut(line, " ")
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return false
	}
	return (w.Start == nil || !t.Before(*w.Start)) && (w.End == nil || t.Before(*w.End))
}
func (w TimeWindow) AfterEnd(line string) bool {
	if w.End == nil {
		return false
	}
	ts, _, ok := strings.Cut(line, " ")
	if !ok {
		return false
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	return err == nil && !t.Before(*w.End)
}
