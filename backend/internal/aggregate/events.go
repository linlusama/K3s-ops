package aggregate

import (
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
)

// EventSummary 事件摘要（events.k8s.io/v1 口径）。
type EventSummary struct {
	Type      string `json:"type"` // Normal / Warning
	Reason    string `json:"reason"`
	Note      string `json:"note,omitempty"`
	Kind      string `json:"kind,omitempty"` // regarding.kind
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"` // regarding.name
	Count     int32  `json:"count,omitempty"`
	LastSeen  string `json:"lastSeen"`         // RFC3339
	Source    string `json:"source,omitempty"` // reportingController
}

// EventTime 事件时间兜底链：series.lastObservedTime → lastTimestamp(core 兼容) → eventTime → creationTimestamp。
// events.k8s.io/v1 无 lastTimestamp 字段，这里保留链式结构以便未来混用 core 事件。
func EventTime(e *eventsv1.Event) time.Time {
	if e.Series != nil && !e.Series.LastObservedTime.IsZero() {
		return e.Series.LastObservedTime.Time
	}
	if !e.EventTime.IsZero() {
		return e.EventTime.Time
	}
	return e.CreationTimestamp.Time
}

// EventCount 事件次数：series.count 优先，否则 1。
func EventCount(e *eventsv1.Event) int32 {
	if e.Series != nil && e.Series.Count > 0 {
		return e.Series.Count
	}
	return 1
}

// SummarizeEvent 转摘要。
func SummarizeEvent(e *eventsv1.Event) EventSummary {
	return EventSummary{
		Type:      firstNonEmpty(e.Type, "Normal"),
		Reason:    e.Reason,
		Note:      truncate(e.Note, 300),
		Kind:      e.Regarding.Kind,
		Namespace: e.Regarding.Namespace,
		Name:      e.Regarding.Name,
		Count:     EventCount(e),
		LastSeen:  EventTime(e).UTC().Format(timeFormat),
		Source:    e.ReportingController,
	}
}

// SortEventsByLastSeen 倒序（最新在前）。
func SortEventsByLastSeen(evs []EventSummary) {
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].LastSeen > evs[j].LastSeen })
}

// TimelineBucket 按小时分桶最近 hours 小时的事件。
func TimelineBucket(events []*eventsv1.Event, hours int, now time.Time) []EventsTimelineHour {
	out := make([]EventsTimelineHour, 0, hours)
	start := now.Truncate(time.Hour).Add(-time.Duration(hours-1) * time.Hour)
	for i := 0; i < hours; i++ {
		out = append(out, EventsTimelineHour{HourStart: start.Add(time.Duration(i) * time.Hour).UTC().Format(timeFormat)})
	}
	idx := func(t time.Time) int {
		h := int(t.Truncate(time.Hour).Sub(start) / time.Hour)
		if h < 0 || h >= hours {
			return -1
		}
		return h
	}
	for _, e := range events {
		i := idx(EventTime(e))
		if i < 0 {
			continue
		}
		if e.Type == corev1.EventTypeWarning {
			out[i].Warning++
		} else {
			out[i].Normal++
		}
	}
	return out
}

// FilterEventsByNamespace 就地过滤命名空间（"" = 全部）。
func FilterEventsByNamespace(events []*eventsv1.Event, ns string) []*eventsv1.Event {
	if ns == "" {
		return events
	}
	var out []*eventsv1.Event
	for _, e := range events {
		if e.Regarding.Namespace == ns {
			out = append(out, e)
		}
	}
	return out
}

// EventsForTarget 过滤指向指定对象（或其关联 Pod）的事件。
// 优先 UID 匹配 regarding；退化为 kind+namespace+name。
func EventsForTarget(events []*eventsv1.Event, ns, kind, name string, podNames map[string]struct{}) []*eventsv1.Event {
	var out []*eventsv1.Event
	kindLower := lowercase(kind)
	for _, e := range events {
		r := e.Regarding
		if r.Namespace != ns && r.Namespace != "" {
			continue
		}
		if r.Kind == "Pod" {
			if _, ok := podNames[r.Name]; ok {
				out = append(out, e)
			}
			continue
		}
		if lowercase(r.Kind) == kindLower && r.Name == name {
			out = append(out, e)
		}
	}
	return out
}

func lowercase(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
