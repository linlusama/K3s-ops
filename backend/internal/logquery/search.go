package logquery

import (
	"bufio"
	"container/heap"
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Search scans the retained time window, retaining only matching records and a
// small amount of context. Neither the number of input lines nor file bytes is
// a search limit. The caller controls cancellation and the request deadline.
type SearchIdentity struct{ Namespace, Workload, Pod, Container string }
type SearchResult struct {
	Entries      []Entry
	Matched      int
	ScannedLines int
	Complete     bool
	Err          error
}

const maxSearchRecordBytes = 64 * 1024

func Newer(a, b Entry) bool {
	if a.Timestamp != b.Timestamp {
		x, _ := time.Parse(time.RFC3339Nano, a.Timestamp)
		y, _ := time.Parse(time.RFC3339Nano, b.Timestamp)
		return x.After(y)
	}
	if a.Pod == b.Pod && a.Container == b.Container {
		return a.Line > b.Line
	}
	return a.ID > b.ID
}

type latestEntries []Entry

func (h latestEntries) Len() int           { return len(h) }
func (h latestEntries) Less(i, j int) bool { return Newer(h[j], h[i]) }
func (h latestEntries) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *latestEntries) Push(x any)        { *h = append(*h, x.(Entry)) }
func (h *latestEntries) Pop() any {
	x := (*h)[len(*h)-1]
	*h = (*h)[:len(*h)-1]
	return x
}

func boundedText(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.Clone(s), true
}

func Search(ctx context.Context, stream io.Reader, identity SearchIdentity, filter Filter, window TimeWindow, limit int) SearchResult {
	result := SearchResult{Entries: []Entry{}, Complete: true}
	if limit < 1 {
		limit = 200
	}
	kept := &latestEntries{}
	keyword := strings.ToLower(filter.Keyword)
	baseFilter := Filter{Level: filter.Level, Fields: filter.Fields}
	type candidate struct {
		entry                                 Entry
		fieldsMatch, keywordMatch, traceMatch bool
	}
	type contextRecord struct {
		entry     Entry
		remaining int
	}
	var current *candidate
	pending := []contextRecord{}
	before := []string{}
	store := func(e Entry) {
		e = Compact(e)
		if kept.Len() < limit {
			heap.Push(kept, e)
		} else if Newer(e, (*kept)[0]) {
			(*kept)[0] = e
			heap.Fix(kept, 0)
		}
	}
	finish := func(next string) {
		if current == nil || !current.fieldsMatch || !current.keywordMatch || !current.traceMatch {
			return
		}
		result.Matched++
		e := current.entry
		if next == "" {
			store(e)
			return
		}
		text, clipped := boundedText(next, 2048)
		e.Truncated = e.Truncated || clipped
		e.After = append(e.After, text)
		pending = append(pending, contextRecord{e, 2})
	}
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			result.Err = err
			break
		}
		line := scanner.Text()
		result.ScannedLines++
		if window.AfterEnd(line) {
			break
		}
		if !window.ContainsLine(line) {
			continue
		}
		text, clipped := boundedText(line, 2048)
		nextPending := pending[:0]
		for _, p := range pending {
			p.entry.After = append(p.entry.After, text)
			p.entry.Truncated = p.entry.Truncated || clipped
			p.remaining--
			if p.remaining == 0 {
				store(p.entry)
			} else {
				nextPending = append(nextPending, p)
			}
		}
		pending = nextPending
		ts, body := splitTimestamp(line)
		keywordMatch := keyword == "" || strings.Contains(strings.ToLower(body), keyword)
		traceMatch := filter.TraceID == "" || strings.Contains(body, filter.TraceID)
		if current != nil && stackPattern.MatchString(body) {
			current.entry.EndLine = result.ScannedLines
			current.keywordMatch = current.keywordMatch || keywordMatch
			current.traceMatch = current.traceMatch || traceMatch
			piece, truncated := boundedText("\n"+body, max(0, maxSearchRecordBytes-len(current.entry.Raw)))
			current.entry.Raw += piece
			current.entry.Truncated = current.entry.Truncated || truncated
		} else {
			finish(line)
			e := Entry{ID: identity.Namespace + "/" + identity.Pod + "/" + identity.Container + fmt.Sprint(":", result.ScannedLines), Timestamp: ts, Namespace: identity.Namespace, Workload: identity.Workload, Pod: identity.Pod, Container: identity.Container, Raw: body, Fields: map[string]string{}, Line: result.ScannedLines, EndLine: result.ScannedLines, Before: append([]string{}, before...), After: []string{}}
			parseFields(&e)
			fieldsMatch := Match(e, baseFilter)
			e.Raw, e.Truncated = boundedText(e.Raw, maxSearchRecordBytes)
			e = Compact(e)
			current = &candidate{e, fieldsMatch, keywordMatch, traceMatch}
		}
		before = append(before, text)
		if len(before) > 3 {
			before = before[1:]
		}
	}
	finish("")
	for _, p := range pending {
		store(p.entry)
	}
	for kept.Len() > 0 {
		result.Entries = append(result.Entries, heap.Pop(kept).(Entry))
	}
	if result.Err == nil {
		result.Err = scanner.Err()
	}
	if result.Err == nil {
		result.Err = ctx.Err()
	}
	if result.Err != nil {
		result.Complete = false
	}
	return result
}
