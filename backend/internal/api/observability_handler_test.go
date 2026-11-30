package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"k3s-ops/backend/internal/auth"
	"k3s-ops/backend/internal/skywalking"
	corev1 "k8s.io/api/core/v1"
)

func observationFixture(t *testing.T) (*Server, string) {
	t.Helper()
	s, token := scopeFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid query")
			return
		}
		data := map[string]any{}
		switch {
		case strings.Contains(req.Query, "getAllServices"):
			data["getAllServices"] = []any{map[string]any{"id": "cyan-id", "name": "test-b-cyan-api", "normal": true}, map[string]any{"id": "gold-id", "name": "test-b-gold-api", "normal": true}, map[string]any{"id": "other-env-id", "name": "test-a-cyan-api", "normal": true}}
		case strings.Contains(req.Query, "readNullableMetricsValue"):
			if strings.Contains(req.Query, "gold-api") || strings.Contains(req.Query, "test-a") {
				t.Error("queried unauthorized metrics")
			}
			for _, key := range []string{"v0_0", "v0_1", "v0_2"} {
				data[key] = map[string]any{"value": 0, "isEmptyValue": true}
			}
		case strings.Contains(req.Query, "readMetricsValues"):
			data["service_resp_time"] = map[string]any{"values": map[string]any{"values": []any{}}}
		case strings.Contains(req.Query, "execExpression"):
			data["percentiles"] = map[string]any{"type": "TIME_SERIES_VALUES", "results": []any{}}
		case strings.Contains(req.Query, "getServiceTopology"):
			data["getServiceTopology"] = map[string]any{"nodes": []any{map[string]any{"id": "cyan-id", "name": "test-b-cyan-api", "isReal": true}, map[string]any{"id": "gold-id", "name": "test-b-gold-api", "isReal": true}, map[string]any{"id": "db", "name": "private-shared-db", "isReal": false}}, "calls": []any{map[string]any{"id": "forbidden-edge", "source": "cyan-id", "target": "gold-id"}}}
		case strings.Contains(req.Query, "queryBasicTraces"):
			var condition map[string]any
			json.Unmarshal(req.Variables["c"], &condition)
			if condition["serviceId"] != "cyan-id" {
				t.Error("foreign trace list queried")
			}
			if condition["paging"].(map[string]any)["pageSize"] != float64(100) {
				t.Error("inconsistent trace pagination")
			}
			data["queryBasicTraces"] = map[string]any{"traces": []any{}}
		case strings.Contains(req.Query, "findEndpoint"):
			var service string
			json.Unmarshal(req.Variables["s"], &service)
			if service != "cyan-id" {
				t.Error("foreign endpoint directory queried")
			}
			data["findEndpoint"] = []any{map[string]any{"id": "cyan-endpoint", "name": "GET:/orders"}}
		case strings.Contains(req.Query, "getEndpointInfo"):
			info := func(id string) map[string]any {
				service := "cyan-id"
				if id == "foreign-endpoint" {
					service = "gold-id"
				}
				return map[string]any{"id": id, "name": "GET:/orders", "serviceId": service, "serviceName": "test-b-cyan-api"}
			}
			if len(req.Variables["id"]) > 0 {
				var id string
				json.Unmarshal(req.Variables["id"], &id)
				data["getEndpointInfo"] = info(id)
			} else {
				for _, m := range regexp.MustCompile(`(v[0-9]+):getEndpointInfo\(endpointId:("[^"\\]*(?:\\.[^"\\]*)*")\)`).FindAllStringSubmatch(req.Query, -1) {
					var id string
					json.Unmarshal([]byte(m[2]), &id)
					data[m[1]] = info(id)
				}
			}
		case strings.Contains(req.Query, "queryTrace"):
			var id string
			json.Unmarshal(req.Variables["id"], &id)
			name := "test-b-cyan-api"
			if id == "foreign-trace" {
				name = "test-b-gold-api"
			}
			data["queryTrace"] = map[string]any{"spans": []skywalking.Span{{TraceID: id, SegmentID: "allowed", SpanID: 0, ParentSpanID: -1, Service: name, Peer: "private-peer", Tags: []skywalking.KeyValue{{Key: "http.method", Value: "GET"}, {Key: "db.statement", Value: "sensitive-sql"}, {Key: "Authorization", Value: "private-token"}, {Key: "url", Value: "https://api.example/orders?orderId=1912345678901234567&token=private-param-token"}, {Key: "http.request.body", Value: `{"orderId":1912345678901234567,"password":"private-body-password"}`}}, Refs: []skywalking.SpanRef{{SegmentID: "hidden", SpanID: 0}}}, {TraceID: id, SegmentID: "hidden", SpanID: 0, ParentSpanID: -1, Service: "test-b-gold-api"}}}
		case strings.Contains(req.Query, "getAlarm"):
			data["getAlarm"] = map[string]any{"msgs": []skywalking.Alarm{{ID: "a", Name: "test-b-cyan-api", Message: "cyan latency", Start: 1792750000000}, {ID: "b", Name: "test-b-gold-api", Message: "private-gold-alarm", Start: 1792750000000}}}
		default:
			t.Error("unexpected query", req.Query)
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(upstream.Close)
	s.skywalking = skywalking.New(func() (string, error) { return upstream.URL, nil }, "Asia/Shanghai")
	return s, token
}
func TestObservationRespectsBusinessNamespaceAndPagePermissions(t *testing.T) {
	s, token := observationFixture(t)
	r := s.Router()
	for _, path := range []string{"/clusters/test/skywalking/services", "/clusters/test/skywalking/alarms", "/clusters/test/observability/overview"} {
		body := scopeCall(t, r, token, "GET", path, "", 200)
		for _, private := range []string{"gold-api", "test-a", "private-gold-alarm"} {
			if strings.Contains(body, private) {
				t.Fatalf("observation scope leak %s: %s", path, body)
			}
		}
	}
	body := scopeCall(t, r, token, "GET", "/clusters/test/skywalking/service?service=cyan-id", "", 200)
	if strings.Contains(body, "private-shared-db") || strings.Contains(body, "gold-api") || strings.Contains(body, "forbidden-edge") {
		t.Fatal("topology leaked", body)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&page=2", "", 200)
	for _, path := range []string{"/clusters/test/skywalking/service?service=gold-id", "/clusters/test/skywalking/traces?service=other-env-id", "/clusters/test/skywalking/trace?service=gold-id&traceId=x"} {
		scopeCall(t, r, token, "GET", path, "", 404)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/services?ns=test-a", "", 403)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/services?business=gold", "", 403)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/services?range=100d", "", 400)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&page=51", "", 400)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&minDuration=-1", "", 400)
	for _, cursor := range []string{"-1", "1000", "bad"} {
		scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&cursor="+cursor, "", 400)
	}
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "应用只读", Permissions: []string{"page.applications"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/services", "", 403)
	scopeCall(t, r, "", "GET", "/clusters/test/skywalking/services", "", 401)
}
func TestTraceRequiresActualMembershipAndRedactsOtherBusinesses(t *testing.T) {
	s, token := observationFixture(t)
	r := s.Router()
	body := scopeCall(t, r, token, "GET", "/clusters/test/skywalking/trace?service=cyan-id&traceId=shared-trace", "", 200)
	for _, private := range []string{"gold-api", "private-token", "private-param-token", "private-body-password", "sensitive-sql", "private-peer", "hidden"} {
		if strings.Contains(body, private) {
			t.Fatalf("trace leaked %s: %s", private, body)
		}
	}
	if !strings.Contains(body, `"redacted":true`) || !strings.Contains(body, "http.method") || !strings.Contains(body, `"request":`) || !strings.Contains(body, "1912345678901234567") {
		t.Fatal("trace not retained", body)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/trace?service=cyan-id&traceId=foreign-trace", "", 404)
}

func TestTraceEndpointFiltersRequireActualServiceMembership(t *testing.T) {
	s, token := observationFixture(t)
	r := s.Router()
	body := scopeCall(t, r, token, "GET", "/clusters/test/skywalking/endpoints?service=cyan-id", "", 200)
	if !strings.Contains(body, "cyan-endpoint") {
		t.Fatal(body)
	}
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/endpoints?service=gold-id", "", 404)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&endpoint=cyan-endpoint", "", 200)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/traces?service=cyan-id&endpoint=foreign-endpoint", "", 404)
	scopeCall(t, r, token, "GET", "/clusters/test/skywalking/endpoints?service=cyan-id&keyword="+strings.Repeat("a", 129), "", 400)
	scopeCall(t, r, "", "GET", "/clusters/test/skywalking/endpoints?service=cyan-id", "", 401)
}

func TestTraceRequestPayloadNeedsLogReadGrant(t *testing.T) {
	s, token := observationFixture(t)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "链路只读", Permissions: []string{"page.observability"}, Scope: &auth.DataScope{Businesses: []string{"cyan"}, Namespaces: []string{"test-b"}}}, false); err != nil {
		t.Fatal(err)
	}
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/skywalking/trace?service=cyan-id&traceId=shared-trace", "", 200)
	if strings.Contains(body, `"request":`) {
		t.Fatal("request payload returned without logs.read")
	}
}
func TestOAPFailureKeepsKubernetesInventoryButIsNeverHealthy(t *testing.T) {
	s, token := observationFixture(t)
	s.skywalking = skywalking.New(func() (string, error) { return "", fmt.Errorf("OAP offline") }, "Asia/Shanghai")
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/skywalking/services", "", 200)
	if !strings.Contains(body, `"available":false`) || !strings.Contains(body, "OAP offline") || !strings.Contains(body, "cyan-api") {
		t.Fatal(body)
	}
}
func TestAgentIdentityCollisionDoesNotCombineTenants(t *testing.T) {
	s, token := observationFixture(t)
	d, _ := s.cache.Deployments.Deployments("test-b").Get("gold-api")
	d.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "SW_AGENT_NAME", Value: "test-b-cyan-api"}}
	body := scopeCall(t, s.Router(), token, "GET", "/clusters/test/skywalking/services", "", 200)
	if strings.Contains(body, `"reporting":true`) {
		t.Fatal("ambiguous identity incorrectly associated", body)
	}
	scopeCall(t, s.Router(), token, "GET", "/clusters/test/skywalking/service?service=cyan-id", "", 404)
}

