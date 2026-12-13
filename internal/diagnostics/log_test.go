package diagnostics

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

type logTestStore struct {
	holdWrite, holdClose <-chan struct{}
	writeErr, closeErr   error
	seqs                 []Sequence
	lines                [][]byte
	closes               int
}

func (s *logTestStore) appendLine(seq Sequence, line []byte) error {
	s.seqs = append(s.seqs, seq)
	s.lines = append(s.lines, line)
	if len(s.lines) == 1 && s.holdWrite != nil {
		<-s.holdWrite
	}
	return s.writeErr
}

func (s *logTestStore) Close() error {
	s.closes++
	if s.holdClose != nil {
		<-s.holdClose
	}
	return s.closeErr
}

func readLive(t *testing.T, l *Log, seq Sequence) LiveView {
	t.Helper()
	v, err := l.ReadLive(seq)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestLogIngressAndPublication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		s := &logTestStore{holdWrite: resume}
		l := newLog(41, s)
		defer l.Close(t.Context())
		defer close(resume)
		start := readLive(t, l, 0)
		if start.Head != 41 || start.Floor != 41 || start.Changed == nil {
			t.Fatalf("recovered boundary = %+v", start)
		}
		if !l.TryRecord(Info, CoreStart, OK, Fields{}) {
			t.Fatal("first record refused")
		}
		synctest.Wait()
		for i := range 256 {
			count := int64(i)
			if !l.TryRecord(Info, TreeCommit, OK, Fields{Attrs: Attrs{Count: &count}}) {
				t.Fatalf("queue full at %d", i)
			}
			count = -1
		}
		for range 3 {
			if l.TryRecord(Info, TurnStart, OK, Fields{}) {
				t.Fatal("accepted overflow")
			}
		}
		if l.TryRecord(Info, "SECRET", OK, Fields{}) {
			t.Fatal("invalid operation accepted")
		}
		v := readLive(t, l, 42)
		if len(s.lines) != 1 || v.Head != 41 || v.Entry.Seq != 0 || v.IngressDropped != 3 || v.Changed != start.Changed {
			t.Fatalf("pending write visible or incorrect drops: %+v", v)
		}
		select {
		case <-start.Changed:
			t.Fatal("woke before append succeeded")
		default:
		}
		resume <- struct{}{}
		synctest.Wait()
		<-start.Changed
		if !l.TryRecord(Info, CoreStop, OK, Fields{}) {
			t.Fatal("queue did not reopen after draining")
		}
		l.Close(t.Context())
		v = readLive(t, l, 299)
		if len(s.lines) != 258 || s.closes != 1 || v.Head != 299 || v.Floor != 41 || v.Entry.Operation != CoreStop ||
			v.IngressDropped != 3 || v.Changed != nil || l.TryRecord(Info, CoreStart, OK, Fields{}) {
			t.Fatalf("unexpected final boundary: %+v", v)
		}
		for i, line := range s.lines {
			seq := Sequence(42 + i)
			entry, err := DecodeLine(line)
			if err != nil || s.seqs[i] != seq || entry.Seq != seq || entry.At != time.Now().UTC().Format(time.RFC3339Nano) ||
				!reflect.DeepEqual(entry, readLive(t, l, seq).Entry) {
				t.Fatalf("append %d = %+v, %v", i, entry, err)
			}
			if i > 0 && i <= 256 && (entry.Attrs.Count == nil || *entry.Attrs.Count != int64(i-1)) {
				t.Fatalf("queue order or copied count lost at %d", i)
			}
		}
	})
}

