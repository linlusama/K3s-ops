package skywalking

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func interfaceListFixture(t *testing.T, count int, entry func(int) (string, string, string)) *Client {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		json.NewDecoder(r.Body).Decode(&input)
		data := map[string]any{}
		if strings.Contains(input.Query, "queryBasicTraces") {
			var condition struct {
				Paging struct{ PageNum, PageSize int }
			}
			json.Unmarshal(input.Variables["c"], &condition)
			if condition.Paging.PageSize != 100 {
				t.Error("unexpected native page size")
			}
			rows := []BasicTrace{}
			for i := (condition.Paging.PageNum - 1) * condition.Paging.PageSize; i < condition.Paging.PageNum*condition.Paging.PageSize && i < count; i++ {
				rows = append(rows, BasicTrace{SegmentID: fmt.Sprint(i), TraceIDs: []string{fmt.Sprint(i)}, EndpointNames: []string{"misleading-internal-name"}, Duration: 99})
			}
			data["queryBasicTraces"] = map[string]any{"traces": rows}
		} else {
			if strings.Contains(input.Query, "tags") || strings.Contains(input.Query, "request") {
				t.Error("list fetched request payload")
			}
			for _, match := range regexp.MustCompile(`(v[0-9]+):queryTrace\(traceId:"([0-9]+)"`).FindAllStringSubmatch(input.Query, -1) {
				i, _ := strconv.Atoi(match[2])
				kind, layer, name := entry(i)
				data[match[1]] = map[string]any{"spans": []Span{{SegmentID: fmt.Sprint(i), SpanID: 0, ParentSpanID: -1, Type: kind, Layer: layer, Endpoint: name, Service: "dev-api"}, {SegmentID: fmt.Sprint(i), SpanID: 1, ParentSpanID: 0, Type: "Local", Layer: "Unknown", Endpoint: "internal-work", Service: "dev-api"}, {SegmentID: fmt.Sprint(i), SpanID: 0, ParentSpanID: -1, Type: "Entry", Layer: "Http", Endpoint: "/foreign", Service: "foreign-api"}}}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(upstream.Close)
	return New(func() (string, error) { return upstream.URL, nil }, "Asia/Shanghai")
}
func TestInterfaceTracePaginationFiltersRealEntryMetadataBeforePaging(t *testing.T) {
	c := interfaceListFixture(t, 130, func(i int) (string, string, string) {
		if i%3 != 0 {
			return "Local", "Http", "GET:/looks-like-an-api"
		}
		return "Entry", "Http", fmt.Sprintf("POST:/orders/%d", i)
	})
	condition := map[string]any{"queryDuration": Duration{}, "traceState": "ALL", "queryOrder": "BY_START_TIME"}
	zero := 0
	first, err := c.InterfaceTraces(context.Background(), condition, "dev-api", &zero, 1)
	if err != nil || len(first.Traces) != 20 || !first.HasMore || first.NextCursor == nil || *first.NextCursor != 60 {
		t.Fatal(first, err)
	}
	for i, row := range first.Traces {
		if row.SegmentID != fmt.Sprint(i*3) || len(row.EndpointNames) != 1 || row.EndpointNames[0] != fmt.Sprintf("POST:/orders/%d", i*3) {
			t.Fatal("internal/foreign span leaked", row)
		}
	}
	second, err := c.InterfaceTraces(context.Background(), condition, "dev-api", first.NextCursor, 2)
	if err != nil || len(second.Traces) != 20 || second.Traces[0].SegmentID != "60" || *second.NextCursor != 120 {
		t.Fatal(second, err)
	}
	last, err := c.InterfaceTraces(context.Background(), condition, "dev-api", second.NextCursor, 3)
	if err != nil || len(last.Traces) != 4 || last.HasMore || last.NextCursor != nil || last.ScanLimited {
		t.Fatal(last, err)
	}
	legacy, err := c.InterfaceTraces(context.Background(), condition, "dev-api", nil, 2)
	if err != nil || len(legacy.Traces) != 20 || legacy.Traces[0].SegmentID != "60" {
		t.Fatal("legacy page lookup inconsistent", legacy, err)
	}
}
func TestInterfaceTraceLayerIncludesRPCButExcludesLocalExitAndBackgroundEntries(t *testing.T) {
	kinds := [][3]string{{"Entry", "RPCFramework", "provider/com.app.OrderService.find(Long)"}, {"Entry", "Http", "GET:/health"}, {"Exit", "Http", "GET:/external"}, {"Local", "Unknown", "SpringCloudGateway/send"}, {"Entry", "Unknown", "xxl-job/execute"}, {"Entry", "Database", "Mysql/query"}, {"Entry", "Cache", "Redis/GET"}}
	c := interfaceListFixture(t, len(kinds), func(i int) (string, string, string) { v := kinds[i]; return v[0], v[1], v[2] })
	got, err := c.InterfaceTraces(context.Background(), map[string]any{}, "dev-api", nil, 1)
	if err != nil || len(got.Traces) != 2 || got.Traces[0].SegmentID != "0" || got.Traces[1].SegmentID != "1" {
		t.Fatal(got, err)
	}
}
func TestInterfaceTraceAllInternalWindowIsBoundedAndReportsScanLimit(t *testing.T) {
	c := interfaceListFixture(t, 1200, func(i int) (string, string, string) { return "Local", "Unknown", "SpringCloudGateway/send" })
	got, err := c.InterfaceTraces(context.Background(), map[string]any{}, "dev-api", nil, 1)
	if err != nil || len(got.Traces) != 0 || got.HasMore || !got.ScanLimited {
		t.Fatal(got, err)
	}
}
