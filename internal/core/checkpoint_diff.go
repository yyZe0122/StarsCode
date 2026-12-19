package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type CheckpointDiffQuery struct {
	Offset  int
	EntryID string // optional, from the requested page
}

type CheckpointDiffEntry struct {
	localipc.DiffEntry
	Additions uint64
	Deletions uint64
	Binary    bool
	TooLarge  bool
}

type CheckpointDiff struct {
	Kind       string
	Entries    []CheckpointDiffEntry
	NextOffset int // zero on the last page
	Preview    *localipc.DiffPreview
}

// The same complete, unpaged list feeds rewind. Never treat a truncated
// display page as a complete set of paths to restore.
type checkpointChange struct {
	path, status     string
	before, after    string // full Git OIDs, or private Native SHA-256 digests
	oldMode, newMode string
	added, deleted   uint64
	binary, mixed    bool
}

func (d checkpointChange) regular() bool {
	return d.oldMode == "" || diffBlobMode(d.oldMode) && diffBlobMode(d.newMode)
}

func checkpointDiffArgs() []string {
	return []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--ignore-submodules=all"}
}

func (g checkpointGit) changes(ctx context.Context, from, to string) ([]checkpointChange, error) {
	raw, err := g.run(ctx, append(checkpointDiffArgs(), "--raw", "--no-abbrev", "--numstat", "-z", from, to, "--")...)
	if err != nil {
		return nil, err
	}
	var changes []checkpointChange
	// With renames disabled, Git emits one header and name per raw delta,
	// followed by the matching numstat records in the same order.
	for len(raw) > 0 && raw[0] == ':' {
		header, rest, ok := bytes.Cut(raw, []byte{0})
		name, tail, found := bytes.Cut(rest, []byte{0})
		fields := strings.Split(string(header[1:]), " ")
		if !ok || !found || len(fields) != 5 || !localipc.ValidDiffPath(string(name)) ||
			!objectIDPattern.MatchString(fields[2]) || !objectIDPattern.MatchString(fields[3]) ||
			len(fields[4]) != 1 || !strings.Contains("AMDT", fields[4]) {
			return nil, errUnsafeRepository
		}
		d := checkpointChange{path: string(name), status: fields[4], before: fields[2], after: fields[3], oldMode: fields[0], newMode: fields[1]}
		if d.oldMode == "000000" {
			d.before = ""
		}
		if d.newMode == "000000" {
			d.after = ""
		}
		changes = append(changes, d)
		raw = tail
	}
	for i := range changes {
		d := &changes[i]
		record, rest, ok := bytes.Cut(raw, []byte{0})
		fields := bytes.SplitN(record, []byte{'\t'}, 3)
		if !ok || len(fields) != 3 || string(fields[2]) != d.path {
			return nil, errGitFailed
		}
		raw = rest
		d.binary = string(fields[0]) == "-" && string(fields[1]) == "-"
		if !d.binary {
			added, err1 := strconv.ParseUint(string(fields[0]), 10, 64)
			deleted, err2 := strconv.ParseUint(string(fields[1]), 10, 64)
			if err1 != nil || err2 != nil {
				return nil, errGitFailed
			}
			d.added, d.deleted = added, deleted
		}
	}
	if len(raw) != 0 {
		return nil, errGitFailed
	}
	return changes, nil
}

func (w checkpointWorkspace) changes(ctx context.Context, m session.CheckpointMeta) ([]checkpointChange, error) {
	if m.Status != session.CheckpointReady || !w.matches(m) {
		return nil, session.ErrCheckpointUnavailable
	}
	if m.Kind == session.CheckpointGit {
		if err := w.git.verify(ctx, m); err != nil {
			return nil, err
		}
		changes, err := w.git.changes(ctx, m.BeforeOID, m.AfterOID)
		if err != nil {
			return nil, errors.Join(session.ErrCheckpointUnavailable, err)
		}
		return changes, nil
	}
	var changes []checkpointChange
	for _, name := range slices.Sorted(maps.Keys(m.Files)) {
		if !localipc.ValidDiffPath(name) {
			return nil, errUnsafeRepository
		}
		f := m.Files[name]
		if f.BeforeSHA256 == f.AfterSHA256 && !f.Mixed {
			continue
		}
		status := "M"
		if f.BeforeSHA256 == "" {
			status = "A"
		}
		changes = append(changes, checkpointChange{path: name, status: status, before: f.BeforeSHA256, after: f.AfterSHA256, mixed: f.Mixed})
	}
	return changes, nil
}

