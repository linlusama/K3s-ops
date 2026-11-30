package logquery

import (
	"bufio"
	"context"
	"io"
	"strings"
)

// ExportScan streams the raw lines of records that match the filter inside the
// time window. Record semantics mirror Search: the first line of a record
// decides level and field matches, keyword and trace matches may also arrive on
// stack continuation lines, and a matched record exports its whole record
// including continuation lines. Lines outside the window are skipped; a line at
// or past the end bound stops the scan. emit is called once per exported line
// in order; a non-nil return stops the scan and is reported as err.
func ExportScan(ctx context.Context, stream io.Reader, identity SearchIdentity, filter Filter, window TimeWindow, emit func(line string) error) (matched, scanned int, err error) {
	keyword := strings.ToLower(filter.Keyword)
	baseFilter := Filter{Level: filter.Level, Fields: filter.Fields}
	var (
		open         bool
		fieldsMatch  bool
		keywordMatch bool
		traceMatch   bool
		record       []string
		recordBytes  int
	)
	flush := func() {
		if !open {
			return
		}
		open = false
		if fieldsMatch && keywordMatch && traceMatch {
			matched++
			for _, line := range record {
				if err == nil {
					err = emit(line)
				}
			}
		}
		record, recordBytes = nil, 0
	}
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		if e := ctx.Err(); e != nil {
			err = e
			break
		}
		line := scanner.Text()
		scanned++
		if window.AfterEnd(line) {
			break
		}
		if !window.ContainsLine(line) {
			continue
		}
		_, body := splitTimestamp(line)
		if open && stackPattern.MatchString(body) {
			keywordMatch = keywordMatch || keyword == "" || strings.Contains(strings.ToLower(body), keyword)
			traceMatch = traceMatch || filter.TraceID == "" || strings.Contains(body, filter.TraceID)
			if recordBytes+len(line) <= maxSearchRecordBytes {
				record = append(record, line)
				recordBytes += len(line)
			}
			continue
		}
		flush()
		if err != nil {
			break
		}
		e := Entry{Namespace: identity.Namespace, Workload: identity.Workload, Pod: identity.Pod, Container: identity.Container, Raw: body, Fields: map[string]string{}}
		parseFields(&e)
		fieldsMatch = Match(e, baseFilter)
		keywordMatch = keyword == "" || strings.Contains(strings.ToLower(body), keyword)
		traceMatch = filter.TraceID == "" || strings.Contains(body, filter.TraceID)
		record = []string{line}
		recordBytes = len(line)
		open = true
	}
	if err == nil {
		flush()
	}
	if err == nil {
		err = scanner.Err()
	}
	if err == nil {
		err = ctx.Err()
	}
	return matched, scanned, err
}
