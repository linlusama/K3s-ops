// Package skywalking contains bounded, read-only queries for the deployed OAP API.
package skywalking

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

type Duration struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Step  string `json:"step"`
}

// Window uses OAP's time zone, independently of the platform host's time zone.
func Window(now time.Time, span time.Duration, loc *time.Location) Duration {
	step, format := "MINUTE", "2006-01-02 1504"
	if span > 24*time.Hour {
		step, format = "HOUR", "2006-01-02 15"
	}
	return Duration{now.Add(-span).In(loc).Format(format), now.In(loc).Format(format), step}
}

type cachedQuery struct {
	body  json.RawMessage
	until time.Time
}
type pendingQuery struct {
	done chan struct{}
	body json.RawMessage
	err  error
}
type Client struct {
	Endpoint func() (string, error)
	Proxy    func(context.Context, []byte) ([]byte, error)
	HTTP     *http.Client
	Location *time.Location
	mu       sync.Mutex
	cache    map[string]cachedQuery
	pending  map[string]*pendingQuery
}

func New(endpoint func() (string, error), zone string) *Client {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.FixedZone("Asia/Shanghai", 8*3600)
	}
	return &Client{Endpoint: endpoint, HTTP: &http.Client{Timeout: 12 * time.Second}, Location: loc, cache: map[string]cachedQuery{}, pending: map[string]*pendingQuery{}}
}

// Query never accepts a query from a browser. The server supplies query documents.
// Brief caching and in-flight coalescing keep page polling from flooding OAP.
func (c *Client) Query(ctx context.Context, query string, variables any, out any) error {
	u, err := c.Endpoint()
	if err != nil {
		return err
	}
	request, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	key := u + string(request)
	c.mu.Lock()
	if hit, ok := c.cache[key]; ok && time.Now().Before(hit.until) {
		c.mu.Unlock()
		return json.Unmarshal(hit.body, out)
	}
	if hit, ok := c.pending[key]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-hit.done:
		}
		if hit.err != nil {
			return hit.err
		}
		return json.Unmarshal(hit.body, out)
	}
	pending := &pendingQuery{done: make(chan struct{})}
	c.pending[key] = pending
	c.mu.Unlock()
	body, err := c.fetch(ctx, u, request)
	c.mu.Lock()
	pending.body, pending.err = body, err
	if err == nil {
		if len(c.cache) >= 128 {
			for k, v := range c.cache {
				if time.Now().After(v.until) {
					delete(c.cache, k)
				}
			}
			if len(c.cache) >= 128 {
				c.cache = map[string]cachedQuery{}
			}
		}
		c.cache[key] = cachedQuery{body: body, until: time.Now().Add(15 * time.Second)}
	}
	delete(c.pending, key)
	close(pending.done)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

func (c *Client) fetch(ctx context.Context, base string, body []byte) (json.RawMessage, error) {
	var raw []byte
	var err error
	if strings.HasPrefix(base, "kubernetes://") {
		if c.Proxy == nil {
			return nil, fmt.Errorf("SkyWalking 集群查询通道未初始化")
		}
		raw, err = c.Proxy(ctx, body)
		if err != nil {
			return nil, fmt.Errorf("SkyWalking 集群查询失败，请检查 OAP 与服务代理权限")
		}
	} else {
		req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(base, "/")+"/graphql", bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("SkyWalking 地址配置不正确")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, fmt.Errorf("SkyWalking 暂时不可达，请检查 OAP 服务")
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("SkyWalking 查询失败（HTTP %d）", resp.StatusCode)
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	}
	if err != nil || len(raw) > 8<<20 {
		return nil, fmt.Errorf("SkyWalking 返回内容超过限制或读取失败")
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, fmt.Errorf("SkyWalking 返回了无效数据")
	}
	if len(envelope.Errors) > 0 || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return nil, fmt.Errorf("SkyWalking 查询未完成，请检查 OAP 查询服务与存储状态")
	}
	return envelope.Data, nil
}

