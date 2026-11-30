package skywalking

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPercentileSummariesUseLabelValuesAndNativeThroughput(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Query string `json:"query"`
		}
		json.NewDecoder(r.Body).Decode(&q)
		if !strings.Contains(q.Query, `avg(endpoint_percentile{p='95,99'})`) || !strings.Contains(q.Query, `endpointName:"/orders"`) || !strings.Contains(q.Query, `scope:Endpoint`) {
			t.Error("wrong metric scope", q.Query)
		}
		fmt.Fprint(w, `{"data":{"v0_0":{"value":15,"isEmptyValue":false},"v0_1":{"value":8,"isEmptyValue":false},"v0_2":{"value":9975,"isEmptyValue":false},"p0":{"type":"SINGLE_VALUE","error":null,"results":[{"metric":{"labels":[{"key":"p","value":"99"}]},"values":[{"id":null,"value":"28.75"}]},{"metric":{"labels":[{"key":"p","value":"95"}]},"values":[{"id":null,"value":"0"}]}]}}}`)
	}))
	defer upstream.Close()
	c := New(func() (string, error) { return upstream.URL, nil }, "Asia/Shanghai")
	data, err := c.EndpointMetrics(context.Background(), "dev-gateway", []Endpoint{{ID: "orders", Name: "/orders"}}, Duration{Step: "MINUTE"})
	if err != nil {
		t.Fatal(err)
	}
	m := data["orders"]
	if m.P95 == nil || *m.P95 != 0 || m.P99 == nil || *m.P99 != 28.75 || m.QPS == nil || *m.QPS != .25 || m.SuccessRate == nil || *m.SuccessRate != 99.75 {
		t.Fatalf("incorrect summary: %+v", m)
	}
}
func TestMissingPercentilesAndExpressionFailuresDoNotInventZero(t *testing.T) {
	for _, response := range []string{`{"type":"SINGLE_VALUE","results":[]}`, `{"type":"SINGLE_VALUE","error":"private error","results":[]}`, `{"type":"SINGLE_VALUE","results":[{"metric":{"labels":[{"key":"p","value":"95"}]},"values":[{"value":"NaN"}]}]}`} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"data":{"v0_0":{"value":60,"isEmptyValue":false},"p0":%s}}`, response)
		}))
		c := New(func() (string, error) { return upstream.URL, nil }, "Asia/Shanghai")
		data, err := c.MetricsFor(context.Background(), []string{"service"}, Duration{})
		m := data["service"]
		if m.P95 != nil || m.P99 != nil || m.Latency != nil || m.QPS == nil || *m.QPS != 1 {
			t.Fatalf("missing metrics fabricated: %+v", m)
		}
		if strings.Contains(response, "private error") && (err == nil || strings.Contains(err.Error(), "private")) {
			t.Fatal("expression failure not safely reported", err)
		}
		upstream.Close()
	}
}
func TestPercentileTrendsConvertMillisecondsAndKeepValidZero(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"percentiles":{"type":"TIME_SERIES_VALUES","results":[{"metric":{"labels":[{"key":"p","value":"95"}]},"values":[{"id":"1793779200000","value":"0"},{"id":"1793779260000","value":"-1"},{"id":"invalid","value":"9"}]},{"metric":{"labels":[{"key":"p","value":"99"}]},"values":[{"id":"1793779200000","value":"23.5"}]}]}}}`)
	}))
	defer upstream.Close()
	c := New(func() (string, error) { return upstream.URL, nil }, "Asia/Shanghai")
	points, err := c.PercentileTrends(context.Background(), "service", Duration{})
	if err != nil || len(points["service_p95"]) != 1 || points["service_p95"][0] != (Point{1793779200, 0}) || points["service_p99"][0][1] != 23.5 {
		t.Fatal(points, err)
	}
}

func TestLongMetricSeriesUseHourlyBucketsWithoutChangingTraceWindow(t *testing.T) {
	c := New(nil, "Asia/Shanghai")
	precise := Duration{Start: "2026-11-03 1724", End: "2026-11-04 1724", Step: "MINUTE"}
	got := c.metricDuration(precise)
	if got.Step != "HOUR" || got.Start != "2026-11-03 17" || got.End != "2026-11-04 17" || precise.Step != "MINUTE" {
		t.Fatal(got, precise)
	}
	short := Duration{Start: "2026-11-04 1124", End: "2026-11-04 1724", Step: "MINUTE"}
	if c.metricDuration(short) != short {
		t.Fatal("short metric precision lost")
	}
}
