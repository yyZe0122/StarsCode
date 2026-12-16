package core

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const (
	contextChanged   = "context.changed"
	sharedPartBytes  = 4 << 10
	errInvalidShared = localipc.CommandError("invalid_shared_context")
)

// A source is immutable except for explicit user changes. Private bodies
// stay in the input store. Replies share the existing root projection.
type sharedSource struct {
	seq, version, admission                                     int64
	run, task, kind                                             string
	requires                                                    driver.Permission
	ref                                                         session.TreeInputRef
	reply                                                       localipc.RootReply
	prefix                                                      bool
	tool, status                                                string
	isolated, pinned, confirmed, corrected, excluded, withdrawn bool
}

type sharedRun struct {
	admission            int64
	owner                backendIdentity
	number               int
	received, restricted bool
	inputs               []session.TreeInputRef
}

type sharedTargetKey struct{ driver, provider, model string }

func sharedKey(s driver.Selection) sharedTargetKey {
	return sharedTargetKey{s.Driver, s.Provider, s.Model}
}

type sharedReceipt struct {
	target backendIdentity
	ref    string
}

type sharedExclusion struct {
	target       sharedTargetKey
	source, part int64
}

type sharedExposure struct {
	target backendIdentity
	source int64
}

type sharedContextState struct {
	order          []int64
	sources        map[int64]sharedSource
	runs           map[string]sharedRun
	targets        map[sharedTargetKey]driver.Selection
	known          map[sharedReceipt]bool
	excluded       map[sharedExclusion]bool
	exposed        map[sharedExposure]bool
	recallCount    int
	pendingRecalls map[int64]recallRecord
}

func (h sharedContextState) clone() sharedContextState {
	h.order = slices.Clone(h.order)
	h.sources = maps.Clone(h.sources)
	h.runs = maps.Clone(h.runs)
	for id, run := range h.runs {
		run.inputs = slices.Clone(run.inputs)
		h.runs[id] = run
	}
	h.targets = maps.Clone(h.targets)
	h.known = maps.Clone(h.known)
	h.excluded = maps.Clone(h.excluded)
	h.exposed = maps.Clone(h.exposed)
	h.pendingRecalls = maps.Clone(h.pendingRecalls)
	for seq, row := range h.pendingRecalls {
		row.Refs = slices.Clone(row.Refs)
		h.pendingRecalls[seq] = row
	}
	return h
}

func (s *treeState) allowsShared() bool {
	return s.workflow == nil && s.rootProfile == (profileRecord{}) && s.inputVersion == inputVersion
}

// Called on an effective root selection only. An unacknowledged switch
// cannot contribute its request, change the last owner, or use a recent slot.
func (s *treeState) startSharedRun() {
	if !s.allowsShared() {
		return
	}
	h := &s.shared
	if h.runs == nil {
		h.runs = make(map[string]sharedRun)
		h.sources = make(map[int64]sharedSource)
		h.targets = make(map[sharedTargetKey]driver.Selection)
		h.known = make(map[sharedReceipt]bool)
		h.excluded = make(map[sharedExclusion]bool)
		h.exposed = make(map[sharedExposure]bool)
	}
	// A Native model change can retain the same private session. Its
	// previous model is no longer a separate resumable target.
	for key, old := range h.targets {
		if identityOf(old) == identityOf(s.selection) {
			delete(h.targets, key)
		}
	}
	h.targets[sharedKey(s.selection)] = s.selection
	start := s.calls[s.view.TreeID].seq
	h.runs[s.active] = sharedRun{admission: start, number: len(h.runs) + 1, owner: identityOf(s.selection), received: s.handoffs[s.active].appliedSeq > 0}
	in := s.handoffHistory.recent[0].input
	h.addDependency(s.active, &in)
	s.addSharedInput(start, "input", in)
}

func (h *sharedContextState) addDependency(id string, input *inputRecord) {
	run, ok := h.runs[id]
	if !ok {
		return
	}
	if input == nil || input.State == inputWithheld || input.State == inputTruncated {
		run.restricted = true
	} else if input.Ref != nil {
		run.inputs = append(run.inputs, *input.Ref)
	}
	h.runs[id] = run
}

func (s *treeState) addSharedInput(seq int64, kind string, in inputRecord) {
	run, ok := s.shared.runs[s.active]
	if ok && in.State == inputRecorded {
		s.shared.add(sharedSource{seq: seq, run: s.active, task: s.view.TreeID, admission: run.admission, kind: kind, ref: *in.Ref, prefix: in.SharedPrefix})
	}
}

func (h *sharedContextState) add(src sharedSource) {
	src.version = src.seq
	h.order = append(h.order, src.seq)
	h.sources[src.seq] = src
}

