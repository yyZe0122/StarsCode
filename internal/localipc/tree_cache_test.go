package localipc

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestIdleTreeCapacityAndGeneration(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	seedAt(t, server, 0)
	const head = 1025
	for seq := int64(1); seq < head; seq++ {
		publishAt(t, server, seq)
	}
	e := eventAt(head)
	e.Type = "run.started"
	e.Payload = json.RawMessage(fmt.Sprintf(`{"run_id":%q,"selection":{"driver":%q,"model":"test/model"}}`, otherTree, driver.NativeID))
	e.Candidate = &CandidateNotice{AdmissionSeq: head, Source: "profile", Steps: []CandidateStep{{Driver: driver.NativeID, Model: "test/model", Reason: "selected"}}}
	if err := server.Publish(testTree, e, viewAt(head)); err != nil {
		t.Fatal(err)
	}
	value, _ := server.trees.Load(testTree)
	tr := value.(*tree)
	if len(tr.history) != maxHistoryFrames || tr.history[maxHistoryFrames-1].candidates.tail == nil {
		t.Fatal("missing bounded dual encoding")
	}
	want := 128 * cap(tr.history)
	for _, pair := range tr.history {
		want += cap(pair.base.tail) + cap(pair.candidates.tail)
	}
	if !server.TrimIdleTree(testTree, head, func(snapshot, frames int64) (bool, bool) {
		if frames != int64(want) || snapshot != int64(cap(tr.snapshot.tail)) {
			t.Errorf("snapshot=%d replay=%d want %d / %d", snapshot, frames, cap(tr.snapshot.tail), want)
		}
		return true, false
	}) || tr.floor != head || tr.history != nil || tr.historyCapacity != 0 || tr.historySize != 0 || tr.snapshot.tail == nil {
		t.Fatal("window retained storage or lost the snapshot")
	}
	publishAt(t, server, head+1)
	drop := func(int64, int64) (bool, bool) { return true, true }
	if server.TrimIdleTree(testTree, head, drop) || !server.TrimIdleTree(testTree, head+1, drop) ||
		tr.floor != head+1 || tr.head != head+1 || tr.snapshot.tail != nil || tr.history != nil || tr.subscribers != nil || tr.removed.Load() {
		t.Fatal("invalid cold generation")
	}
	if server.RestoreTree(testTree, head+1, viewAt(head)) == nil || server.RestoreTree(testTree, head, viewAt(head+2)) == nil ||
		server.Seed(testTree, head+1, viewAt(head+1)) == nil || tr.snapshot.tail != nil || tr.head != head+1 {
		t.Fatal("rollback, re-seed or partial restore")
	}
	if err := server.RestoreTree(testTree, head+1, viewAt(head+2)); err != nil {
		t.Fatal(err)
	}
	current, _ := server.trees.Load(testTree)
	if current != tr || tr.head != head+2 || tr.floor != tr.head || tr.snapshot.tail == nil || tr.subscribers == nil {
		t.Fatal("restore replaced the generation or retained a gap")
	}
}