func (c *Core) ComputeTurnDiff(ctx context.Context, workspace string, k session.CheckpointKey, q CheckpointDiffQuery) (CheckpointDiff, error) {
	w, err := c.checkpointWorkspace(ctx, workspace)
	if err != nil {
		return CheckpointDiff{}, err
	}
	m, err := c.checkpointStore().Load(k)
	if err != nil {
		return CheckpointDiff{}, err
	}
	changes, err := w.changes(ctx, m)
	if err != nil {
		return CheckpointDiff{}, err
	}
	return c.checkpointPage(ctx, w.git, m, changes, q)
}

// ComputeBaselineDiff pins a full object ID and compares it with a new
// snapshot of the current disk. This never creates a checkpoint ref.
func (c *Core) ComputeBaselineDiff(ctx context.Context, workspace, baseOID string, q CheckpointDiffQuery) (CheckpointDiff, error) {
	if !objectIDPattern.MatchString(baseOID) {
		return CheckpointDiff{}, session.ErrInvalidTreeInput
	}
	w, err := c.checkpointWorkspace(ctx, workspace)
	if err != nil {
		return CheckpointDiff{}, err
	}
	if w.git.commonID == "" {
		return CheckpointDiff{}, errNotGitRoot
	}
	oid, err := w.git.oid(ctx, "rev-parse", "--verify", baseOID+"^{commit}")
	if err != nil || oid != baseOID {
		return CheckpointDiff{}, session.ErrCheckpointUnavailable
	}
	temp, err := os.MkdirTemp("", "starscode-baseline-*")
	if err != nil {
		return CheckpointDiff{}, err
	}
	defer os.RemoveAll(temp)
	git, tree, err := w.git.diskTree(ctx, temp, true)
	if err != nil {
		return CheckpointDiff{}, err
	}
	changes, err := git.changes(ctx, baseOID, tree)
	if err != nil {
		return CheckpointDiff{}, err
	}
	m := session.CheckpointMeta{Kind: session.CheckpointGit, WorkspaceID: w.id, BeforeOID: baseOID, AfterOID: tree}
	return c.checkpointPage(ctx, git, m, changes, q)
}

func (c *Core) checkpointPage(ctx context.Context, g checkpointGit, m session.CheckpointMeta, changes []checkpointChange, q CheckpointDiffQuery) (CheckpointDiff, error) {
	page := CheckpointDiff{Kind: m.Kind, Entries: []CheckpointDiffEntry{}}
	if q.Offset < 0 || q.Offset > len(changes) {
		return page, errDiffStale
	}
	pathBytes := 0
	for i := q.Offset; i < len(changes); i++ {
		if err := ctx.Err(); err != nil {
			return CheckpointDiff{}, err
		}
		d := changes[i]
		pathBytes += len(d.path)
		if len(page.Entries) == localipc.MaxDiffEntries || pathBytes > localipc.MaxDiffPathBytes {
			if i == q.Offset {
				return CheckpointDiff{}, errDiffOutputLimit
			}
			page.NextOffset = i
			break
		}
		e := CheckpointDiffEntry{DiffEntry: localipc.DiffEntry{Path: d.path, Status: d.status},
			Additions: d.added, Deletions: d.deleted, Binary: d.binary}
		if d.regular() {
			e.EntryID = fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s\x00%s", m.WorkspaceID, m.SHA256, m.BeforeOID, m.AfterOID, d.path)))
		}
		var p localipc.DiffPreview
		var err error
		if m.Kind == session.CheckpointNative {
			p, err = c.nativeCheckpointDiff(m, d, &e)
		} else if q.EntryID != "" && q.EntryID == e.EntryID {
			p, err = g.previewCheckpoint(ctx, m, d)
		}
		if err != nil {
			return CheckpointDiff{}, err
		}
		if q.EntryID != "" && q.EntryID == e.EntryID {
			p.EntryID = e.EntryID
			page.Preview = &p
		}
		page.Entries = append(page.Entries, e)
	}
	if q.EntryID != "" && page.Preview == nil {
		return CheckpointDiff{}, errDiffStale
	}
	return page, nil
}