func (s *treeState) finishSharedRun(row finishRecord) {
	s.shared.recallCount, s.shared.pendingRecalls = 0, nil
	run, ok := s.shared.runs[row.RunID]
	if !ok {
		return
	}
	reply := s.handoffHistory.recent[0].reply
	run.received = run.received || row.State == completed || reply.Text != ""
	s.shared.runs[row.RunID] = run
	if !run.restricted && reply.Text != "" {
		s.shared.add(sharedSource{seq: s.view.Seq, run: row.RunID, task: s.view.TreeID, admission: run.admission, kind: "reply", reply: reply, prefix: rawSharedOutput.MatchString(reply.Text)})
	}
}

// Reserve up to three bytes at each cut to finish a UTF-8 rune. The number
// of parts is therefore verifiable from the committed byte count alone.
func sharedPartCount(n int) int {
	const stride = sharedPartBytes - (utf8.UTFMax - 1)
	if n <= sharedPartBytes {
		return 1
	}
	return 1 + (n-sharedPartBytes+stride-1)/stride
}

func sharedParts(text string) []string {
	count := sharedPartCount(len(text))
	parts := make([]string, 0, count)
	start := 0
	for i := 1; i < count; i++ {
		end := i * (sharedPartBytes - (utf8.UTFMax - 1))
		for !utf8.RuneStart(text[end]) {
			end++
		}
		parts = append(parts, text[start:end])
		start = end
	}
	return append(parts, text[start:])
}

func (src sharedSource) partCount() int {
	if src.prefix {
		return 1
	}
	if src.corrected || src.kind == "input" || src.kind == "steer" {
		return sharedPartCount(src.ref.Bytes)
	}
	if src.kind == "reply" {
		return sharedPartCount(len(src.reply.Text))
	}
	return 1
}

func (src sharedSource) reference(part int64) string {
	return fmt.Sprintf("%d:%d:%d", src.seq, src.version, part)
}

func (h *sharedContextState) resolve(ref string) (sharedSource, int64, bool) {
	before, tail, _ := strings.Cut(ref, ":")
	_, after, _ := strings.Cut(tail, ":")
	id, err := strconv.ParseInt(before, 10, 64)
	part, e := strconv.ParseInt(after, 10, 64)
	src, ok := h.sources[id]
	return src, part, ok && err == nil && e == nil && !src.withdrawn && part > 0 && part <= int64(src.partCount()) && src.reference(part) == ref
}

type contextChange struct {
	RunID        string       `json:"run_id"`
	TaskID       string       `json:"task_id"`
	AdmissionSeq int64        `json:"admission_seq"`
	Ref          string       `json:"ref"`
	Op           string       `json:"op"`
	Input        *inputRecord `json:"input,omitempty"`
}

func (s *treeState) checkContextChange(seq int64, change contextChange) error {
	src, _, ok := s.shared.resolve(change.Ref)
	if !ok || !s.allowsShared() || s.active != "" || !s.handoffBoundary() ||
		change.RunID != src.run || change.TaskID != src.task || change.AdmissionSeq != src.admission ||
		(change.Op == "correct") != (change.Input != nil) {
		return errInvalidShared
	}
	switch change.Op {
	case "pin", "unpin", "confirm", "exclude", "restore", "withdraw":
	case "correct":
		in := change.Input
		if in.State != inputRecorded || in.check(inputVersion, "correct", ParentRef{TreeID: s.view.TreeID, RunID: src.run, TaskID: src.task, Seq: seq}) != nil || in.Ref.Bytes > sharedPartBytes {
			return errInvalidShared
		}
	default:
		return errInvalidShared
	}
	return nil
}

func (s *treeState) applyContextChange(seq int64, change contextChange) {
	src, _, _ := s.shared.resolve(change.Ref)
	switch change.Op {
	case "pin", "unpin":
		src.pinned = change.Op == "pin"
	case "exclude", "restore":
		src.excluded = change.Op == "exclude"
	case "confirm":
		src.version, src.confirmed = seq, true
	case "correct":
		src.version, src.confirmed, src.corrected = seq, true, true
		src.ref, src.prefix, src.reply = *change.Input.Ref, change.Input.SharedPrefix, localipc.RootReply{}
	case "withdraw":
		src.withdrawn = true
	}
	s.shared.sources[src.seq] = src
}

func (s *treeState) sharedTarget(target driver.Selection) (driver.Selection, bool) {
	selected, ok := s.shared.targets[sharedKey(target)]
	return selected, ok
}

func (s *treeState) sharedRestricted() bool {
	if len(s.shared.excluded) > 0 {
		return true
	}
	for _, src := range s.shared.sources {
		if src.withdrawn || src.excluded || src.corrected {
			return true
		}
	}
	return false
}

func (s *treeState) sharedWithdrawn(target driver.Selection) bool {
	id := identityOf(target)
	for _, src := range s.shared.sources {
		if src.withdrawn && (s.shared.runs[src.run].owner == id || s.shared.exposed[sharedExposure{id, src.seq}]) {
			return true
		}
	}
	return false
}
