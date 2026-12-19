package core

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

var ErrRewindConflict = errors.New("checkpoint conflicts with the workspace or selected history")

type CodeRewindPreview struct {
	Token      string
	Paths      []string
	Conflicts  []string
	NativeOnly bool
}

type rewindFile struct {
	// expected is the newest after image; target walks backwards through
	// every affected turn. Only the final target is published.
	expected, target         string
	stamp, targetStamp, mode string
	key                      session.CheckpointKey
	permissions              os.FileMode
	temp                     string
}

type rewindPlan struct {
	CodeRewindPreview
	workspace checkpointWorkspace
	files     map[string]*rewindFile
}

func openCheckpointFile(ctx context.Context, root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if !localipc.ValidDiffPath(name) {
		return nil, nil, errUnsafeRepository
	}
	if err := checkDiffParents(ctx, root.Name(), name); err != nil && err != errDiffStale {
		return nil, nil, err
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if diffRedirected(info) || !info.Mode().IsRegular() {
		return nil, nil, errUnsafeRepository
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(opened, info) || !singleLinkWorkflowFile(f, opened) {
		f.Close()
		return nil, nil, errUnsafeRepository
	}
	return f, opened, nil
}

func checkpointFileStamp(f *os.File, info os.FileInfo) (string, error) {
	id, err := directoryID(f, info)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s/%d/%d/%d", id, info.Size(), info.Mode(), info.ModTime().UnixNano()))), nil
}

func checkpointStamp(workspace, name string) (string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, info, err := openCheckpointFile(context.Background(), root, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return checkpointFileStamp(f, info)
}

// Match the raw image, not a filtered worktree diff. SHA-1 is used only
// for Git repositories whose object format is SHA-1.
func checkpointMatches(f *os.File, size int64, digest string, git bool) bool {
	var h hash.Hash = sha256.New()
	if git {
		if len(digest) == sha1.Size*2 {
			h = sha1.New()
		}
		fmt.Fprintf(h, "blob %d\x00", size)
	}
	n, err := io.Copy(h, f)
	return err == nil && n == size && fmt.Sprintf("%x", h.Sum(nil)) == digest
}

func (p *rewindPlan) matchesDisk(ctx context.Context, root *os.Root, name string) bool {
	d := p.files[name]
	f, info, err := openCheckpointFile(ctx, root, name)
	if err != nil {
		return d.expected == "" && errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	stamp, err := checkpointFileStamp(f, info)
	if err != nil || d.stamp == "" || d.stamp != stamp || !checkpointMatches(f, info.Size(), d.expected, !p.NativeOnly) {
		return false
	}
	d.permissions = info.Mode().Perm()
	return true
}

// turns is the selected root run through the latest root run, in ascending
// start-sequence order, supplied from the verified conversation projection.
// Missing slots cannot silently shorten the rewind range.
func (c *Core) PreviewCodeRewind(ctx context.Context, workspace string, turns []session.CheckpointKey) (CodeRewindPreview, error) {
	p, err := c.planRewind(ctx, workspace, checkpointRange{code: turns})
	return p.CodeRewindPreview, err
}

func (c *Core) planRewind(ctx context.Context, workspace string, selection checkpointRange) (rewindPlan, error) {
	var p rewindPlan
	turns := selection.code
	if selection.retired[selection.selected] {
		return p, session.ErrCheckpointUnavailable
	}
	if len(turns) == 0 || !turns[0].Valid() || turns[0].NodeID != "" {
		return p, session.ErrInvalidTreeInput
	}
	w, err := c.checkpointWorkspace(ctx, workspace)
	if err != nil {
		return p, err
	}
	p.workspace, p.NativeOnly = w, w.git.commonID == ""
	store := c.checkpointStore()
	items, err := store.List(turns[0].TreeID)
	if err != nil {
		return p, err
	}
	p.files = make(map[string]*rewindFile)
	conflicts := make(map[string]bool)
	// Walk authenticated replacements backwards. A user-created file with
	// identical bytes has no such link to the previous turn's identity.
	type identity struct{ path, stamp string }
	restored := make(map[identity]string)
	token := sha256.New()
	j := len(turns)
	for _, m := range slices.Backward(items) {
		if m.NodeID != "" || m.StartSeq < turns[0].StartSeq {
			continue
		}
		if applied, retired := selection.retired[m.CheckpointKey]; retired {
			if applied && w.matches(m) {
				io.WriteString(token, m.SHA256)
				for name, stamp := range m.RestoredStamps {
					if latest, ok := restored[identity{name, stamp}]; ok {
						stamp = latest
					}
					restored[identity{name, m.BeforeStamps[name]}] = stamp
				}
			}
			continue
		}
		j--
		if j < 0 || m.CheckpointKey != turns[j] {
			return p, session.ErrCheckpointUnavailable
		}
		changes, err := w.changes(ctx, m)
		if err != nil {
			return p, err
		}
		io.WriteString(token, m.SHA256)
		var blobs []string
		for _, d := range changes {
			if err := ctx.Err(); err != nil {
				return p, err
			}
			if !d.regular() {
				return p, errors.Join(session.ErrCheckpointUnavailable, errUnsafeRepository)
			}
			if p.NativeOnly {
				if d.before != "" {
					if _, err := store.ReadImage(m.CheckpointKey, d.path, false, d.before); err != nil {
						return p, err
					}
				}
				if _, err := store.ReadImage(m.CheckpointKey, d.path, true, d.after); err != nil {
					return p, err
				}
			} else {
				blobs = append(blobs, d.before, d.after)
			}
			stamp := m.Stamps[d.path]
			if latest, ok := restored[identity{d.path, stamp}]; ok {
				stamp = latest
			}
			file, seen := p.files[d.path]
			if !seen {
				file = &rewindFile{expected: d.after, stamp: stamp, permissions: 0600}
				p.files[d.path] = file
			}
			before, proven := m.BeforeStamps[d.path]
			if !proven || (before == "") != (d.before == "") || d.mixed ||
				seen && (file.target != d.after || file.mode != d.newMode || file.targetStamp != stamp) {
				conflicts[d.path] = true
			}
			file.targetStamp = before
			file.target, file.mode, file.key = d.before, d.oldMode, m.CheckpointKey
		}
		if len(blobs) > 0 {
			// Also verify the existence and type of every intermediate image.
			if _, err := w.git.largeBlob(ctx, w.root, blobs); err != nil {
				return p, errors.Join(session.ErrCheckpointUnavailable, err)
			}
		}
	}
	if j != 0 {
		return p, session.ErrCheckpointUnavailable
	}
	root, err := os.OpenRoot(w.root)
	if err != nil {
		return p, err
	}
	defer root.Close()
	p.Paths = slices.Sorted(maps.Keys(p.files))
	for _, name := range p.Paths {
		if conflicts[name] || !p.matchesDisk(ctx, root, name) {
			p.Conflicts = append(p.Conflicts, name)
		}
	}
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if len(p.Conflicts) > 0 {
		return p, ErrRewindConflict
	}
	p.Token = fmt.Sprintf("%x", token.Sum(nil))
	return p, nil
}

func (p *rewindPlan) stage(ctx context.Context, root *os.Root, store session.CheckpointStore, name string) error {
	d := p.files[name]
	if d.target == "" {
		return nil
	}
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".starscode-rewind-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	d.temp = tmp
	mode := d.permissions
	if p.NativeOnly {
		var data []byte
		data, err = store.ReadImage(d.key, name, false, d.target)
		if err == nil {
			_, err = f.Write(data)
		}
	} else {
		if d.mode == "100755" {
			mode |= 0100 | (mode&0444)>>2
		} else {
			mode &^= 0111
		}
		err = p.workspace.git.stream(ctx, f, "cat-file", "blob", d.target)
		if err == nil {
			info, statErr := f.Stat()
			if _, err = f.Seek(0, io.SeekStart); err == nil && (statErr != nil || !checkpointMatches(f, info.Size(), d.target, true)) {
				err = session.ErrCheckpointUnavailable
			}
		}
	}
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// ApplyCodeRewind replays the plan from storage, stages every replacement,
// then rechecks all paths before the first publication. A late OS error
// reports the exact prefix already published; no blind compensating writes.
func (c *Core) ApplyCodeRewind(ctx context.Context, workspace string, turns []session.CheckpointKey, token string) (applied []string, err error) {
	return c.applyCodeRewind(ctx, workspace, checkpointRange{code: turns}, token)
}

func (c *Core) applyCodeRewind(ctx context.Context, workspace string, turns checkpointRange, token string) (applied []string, err error) {
	p, err := c.planRewind(ctx, workspace, turns)
	if err != nil {
		return nil, err
	}
	if token == "" || token != p.Token {
		return nil, ErrRewindConflict
	}
	root, err := os.OpenRoot(p.workspace.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	defer func() {
		for _, d := range p.files {
			if d.temp != "" {
				err = errors.Join(err, root.Remove(d.temp))
			}
		}
	}()
	store := c.checkpointStore()
	replacements := make(map[session.CheckpointKey]map[string]string)
	for _, name := range p.Paths {
		if err := p.stage(ctx, root, store, name); err != nil {
			return nil, err
		}
		// Bind the staged file, never sample a user's later replacement.
		// Only a committed code rewind makes these stamps authoritative.
		if d := p.files[name]; d.temp != "" && turns.retired != nil {
			stamp, err := checkpointStamp(p.workspace.root, filepath.ToSlash(d.temp))
			if err != nil {
				return nil, err
			}
			if replacements[d.key] == nil {
				replacements[d.key] = make(map[string]string)
			}
			replacements[d.key][name] = stamp
		}
	}
	for key, stamps := range replacements {
		if err := store.RecordRestoration(key, stamps); err != nil {
			return nil, err
		}
	}
	for _, name := range p.Paths {
		if !p.matchesDisk(ctx, root, name) {
			return nil, ErrRewindConflict
		}
	}
	for _, name := range p.Paths {
		if err := ctx.Err(); err != nil {
			return applied, err
		}
		if !p.matchesDisk(ctx, root, name) {
			return applied, ErrRewindConflict
		}
		d := p.files[name]
		switch {
		case d.target == "" && d.expected == "":
			continue
		case d.target == "":
			err = root.Remove(name)
		case d.expected == "":
			// Create exclusively. A file created after the check must win.
			err = root.Link(d.temp, name)
		default:
			err = root.Rename(d.temp, name)
			if err == nil {
				d.temp = ""
			}
		}
		if err != nil {
			return applied, err
		}
		applied = append(applied, name)
	}
	return applied, nil
}
