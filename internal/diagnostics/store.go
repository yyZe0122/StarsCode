package diagnostics

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const (
	maxSegmentBytes = 4 << 20
	maxSegments     = 4
	maxHistoryRead  = 256
)

type diskStore struct {
	mu       sync.Mutex // Serializes bounded reads with append, rotation and close.
	files    *logFiles
	active   *os.File
	segments []logSegment
	failed   bool

	resumeForTest <-chan struct{}
}

type logSegment struct {
	first   Sequence
	offsets []int // Line starts followed by the end of the last complete line.
}

func (g logSegment) size() int { return g.offsets[len(g.offsets)-1] }

func (g logSegment) last() Sequence { return g.first - 1 + Sequence(len(g.offsets)-1) }

// OpenLog recovers the persistent log under writer.lock. The single writer
// takes ownership of the files only after the entire retained prefix validates.
func OpenLog(configDir string) (*Log, error) {
	files, err := openLogFiles(configDir)
	if err != nil {
		return nil, ErrUnavailable
	}
	s := &diskStore{files: files}
	if err := s.recover(); err != nil {
		_ = s.Close()
		return nil, ErrUnavailable
	}
	return newLog(s.head(), s), nil
}

func (s *diskStore) head() Sequence {
	if len(s.segments) == 0 {
		return 0
	}
	return s.segments[len(s.segments)-1].last()
}

func (s *diskStore) recover() error {
	names, err := os.ReadDir(s.files.dir)
	if err != nil {
		return ErrUnavailable
	}
	var starts []Sequence
	for _, name := range names {
		base, ok := strings.CutPrefix(name.Name(), "diag-")
		if !ok {
			continue
		}
		number, ok := strings.CutSuffix(base, ".jsonl")
		n, err := strconv.ParseUint(number, 10, 63)
		if !ok || err != nil || strings.HasPrefix(number, "0") {
			continue
		}
		starts = append(starts, Sequence(n))
	}
	if len(starts) > maxSegments {
		return ErrUnavailable
	}
	slices.Sort(starts)
	for i, first := range starts {
		if i > 0 && first != s.head()+1 {
			return ErrUnavailable
		}
		mode := segmentRead
		if i == len(starts)-1 {
			mode = segmentAppend
		}
		file, err := s.files.openSegment(int64(first), mode)
		if err != nil {
			return ErrUnavailable
		}
		if mode == segmentAppend {
			s.active = file
		}
		g := logSegment{first: first, offsets: []int{0}}
		err = g.scan(file, mode == segmentAppend, i == 0)
		if mode == segmentRead && file.Close() != nil || err != nil {
			return ErrUnavailable
		}
		s.segments = append(s.segments, g)
	}
	return nil
}

func (g *logSegment) scan(file *os.File, active, oldest bool) error {
	// ReadAt leaves the writer at EOF. One extra byte detects oversized files.
	r := bufio.NewReaderSize(io.NewSectionReader(file, 0, maxSegmentBytes+1), MaxLineBytes)
	for {
		line, err := r.ReadSlice('\n')
		end := g.size() + len(line)
		if end > maxSegmentBytes || err != nil && err != io.EOF {
			return ErrUnavailable
		}
		if err == io.EOF {
			// An interrupted first append can leave an empty active segment,
			// but an empty file alone cannot establish a nonzero head.
			if g.size() == 0 && (!active || oldest && g.first != 1) {
				return ErrUnavailable
			}
			if len(line) == 0 {
				return nil
			}
			if !active || file.Truncate(int64(g.size())) != nil {
				return ErrUnavailable
			}
			_, err := file.Seek(0, io.SeekEnd)
			return err
		}
		entry, err := DecodeLine(line)
		if err != nil || entry.Seq != g.last()+1 {
			return ErrUnavailable
		}
		g.offsets = append(g.offsets, end)
	}
}

// BlockNextAppendForTest pauses this persistent log's writer just before its
// next file write. Only the writer waits for resume.
func (l *Log) BlockNextAppendForTest(resume <-chan struct{}) {
	s := l.store.(*diskStore)
	s.mu.Lock()
	s.resumeForTest = resume
	s.mu.Unlock()
}

