package logquery

import (
	"testing"
	"time"
)

func TestCustomWindowUsesInstantsAndExclusiveEnd(t *testing.T) {
	now := time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)
	w, err := ParseTimeWindow("custom", "2026-10-27T15:00:00+08:00", "2026-10-27T15:30:00+08:00", now)
	if err != nil {
		t.Fatal(err)
	}
	if !w.ContainsLine("2026-10-27T07:00:00Z beginning") || w.ContainsLine("2026-10-27T06:59:59Z old") || w.ContainsLine("2026-10-27T07:30:00Z end") || !w.AfterEnd("2026-10-27T07:30:00Z end") {
		t.Fatal("custom time bounds incorrect")
	}
	if w.ContainsLine("application clock 2026-10-27 07:15:00") {
		t.Fatal("untrusted application timestamp used")
	}
}
func TestTimeWindowValidationAndRelativeRanges(t *testing.T) {
	now := time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)
	for _, mode := range []string{"5m", "15m", "30m", "1h", "6h", "24h", "7d", "all", ""} {
		w, e := ParseTimeWindow(mode, "", "", now)
		if e != nil {
			t.Fatal(mode, e)
		}
		if mode != "all" && mode != "" && (w.Start == nil || w.Seconds < 1) {
			t.Fatal("relative range not bounded")
		}
	}
	for _, input := range [][3]string{{"custom", "", ""}, {"custom", "2026-10-27T07:30:00Z", "2026-10-27T07:00:00Z"}, {"custom", "2026-10-27T07:00:00Z", "2026-10-28T00:00:00Z"}, {"custom", "2026-10-01T00:00:00Z", "2026-10-27T00:00:00Z"}, {"1h", "2026-10-27T07:00:00Z", ""}, {"100d", "", ""}} {
		if _, err := ParseTimeWindow(input[0], input[1], input[2], now); err == nil {
			t.Fatal("invalid range accepted", input)
		}
	}
}
