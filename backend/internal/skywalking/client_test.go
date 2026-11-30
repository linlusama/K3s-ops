package skywalking

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowUsesOAPTimezoneAndCoarserLongRange(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 10, 23, 10, 21, 35, 0, time.UTC)
	got := Window(now, time.Hour, loc)
	if got.Start != "2026-10-23 1721" || got.End != "2026-10-23 1821" || got.Step != "MINUTE" {
		t.Fatalf("wrong OAP window: %+v", got)
	}
	if d := Window(now, 7*24*time.Hour, loc); d.Start != "2026-10-16 18" || d.Step != "HOUR" {
		t.Fatal(d)
	}
}
func TestQueryCoalescesPollingButDoesNotCacheGraphQLErrors(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(15 * time.Millisecond)
		if fail.Load() {
			fmt.Fprint(w, `{"data":{"partial":1},"errors":[{"message":"private storage failure"}]}`)
		} else {
			fmt.Fprint(w, `{"data":{"value":42}}`)
		}
	}))
	defer server.Close()
	client := New(func() (string, error) { return server.URL, nil }, "Asia/Shanghai")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out struct{ Value int }
			if err := client.Query(context.Background(), "query{fixed}", nil, &out); err != nil || out.Value != 42 {
				t.Errorf("query failed: %v %+v", err, out)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("polling was not coalesced: %d", calls.Load())
	}
	fail.Store(true)
	for i := 0; i < 2; i++ {
		var out any
		err := client.Query(context.Background(), "query{another}", nil, &out)
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("partial error treated as success or leaked: %v", err)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("failed response was cached", calls.Load())
	}
}
func TestMetricsKeepMissingSamplesDifferentFromZeroAndScaleSLA(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"v0_0":{"value":0,"isEmptyValue":false},"v0_1":{"value":0,"isEmptyValue":true},"v0_2":{"value":9988,"isEmptyValue":false}}}`)
	}))
	defer server.Close()
	client := New(func() (string, error) { return server.URL, nil }, "Asia/Shanghai")
	data, err := client.MetricsFor(context.Background(), []string{"dev-shopapp-gateway"}, Duration{Start: "x", End: "y", Step: "MINUTE"})
	if err != nil {
		t.Fatal(err)
	}
	m := data["dev-shopapp-gateway"]
	if m.CPM == nil || *m.CPM != 0 || m.Latency != nil || m.SuccessRate == nil || *m.SuccessRate != 99.88 {
		t.Fatalf("misleading metrics: %+v", m)
	}
}
func TestTrendTimesUseOAPTimezoneAndSkipEmptyValues(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"service_sla": map[string]any{"values": map[string]any{"values": []any{map[string]any{"id": "service_sla_202610231820_service.id", "value": 9990, "isEmptyValue": false}, map[string]any{"id": "service_sla_202610231821_service.id", "value": 0, "isEmptyValue": true}}}}}})
	}))
	defer server.Close()
	client := New(func() (string, error) { return server.URL, nil }, "Asia/Shanghai")
	d, err := client.Trends(context.Background(), "service", Duration{Step: "MINUTE"})
	if err != nil {
		t.Fatal(err)
	}
	want := float64(time.Date(2026, 10, 23, 10, 20, 0, 0, time.UTC).Unix())
	if p := d["service_sla"]; len(p) != 1 || p[0][0] != want || p[0][1] != 99.9 {
		t.Fatal(d)
	}
}