func (s *diskStore) appendLine(seq Sequence, line []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed || s.files.lock == nil || seq != s.head()+1 || len(line) == 0 ||
		len(line) > MaxLineBytes || bytes.IndexByte(line, '\n') != len(line)-1 {
		return ErrUnavailable
	}
	if s.active == nil || s.segments[len(s.segments)-1].size()+len(line) > maxSegmentBytes {
		if err := s.rotate(seq); err != nil {
			return ErrUnavailable
		}
	}
	if s.resumeForTest != nil {
		<-s.resumeForTest
		s.resumeForTest = nil
	}
	n, err := s.active.Write(line)
	if err != nil || n != len(line) {
		return ErrUnavailable
	}
	g := &s.segments[len(s.segments)-1]
	g.offsets = append(g.offsets, g.size()+n)
	return nil
}

func (s *diskStore) rotate(first Sequence) error {
	if s.closeActive() != nil {
		return ErrUnavailable
	}
	if len(s.segments) == maxSegments {
		// Recheck the oldest closed segment through the same private file
		// boundary before removing it. Never delete by directory glob.
		old, err := s.files.openSegment(int64(s.segments[0].first), segmentRead)
		if err != nil || old.Close() != nil || os.Remove(old.Name()) != nil {
			return ErrUnavailable
		}
		s.segments = slices.Delete(s.segments, 0, 1)
	}
	file, err := s.files.openSegment(int64(first), segmentCreate)
	if err != nil {
		return ErrUnavailable
	}
	s.active = file
	s.segments = append(s.segments, logSegment{first: first, offsets: []int{0}})
	return nil
}

func (s *diskStore) closeActive() error {
	if s.active == nil {
		return nil
	}
	err := s.active.Close()
	s.active = nil
	return err
}

func (s *diskStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.closeActive()
	if s.files.Close() != nil || err != nil || s.failed {
		return ErrUnavailable
	}
	return nil
}

// readStored returns the current eviction floor and up to 256 retained
// entries starting at the low end of [first, last]. Sample the published
// head before taking the disk lock, as a write may be awaiting publication.
func (l *Log) readStored(first, last Sequence) (Sequence, []Entry, error) {
	v, err := l.ReadLive(0)
	s, ok := l.store.(*diskStore)
	if err != nil || !ok {
		return 0, nil, ErrUnavailable
	}
	floor, entries, err := s.readRange(v.Head, first, last)
	if err != nil {
		l.stop(nil) // The writer owns shutdown and subscription wakeups.
	}
	return floor, entries, err
}

func (s *diskStore) readRange(head, first, last Sequence) (Sequence, []Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed || s.files.lock == nil {
		return 0, nil, ErrUnavailable
	}
	if len(s.segments) == 0 {
		return 0, nil, nil
	}
	floor := min(head, s.segments[0].first-1)
	first, last = max(first, floor+1), min(last, head)
	if first > last {
		return floor, nil, nil
	}
	last = first + min(last-first, maxHistoryRead-1)
	entries := make([]Entry, last-first+1)
	for _, g := range s.segments {
		lo, hi := max(first, g.first), min(last, g.last())
		if lo > hi {
			continue
		}
		if err := g.read(s.files, lo, entries[lo-first:hi-first+1]); err != nil {
			s.failed = true
			return 0, nil, ErrUnavailable
		}
	}
	return floor, entries, nil
}

func (g logSegment) read(files *logFiles, first Sequence, entries []Entry) error {
	offsets := g.offsets[first-g.first:]
	base := offsets[0]
	data := make([]byte, offsets[len(entries)]-base)
	file, err := files.openSegment(int64(g.first), segmentRead)
	if err != nil {
		return ErrUnavailable
	}
	_, err = file.ReadAt(data, int64(base))
	if file.Close() != nil || err != nil {
		return ErrUnavailable
	}
	for i := range entries {
		entry, err := DecodeLine(data[offsets[i]-base : offsets[i+1]-base])
		if err != nil || entry.Seq != first+Sequence(i) {
			return ErrUnavailable
		}
		entries[i] = entry
	}
	return nil
}
