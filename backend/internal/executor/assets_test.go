package executor

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestAssetHistoryEmptySerializesAsArray(t *testing.T) {
	log, err := NewAssetLog(filepath.Join(t.TempDir(), "nodes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, history := range [][]NodeAssetEvent{log.History("worker", 200), (*AssetLog)(nil).History("worker", 200)} {
		data, err := json.Marshal(history)
		if err != nil || string(data) != "[]" {
			t.Fatalf("empty history must be [], got %s: %v", data, err)
		}
	}
	log.Record(NodeAssetEvent{Node: "first", Event: "cordon"})
	log.Record(NodeAssetEvent{Node: "first", Event: "uncordon"})
	got := log.History("first", 1)
	if len(got) != 1 || got[0].Event != "uncordon" {
		t.Fatalf("history order/limit changed: %v", got)
	}
	data, _ := json.Marshal(log.History("other", 200))
	if string(data) != "[]" {
		t.Fatalf("unmatched history must be [], got %s", data)
	}
}