func TestEndpointMetricsValidateEveryRequestedMembershipAndGrant(t *testing.T) {
	s, token := observationFixture(t)
	r := s.Router()
	path := "/clusters/test/skywalking/endpoint-metrics?service=cyan-id"
	body := scopeCall(t, r, token, "POST", path, `{"endpoints":["cyan-endpoint"]}`, 200)
	if !strings.Contains(body, `"cyan-endpoint"`) || !strings.Contains(body, `"p95":null`) {
		t.Fatal(body)
	}
	scopeCall(t, r, token, "POST", path, `{"endpoints":["cyan-endpoint","foreign-endpoint"]}`, 404)
	scopeCall(t, r, token, "POST", path+"&ns=test-a", `{"endpoints":["cyan-endpoint"]}`, 403)
	scopeCall(t, r, token, "POST", "/clusters/test/skywalking/endpoint-metrics?service=gold-id", `{"endpoints":["foreign-endpoint"]}`, 404)
	for _, input := range []string{`{}`, `{"endpoints":[]}`, `{"endpoints":[""]}`, `{"endpoints":["cyan-endpoint","cyan-endpoint"]}`, `{"endpoints":["bad\nname"]}`} {
		scopeCall(t, r, token, "POST", path, input, 400)
	}
	ids := []string{}
	for i := 0; i < 21; i++ {
		ids = append(ids, fmt.Sprint(i))
	}
	payload, _ := json.Marshal(map[string]any{"endpoints": ids})
	scopeCall(t, r, token, "POST", path, string(payload), 400)
	scopeCall(t, r, "", "POST", path, `{"endpoints":["cyan-endpoint"]}`, 401)
	if err := s.auth.PutRole(auth.RoleDefinition{ID: "limited", Name: "应用只读", Permissions: []string{"page.applications"}}, false); err != nil {
		t.Fatal(err)
	}
	scopeCall(t, r, token, "POST", path, `{"endpoints":["cyan-endpoint"]}`, 403)
}
