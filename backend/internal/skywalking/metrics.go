package skywalking

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OAP limits metric series to 500 minute buckets. Keep trace search windows
// precise while using hourly metric buckets for a 24-hour observation window.
func (c *Client) metricDuration(d Duration) Duration {
	if d.Step != "MINUTE" {
		return d
	}
	start, a := time.ParseInLocation("2006-01-02 1504", d.Start, c.Location)
	end, b := time.ParseInLocation("2006-01-02 1504", d.End, c.Location)
	if a == nil && b == nil && end.Sub(start) > 500*time.Minute {
		return Duration{Start: start.Format("2006-01-02 15"), End: end.Format("2006-01-02 15"), Step: "HOUR"}
	}
	return d
}

type expressionResult struct {
	Type    string `json:"type"`
	Error   string `json:"error"`
	Results []struct {
		Metric struct {
			Labels []KeyValue `json:"labels"`
		} `json:"metric"`
		Values []struct {
			ID    *string `json:"id"`
			Value *string `json:"value"`
		} `json:"values"`
	} `json:"results"`
}

func expressionNumber(raw *string) *float64 {
	if raw == nil {
		return nil
	}
	n, err := strconv.ParseFloat(*raw, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return nil
	}
	return &n
}

func percentileLabel(labels []KeyValue) string {
	for _, label := range labels {
		if label.Key == "p" && (label.Value == "95" || label.Value == "99") {
			return label.Value
		}
	}
	return ""
}

type metricTarget struct{ Key, Service, Endpoint string }

// These are OAP metrics, independent of the number of sampled traces currently
// displayed. Percentile summaries are averages of the selected time buckets,
// not a percentile recomputed from an average or a page of trace samples.
func (c *Client) metricsFor(ctx context.Context, targets []metricTarget, d Duration) (map[string]Metrics, error) {
	d = c.metricDuration(d)
	result := map[string]Metrics{}
	var mu sync.Mutex
	var firstErr error
	var workers sync.WaitGroup
	sem := make(chan struct{}, 3)
	for start := 0; start < len(targets); start += 10 {
		end := start + 10
		if end > len(targets) {
			end = len(targets)
		}
		batch := targets[start:end]
		workers.Add(1)
		go func() {
			defer workers.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				mu.Lock()
				firstErr = ctx.Err()
				mu.Unlock()
				return
			}
			defer func() { <-sem }()
			var query strings.Builder
			query.WriteString(`query($d:Duration!){`)
			for i, target := range batch {
				name, _ := json.Marshal(target.Service)
				prefix := "service"
				entity := fmt.Sprintf(`{scope:Service,serviceName:%s,normal:true}`, name)
				if target.Endpoint != "" {
					endpoint, _ := json.Marshal(target.Endpoint)
					prefix = "endpoint"
					entity = fmt.Sprintf(`{scope:Endpoint,serviceName:%s,endpointName:%s,normal:true}`, name, endpoint)
				}
				for j, metric := range []string{prefix + "_cpm", prefix + "_resp_time", prefix + "_sla"} {
					fmt.Fprintf(&query, `v%d_%d:readNullableMetricsValue(condition:{name:%q,entity:%s},duration:$d){value isEmptyValue}`, i, j, metric, entity)
				}
				fmt.Fprintf(&query, `p%d:execExpression(expression:%q,entity:%s,duration:$d){type error results{metric{labels{key value}} values{id value}}}`, i, "avg("+prefix+"_percentile{p='95,99'})", entity)
			}
			query.WriteString("}")
			data := map[string]json.RawMessage{}
			err := c.Query(ctx, query.String(), map[string]any{"d": d}, &data)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			for i, target := range batch {
				scalar := func(index int, divisor float64) *float64 {
					raw := data[fmt.Sprintf("v%d_%d", i, index)]
					if len(raw) == 0 || string(raw) == "null" {
						return nil
					}
					var v NullableValue
					if json.Unmarshal(raw, &v) != nil {
						return nil
					}
					return value(v, divisor)
				}
				m := Metrics{CPM: scalar(0, 1), Latency: scalar(1, 1), SuccessRate: scalar(2, 100)}
				if m.CPM != nil {
					qps := *m.CPM / 60
					m.QPS = &qps
				}
				var pct expressionResult
				if raw := data[fmt.Sprintf("p%d", i)]; len(raw) > 0 && json.Unmarshal(raw, &pct) == nil {
					if pct.Error != "" {
						if firstErr == nil {
							firstErr = fmt.Errorf("分位耗时指标暂不可用")
						}
					}
					if pct.Error == "" && pct.Type == "SINGLE_VALUE" {
						for _, series := range pct.Results {
							if len(series.Values) != 1 {
								continue
							}
							n := expressionNumber(series.Values[0].Value)
							switch percentileLabel(series.Metric.Labels) {
							case "95":
								m.P95 = n
							case "99":
								m.P99 = n
							}
						}
					}
				}
				result[target.Key] = m
			}
		}()
	}
	workers.Wait()
	return result, firstErr
}

func (c *Client) EndpointMetrics(ctx context.Context, service string, endpoints []Endpoint, d Duration) (map[string]Metrics, error) {
	targets := make([]metricTarget, 0, len(endpoints))
	for _, e := range endpoints {
		targets = append(targets, metricTarget{Key: e.ID, Service: service, Endpoint: e.Name})
	}
	return c.metricsFor(ctx, targets, d)
}

func (c *Client) PercentileTrends(ctx context.Context, service string, d Duration) (map[string][]Point, error) {
	d = c.metricDuration(d)
	var data struct {
		Values expressionResult `json:"percentiles"`
	}
	err := c.Query(ctx, `query($d:Duration!,$n:String!){percentiles:execExpression(expression:"service_percentile{p='95,99'}",entity:{scope:Service,serviceName:$n,normal:true},duration:$d){type error results{metric{labels{key value}} values{id value}}}}`, map[string]any{"d": d, "n": service}, &data)
	if err != nil {
		return nil, err
	}
	if data.Values.Error != "" {
		return nil, fmt.Errorf("分位耗时趋势暂不可用")
	}
	out := map[string][]Point{"service_p95": {}, "service_p99": {}}
	if data.Values.Type != "TIME_SERIES_VALUES" {
		return out, nil
	}
	for _, series := range data.Values.Results {
		label := percentileLabel(series.Metric.Labels)
		if label == "" {
			continue
		}
		key := "service_p" + label
		for _, point := range series.Values {
			n := expressionNumber(point.Value)
			if n == nil || point.ID == nil {
				continue
			}
			ts, err := strconv.ParseInt(*point.ID, 10, 64)
			if err != nil || ts <= 0 {
				continue
			}
			out[key] = append(out[key], Point{float64(ts) / 1000, *n})
		}
	}
	return out, nil
}

// Resolve canonical endpoint names before querying metrics. Callers still must
// check every returned serviceId against the authorized, selected service.
func (c *Client) EndpointInfos(ctx context.Context, ids []string) ([]Endpoint, error) {
	var query strings.Builder
	query.WriteString("query{")
	for i, id := range ids {
		b, _ := json.Marshal(id)
		fmt.Fprintf(&query, `v%d:getEndpointInfo(endpointId:%s){id name serviceId serviceName}`, i, b)
	}
	query.WriteString("}")
	data := map[string]Endpoint{}
	if err := c.Query(ctx, query.String(), nil, &data); err != nil {
		return nil, err
	}
	out := make([]Endpoint, 0, len(ids))
	for i := range ids {
		out = append(out, data[fmt.Sprintf("v%d", i)])
	}
	return out, nil
}
