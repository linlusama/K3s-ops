package skywalking

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

const interfaceTraceScanLimit = 1000
const interfaceTraceBatchSize = 100

type InterfaceTracePage struct {
	Traces      []BasicTrace `json:"traces"`
	HasMore     bool         `json:"hasMore"`
	NextCursor  *int         `json:"nextCursor"`
	ScanLimited bool         `json:"scanLimited"`
}

// Read only structural metadata here. Request bodies and tags are fetched by
// the authorized trace-detail handler, never by a list/pagination request.
func (c *Client) traceEntries(ctx context.Context, rows []BasicTrace, service string, d Duration) (map[string]Span, error) {
	ids := []string{}
	seen := map[string]bool{}
	for _, row := range rows {
		for _, id := range row.TraceIDs {
			if id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	out := map[string]Span{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	var firstErr error
	for start := 0; start < len(ids); start += 20 {
		end := start + 20
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		wg.Add(1)
		go func() {
			defer wg.Done()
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
			for i, id := range batch {
				encoded, _ := json.Marshal(id)
				fmt.Fprintf(&query, `v%d:queryTrace(traceId:%s,duration:$d){spans{segmentId spanId parentSpanId serviceCode endpointName type layer}}`, i, encoded)
			}
			query.WriteString("}")
			data := map[string]struct {
				Spans []Span `json:"spans"`
			}{}
			err := c.Query(ctx, query.String(), map[string]any{"d": d}, &data)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			for _, trace := range data {
				for _, span := range trace.Spans {
					if span.Service != service || span.Type != "Entry" || span.ParentSpanID >= 0 || (span.Layer != "Http" && span.Layer != "RPCFramework") {
						continue
					}
					previous, exists := out[span.SegmentID]
					if !exists || span.SpanID < previous.SpanID {
						out[span.SegmentID] = span
					}
				}
			}
		}()
	}
	wg.Wait()
	return out, firstErr
}

// OAP's list is a segment list: async Local/Exit roots can appear alongside
// genuine interface entries. Filter by real root span metadata before paging,
// and carry a raw position cursor so hidden spans never create sparse pages.
func (c *Client) InterfaceTraces(ctx context.Context, condition map[string]any, service string, cursor *int, page int) (InterfaceTracePage, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	result := InterfaceTracePage{Traces: []BasicTrace{}}
	offset, skip := 0, 0
	if cursor != nil {
		offset = *cursor
	} else {
		skip = (page - 1) * 20
	}
	d, _ := condition["queryDuration"].(Duration)
	query := map[string]any{}
	for k, v := range condition {
		query[k] = v
	}
	for offset < interfaceTraceScanLimit {
		base := offset / interfaceTraceBatchSize * interfaceTraceBatchSize
		query["paging"] = map[string]int{"pageNum": base/interfaceTraceBatchSize + 1, "pageSize": interfaceTraceBatchSize}
		rows, err := c.Traces(ctx, query)
		if err != nil {
			return result, err
		}
		entries, err := c.traceEntries(ctx, rows, service, d)
		if err != nil {
			return result, err
		}
		for index := offset - base; index < len(rows) && base+index < interfaceTraceScanLimit; index++ {
			position := base + index
			entry, ok := entries[rows[index].SegmentID]
			if !ok {
				continue
			}
			// Retain only the entry operation, even if a segment includes names for
			// internal methods. The complete span tree remains in trace detail.
			if skip > 0 {
				skip--
				continue
			}
			if len(result.Traces) == 20 {
				result.HasMore = true
				result.NextCursor = &position
				return result, nil
			}
			row := rows[index]
			row.EndpointNames = []string{EndpointLabel(entry.Endpoint)}
			result.Traces = append(result.Traces, row)
		}
		if len(rows) < interfaceTraceBatchSize {
			return result, nil
		}
		offset = base + interfaceTraceBatchSize
	}
	result.ScanLimited = true
	return result, nil
}