func (g checkpointGit) previewCheckpoint(ctx context.Context, m session.CheckpointMeta, d checkpointChange) (localipc.DiffPreview, error) {
	var p localipc.DiffPreview
	for _, oid := range []string{d.before, d.after} {
		if oid == "" {
			continue
		}
		raw, err := g.run(ctx, "cat-file", "-s", oid)
		size, parseErr := strconv.ParseUint(gitLine(raw), 10, 64)
		if err != nil || parseErr != nil {
			return p, session.ErrCheckpointUnavailable
		}
		if size > diffFileLimit {
			p.Kind = "too_large"
			return p, nil
		}
	}
	if d.binary {
		p.Kind = "binary"
		return p, nil
	}
	patch, err := g.run(ctx, append(checkpointDiffArgs(), "-U3", "--src-prefix=a/", "--dst-prefix=b/", m.BeforeOID, m.AfterOID, "--", d.path)...)
	switch {
	case err != nil && err != errDiffOutputLimit:
		return p, err
	case err == errDiffOutputLimit || len(patch) > localipc.MaxDiffTextBytes:
		p.Kind = "too_large"
	case bytes.IndexByte(patch, 0) >= 0 || !utf8.Valid(patch):
		p.Kind = "binary"
	default:
		p.Kind = "metadata"
		if start := bytes.Index(patch, []byte("\n@@ ")); start >= 0 {
			p.Kind, p.Text = "text", string(patch[start+1:])
		}
	}
	return p, nil
}

func (c *Core) nativeCheckpointDiff(m session.CheckpointMeta, d checkpointChange, e *CheckpointDiffEntry) (localipc.DiffPreview, error) {
	var p localipc.DiffPreview
	var before []byte
	var err error
	store := c.checkpointStore()
	if d.before != "" {
		before, err = store.ReadImage(m.CheckpointKey, d.path, false, d.before)
		if err != nil {
			return p, err
		}
	}
	after, err := store.ReadImage(m.CheckpointKey, d.path, true, d.after)
	if err != nil {
		return p, err
	}
	switch {
	case len(before) > diffFileLimit || len(after) > diffFileLimit:
		e.TooLarge, p.Kind = true, "too_large"
	case bytes.IndexByte(before, 0) >= 0 || bytes.IndexByte(after, 0) >= 0 || !utf8.Valid(before) || !utf8.Valid(after):
		e.Binary, p.Kind = true, "binary"
	case bytes.Equal(before, after):
		p.Kind = "metadata"
	default:
		p.Kind = "text"
		p.Text, e.Additions, e.Deletions = nativeHunk(string(before), string(after))
		if len(p.Text) > localipc.MaxDiffTextBytes {
			e.TooLarge, p.Kind, p.Text = true, "too_large", ""
		}
	}
	return p, nil
}

// One replacement hunk with three lines of context. No Git installation is
// required for Native fallback, including a missing final newline.
func nativeHunk(before, after string) (string, uint64, uint64) {
	lines := func(s string) []string {
		v := strings.SplitAfter(s, "\n")
		if v[len(v)-1] == "" {
			v = v[:len(v)-1]
		}
		return v
	}
	old, next := lines(before), lines(after)
	i, a, b := 0, len(old), len(next)
	for i < a && i < b && old[i] == next[i] {
		i++
	}
	for a > i && b > i && old[a-1] == next[b-1] {
		a--
		b--
	}
	left, right := max(0, i-3), min(3, len(old)-a)
	location := func(n int) string {
		count := n + right - left
		if count == 0 {
			return fmt.Sprintf("%d,0", left)
		}
		return fmt.Sprintf("%d,%d", left+1, count)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "@@ -%s +%s @@\n", location(a), location(b))
	write := func(prefix byte, lines []string) {
		for _, line := range lines {
			if out.Len() > localipc.MaxDiffTextBytes {
				break
			}
			out.WriteByte(prefix)
			out.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				out.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}
	write(' ', old[left:i])
	write('-', old[i:a])
	write('+', next[i:b])
	write(' ', old[a:a+right])
	return out.String(), uint64(b - i), uint64(a - i)
}