type Service struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Normal bool   `json:"normal"`
}

func (c *Client) Services(ctx context.Context, d Duration) ([]Service, error) {
	var data struct {
		Services []Service `json:"getAllServices"`
	}
	err := c.Query(ctx, `query($d:Duration!){getAllServices(duration:$d){id name normal}}`, map[string]any{"d": d}, &data)
	return data.Services, err
}

type NullableValue struct {
	Value int64 `json:"value"`
	Empty bool  `json:"isEmptyValue"`
}
type Metrics struct {
	CPM         *float64 `json:"cpm"`
	Latency     *float64 `json:"latency"`
	SuccessRate *float64 `json:"successRate"`
	P95         *float64 `json:"p95"`
	P99         *float64 `json:"p99"`
	QPS         *float64 `json:"qps"`
}

func value(v NullableValue, divisor float64) *float64 {
	if v.Empty {
		return nil
	}
	f := float64(v.Value) / divisor
	return &f
}

// MetricsFor queries at most ten services per document, with three workers.
func (c *Client) MetricsFor(ctx context.Context, names []string, d Duration) (map[string]Metrics, error) {
	targets := make([]metricTarget, 0, len(names))
	for _, name := range names {
		targets = append(targets, metricTarget{Key: name, Service: name})
	}
	return c.metricsFor(ctx, targets, d)
}

type Point [2]float64

func (c *Client) Trends(ctx context.Context, name string, d Duration) (map[string][]Point, error) {
	d = c.metricDuration(d)
	query := `query($d:Duration!,$n:String!){`
	for _, metric := range []string{"service_cpm", "service_resp_time", "service_sla"} {
		query += fmt.Sprintf(`%s:readMetricsValues(condition:{name:%q,entity:{scope:Service,serviceName:$n,normal:true}},duration:$d){values{values{id value isEmptyValue}}}`, metric, metric)
	}
	query += "}"
	data := map[string]struct {
		Values struct {
			Values []struct {
				ID string `json:"id"`
				NullableValue
			} `json:"values"`
		} `json:"values"`
	}{}
	if err := c.Query(ctx, query, map[string]any{"d": d, "n": name}, &data); err != nil {
		return nil, err
	}
	out := map[string][]Point{}
	for metric, series := range data {
		out[metric] = []Point{}
		for _, p := range series.Values.Values {
			if p.Empty {
				continue
			}
			bucket := strings.TrimPrefix(p.ID, metric+"_")
			bucket = strings.SplitN(bucket, "_", 2)[0]
			format := "200601021504"
			if d.Step == "HOUR" {
				format = "2006010215"
			}
			ts, err := time.ParseInLocation(format, bucket, c.Location)
			if err != nil {
				continue
			}
			v := float64(p.Value)
			if metric == "service_sla" {
				v /= 100
			}
			out[metric] = append(out[metric], Point{float64(ts.Unix()), v})
		}
	}
	return out, nil
}

type BasicTrace struct {
	SegmentID     string   `json:"segmentId"`
	EndpointNames []string `json:"endpointNames"`
	Duration      int64    `json:"duration"`
	Start         string   `json:"start"`
	IsError       bool     `json:"isError"`
	TraceIDs      []string `json:"traceIds"`
}

type Endpoint struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ServiceID   string `json:"serviceId,omitempty"`
	ServiceName string `json:"serviceName,omitempty"`
}

func (c *Client) Endpoints(ctx context.Context, service string, d Duration, keyword string) ([]Endpoint, error) {
	var data struct {
		Endpoints []Endpoint `json:"findEndpoint"`
	}
	err := c.Query(ctx, `query($s:ID!,$d:Duration!,$k:String!){findEndpoint(serviceId:$s,keyword:$k,limit:200,duration:$d){id name}}`, map[string]any{"s": service, "d": d, "k": keyword}, &data)
	if data.Endpoints == nil {
		data.Endpoints = []Endpoint{}
	}
	return data.Endpoints, err
}