func TestLogMemoryRing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewMemoryLog()
		defer l.Close(t.Context())
		start := readLive(t, l, 0)
		if start.Head != 0 || start.Floor != 0 || start.IngressDropped != 0 || start.Changed != readLive(t, l, 0).Changed {
			t.Fatalf("memory boundary = %+v", start)
		}
		for i := 1; i <= 1064; i++ {
			f := Fields{DurationMS: new(int64(7)), Attrs: Attrs{Count: new(int64(i)), HTTPStatus: new(200)}}
			if !l.TryRecord(Info, ProviderProbe, OK, f) {
				t.Fatalf("refused record %d", i)
			}
			if i%128 == 0 {
				synctest.Wait()
			}
		}
		synctest.Wait()
		<-start.Changed
		v := readLive(t, l, 40)
		if v.Floor != 40 || v.Head != 1064 || v.Entry.Seq != 0 || v.Changed == start.Changed || readLive(t, l, 1065).Entry.Seq != 0 {
			t.Fatalf("ring boundary = %+v", v)
		}
		for seq := v.Floor + 1; seq <= v.Head; seq++ {
			e := readLive(t, l, seq).Entry
			if e.Seq != seq || *e.Attrs.Count != int64(seq) {
				t.Fatalf("ring entry %d = %+v", seq, e)
			}
		}
		e := readLive(t, l, 41).Entry
		*e.DurationMS, *e.Attrs.Count, *e.Attrs.HTTPStatus = -1, -1, -1
		again := readLive(t, l, 41).Entry
		if *again.DurationMS != 7 || *again.Attrs.Count != 41 || *again.Attrs.HTTPStatus != 200 {
			t.Fatal("reader mutated published measurements")
		}
		l.Close(t.Context())
		<-v.Changed
	})
}

func TestLogAppendFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		s := &logTestStore{writeErr: errors.New("SECRET"), holdClose: resume}
		l := newLog(0, s)
		defer l.Close(t.Context())
		defer close(resume)
		wait := readLive(t, l, 0).Changed
		l.TryRecord(Error, TurnFinish, Failed, Fields{})
		synctest.Wait()
		<-wait
		check := func() {
			t.Helper()
			if got, err := l.ReadLive(1); got != (LiveView{}) || err != ErrUnavailable || err.Error() != "diagnostics_unavailable" {
				t.Fatalf("failure exposed %+v, %v", got, err)
			}
			if l.TryRecord(Info, CoreStop, OK, Fields{}) || len(s.lines) != 1 || s.closes != 1 {
				t.Fatal("failed generation still accepting or writing")
			}
		}
		check()
		resume <- struct{}{}
		l.Close(t.Context())
		check()
	})
}

func TestLogCloseDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		s := &logTestStore{holdWrite: resume, closeErr: errors.New("SECRET")}
		l := newLog(0, s)
		defer close(resume)
		l.TryRecord(Info, CoreStart, OK, Fields{})
		l.TryRecord(Info, CoreStop, OK, Fields{})
		go l.Close(t.Context())
		synctest.Wait()
		if l.TryRecord(Info, TurnStart, OK, Fields{}) || len(s.lines) != 1 || s.closes != 0 {
			t.Fatal("shutdown did not seal ingress while draining")
		}
		resume <- struct{}{}
		l.Close(t.Context())
		if _, err := l.ReadLive(2); err != ErrUnavailable || len(s.lines) != 2 || s.closes != 1 {
			t.Fatalf("failed close after drain: writes=%d closes=%d err=%v", len(s.lines), s.closes, err)
		}
	})
}

func TestLogCloseCutoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		s := &logTestStore{holdWrite: resume}
		l := newLog(0, s)
		defer l.Close(t.Context())
		defer close(resume)
		l.TryRecord(Info, CoreStart, OK, Fields{})
		l.TryRecord(Info, CoreStop, OK, Fields{})
		synctest.Wait()
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 37*time.Millisecond)
		defer cancel()
		l.Close(ctx)
		if time.Since(start) != 37*time.Millisecond || s.closes != 0 || l.TryRecord(Info, CoreStart, OK, Fields{}) {
			t.Fatal("missed cutoff, released active store or left admission open")
		}
		resume <- struct{}{}
		l.Close(t.Context())
		if len(s.lines) != 1 || s.closes != 1 || readLive(t, l, 1).Head != 1 {
			t.Fatal("started another write past cutoff or lost in-flight write")
		}
	})
}
