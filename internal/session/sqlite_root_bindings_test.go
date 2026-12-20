package session

import "testing"

func TestRootBindingEventsMatchOnlyCurrentHead(t *testing.T) {
	s := openTestSQLite(t, "", true)
	ctx := t.Context()
	id, other := NewID(), NewID()
	start, second := testStart(id), testStart(other)
	native := BackendBinding{TaskID: id, Driver: "native", BackendRef: id, FirstSeq: 1, EffectiveSeq: 1}
	start.Bindings = []BackendBinding{native}
	second.Bindings = []BackendBinding{{TaskID: other, Driver: "native", BackendRef: other, FirstSeq: 1, EffectiveSeq: 1}}
	appendSQLite(t, s, start)
	appendSQLite(t, s, second)
	push := func(head int64, kind string, b BackendBinding) {
		t.Helper()
		d := testDelta(id, head, kind)
		d.Bindings = []BackendBinding{b}
		appendSQLite(t, s, d)
	}
	appendSQLite(t, s, testEnd(start, 1))
	pending := BackendBinding{TaskID: id, Driver: "codex", Provider: "provider", BackendRef: "target", FirstSeq: 3}
	handoff := testStart(id)
	handoff.ExpectedHead, handoff.Create, handoff.Run.StartSeq = 2, nil, 3
	handoff.Bindings = []BackendBinding{pending}
	appendSQLite(t, s, handoff)
	push(3, "driver.event", BackendBinding{TaskID: NewID(), Driver: "codex", Provider: "provider", BackendRef: "child", FirstSeq: 4, EffectiveSeq: 4})
	native.EffectiveSeq = 0
	native.Evidence = []byte("{}")
	push(4, "backend.progress", native)
	read := func(h int64) RootBindingEvent {
		t.Helper()
		m, err := s.RootBindingEvents(ctx, map[string]int64{id: h, other: 1})
		if err != nil || m[other].Event.Seq != 1 || m[other].Binding.BackendRef != other {
			t.Fatalf("page changed: %+v %v", m, err)
		}
		return m[id]
	}
	if r := read(5); r.Event.Seq != 1 || r.Binding.BackendRef != id {
		t.Fatalf("child, progress or pending stole root: %+v", r)
	}
	pending.EffectiveSeq = 6
	push(5, "handoff.applied", pending)
	if read(5).Event.Seq != 0 || read(7).Event.Seq != 0 {
		t.Fatal("returned a different head")
	}
	if r := read(6); r.Event.Seq != 6 || r.Binding.BackendRef != "target" || r.RunID != handoff.Run.RunID || r.Start.Seq != 3 || string(r.Start.Payload) != "{}" {
		t.Fatalf("missing source start: %+v", r)
	}
	// Superseding evidence without a matching event must not select an older binding.
	if _, err := s.db.ExecContext(ctx, "DELETE FROM events WHERE tree_id=? AND seq=6", id); err != nil {
		t.Fatal(err)
	}
	if read(6).Event.Seq != 0 {
		t.Fatal("fell back to obsolete model")
	}
}