func (c *Client) EndpointInfo(ctx context.Context, id string) (Endpoint, error) {
	var data struct {
		Endpoint Endpoint `json:"getEndpointInfo"`
	}
	err := c.Query(ctx, `query($id:ID!){getEndpointInfo(endpointId:$id){id name serviceId serviceName}}`, map[string]any{"id": id}, &data)
	return data.Endpoint, err
}

func (c *Client) Traces(ctx context.Context, condition map[string]any) ([]BasicTrace, error) {
	var data struct {
		Result struct {
			Traces []BasicTrace `json:"traces"`
		} `json:"queryBasicTraces"`
	}
	err := c.Query(ctx, `query($c:TraceQueryCondition!){queryBasicTraces(condition:$c){traces{segmentId endpointNames duration start isError traceIds}}}`, map[string]any{"c": condition}, &data)
	if data.Result.Traces == nil {
		data.Result.Traces = []BasicTrace{}
	}
	return data.Result.Traces, err
}

type KeyValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}
type SpanRef struct {
	SegmentID string `json:"parentSegmentId"`
	SpanID    int    `json:"parentSpanId"`
}
type Span struct {
	TraceID      string        `json:"traceId"`
	SegmentID    string        `json:"segmentId"`
	SpanID       int           `json:"spanId"`
	ParentSpanID int           `json:"parentSpanId"`
	Refs         []SpanRef     `json:"refs"`
	Service      string        `json:"serviceCode"`
	Instance     string        `json:"serviceInstanceName"`
	Start        int64         `json:"startTime"`
	End          int64         `json:"endTime"`
	Endpoint     string        `json:"endpointName"`
	Type         string        `json:"type"`
	Peer         string        `json:"peer"`
	Component    string        `json:"component"`
	Layer        string        `json:"layer"`
	Error        bool          `json:"isError"`
	Tags         []KeyValue    `json:"tags"`
	Request      *TraceRequest `json:"request,omitempty"`
}

func (c *Client) Trace(ctx context.Context, id string, d Duration) ([]Span, error) {
	var data struct {
		Trace struct {
			Spans []Span `json:"spans"`
		} `json:"queryTrace"`
	}
	err := c.Query(ctx, `query($id:ID!,$d:Duration!){queryTrace(traceId:$id,duration:$d){spans{traceId segmentId spanId parentSpanId refs{parentSegmentId parentSpanId} serviceCode serviceInstanceName startTime endTime endpointName type peer component isError layer tags{key value}}}}`, map[string]any{"id": id, "d": d}, &data)
	return data.Trace.Spans, err
}

type TopologyNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Real bool   `json:"isReal"`
}
type TopologyCall struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
}
type Topology struct {
	Nodes []TopologyNode `json:"nodes"`
	Calls []TopologyCall `json:"calls"`
}

func (c *Client) Topology(ctx context.Context, id string, d Duration) (Topology, error) {
	var data struct {
		Topology Topology `json:"getServiceTopology"`
	}
	err := c.Query(ctx, `query($id:ID!,$d:Duration!){getServiceTopology(serviceId:$id,duration:$d){nodes{id name type isReal} calls{id source target}}}`, map[string]any{"id": id, "d": d}, &data)
	return data.Topology, err
}

type Alarm struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Message  string `json:"message"`
	Start    int64  `json:"startTime"`
	Recovery *int64 `json:"recoveryTime"`
	Scope    string `json:"scope"`
}

func (c *Client) Alarms(ctx context.Context, d Duration) ([]Alarm, error) {
	var data struct {
		Alarms struct {
			Messages []Alarm `json:"msgs"`
		} `json:"getAlarm"`
	}
	err := c.Query(ctx, `query($d:Duration!){getAlarm(duration:$d,scope:Service,paging:{pageNum:1,pageSize:100}){msgs{id name message startTime recoveryTime scope}}}`, map[string]any{"d": d}, &data)
	return data.Alarms.Messages, err
}
