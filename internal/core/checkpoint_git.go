package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func checkpointRef(k session.CheckpointKey) string {
	prefix := "refs/starscode/checkpoints/" + k.TreeID + "/"
	if k.NodeID == "" {
		return prefix + strconv.FormatInt(k.StartSeq, 10)
	}
	return fmt.Sprintf("%snodes/%x/%d", prefix, sha256.Sum256([]byte(k.NodeID)), k.AttemptNo)
}

// openDiffGit already rejects redirected stores, includes and filter.* config.
// Every write uses the same process supervision and isolation as Git queries.
type checkpointGit struct {
	diffGit
	root string
	env  []string
}

func (g checkpointGit) stream(ctx context.Context, dst io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := gitCommand(g.program, g.root, nil, append([]string{
		"-c", "core.logAllRefUpdates=false", "-c", "core.splitIndex=false", "-c", "core.autocrlf=false",
		"-c", "color.ui=false", "-c", "commit.gpgSign=false", "-c", "credential.helper=",
		"-c", "user.name=StarsCode", "-c", "user.email=checkpoint@starscode.invalid",
	}, args...)...)
	cmd.Env = append(cmd.Env, g.env...)
	cmd.Stdout, cmd.Stderr = dst, io.Discard
	if _, err := g.core.waitGit(ctx, nil, cmd, nil); err != nil {
		return errors.Join(errGitFailed, ctx.Err())
	}
	return nil
}

func (g checkpointGit) run(ctx context.Context, args ...string) ([]byte, error) {
	var out diffOutput
	if err := g.stream(ctx, &out, args...); err != nil {
		return nil, err
	}
	if out.overflow {
		return nil, errDiffOutputLimit
	}
	return out.data, nil
}

func (g checkpointGit) oid(ctx context.Context, args ...string) (string, error) {
	raw, err := g.run(ctx, args...)
	if err != nil {
		return "", err
	}
	oid := gitLine(raw)
	if !objectIDPattern.MatchString(oid) {
		return "", errGitFailed
	}
	return oid, nil
}

// Build the index in a disposable Git directory. Its highest-priority
// attributes preserve raw disk bytes even when .gitattributes requests
// CRLF, ident, encodings or filters. Never edit the user's attributes.
// A baseline read stores even new blobs only in the disposable directory.
func (g checkpointGit) diskTree(ctx context.Context, temp string, readOnly bool) (checkpointGit, string, error) {
	raw, err := g.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-object-format")
	if err != nil {
		return g, "", err
	}
	common, format, ok := strings.Cut(gitLine(raw), "\n")
	common = filepath.Clean(strings.TrimSuffix(common, "\r"))
	if !ok || format != "sha1" && format != "sha256" || !localDiffPath(common) {
		return g, "", errUnsafeRepository
	}
	if _, id, err := directGitDirectory(common); err != nil || id != g.commonID {
		return g, "", errUnsafeRepository
	}
	raw, err = g.run(ctx, "rev-parse", "--revs-only", "HEAD")
	if err != nil {
		return g, "", err
	}
	head := gitLine(raw)
	if head == "" {
		if _, err := g.run(ctx, "symbolic-ref", "--quiet", "HEAD"); err != nil {
			return g, "", errGitFailed
		}
	} else if !objectIDPattern.MatchString(head) {
		return g, "", errGitFailed
	}
	if pathsecurity.Contains(g.root, temp) {
		return g, "", errUnsafeRepository
	}
	if _, err := g.run(ctx, "init", "--quiet", "--template=", "--object-format="+format, "--", temp); err != nil {
		return g, "", err
	}
	admin := filepath.Join(temp, ".git")
	if err := os.MkdirAll(filepath.Join(admin, "info"), 0700); err != nil {
		return g, "", err
	}
	if err := os.WriteFile(filepath.Join(admin, "info", "attributes"), []byte("* -filter -text -crlf -ident !eol !working-tree-encoding\n"), 0600); err != nil {
		return g, "", err
	}
	g.env = []string{
		"GIT_DIR=" + admin, "GIT_WORK_TREE=" + g.root, "GIT_INDEX_FILE=" + filepath.Join(admin, "index"),
	}
	objects := filepath.Join(common, "objects")
	if readOnly {
		if err := os.WriteFile(filepath.Join(admin, "objects", "info", "alternates"), []byte(filepath.ToSlash(objects)+"\n"), 0600); err != nil {
			return g, "", err
		}
	} else {
		g.env = append(g.env, "GIT_OBJECT_DIRECTORY="+objects)
	}
	if head == "" {
		head = "--empty"
	}
	if _, err := g.run(ctx, "read-tree", head); err != nil {
		return g, "", err
	}
	if _, err := g.run(ctx, "-c", "core.excludesFile="+filepath.Join(common, "info", "exclude"), "add", "-A", "--", "."); err != nil {
		return g, "", err
	}
	tree, err := g.oid(ctx, "write-tree")
	return g, tree, err
}

func (g checkpointGit) capture(ctx context.Context, parent string) (string, error) {
	temp, err := os.MkdirTemp("", "starscode-checkpoint-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	isolated, tree, err := g.diskTree(ctx, temp, false)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "--no-gpg-sign", "-m", "StarsCode checkpoint"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	return isolated.oid(ctx, args...)
}

// Keep the inventory in memory only until the delta is known. Enumerate
// the actual directory entries, including ignored names, but never open
// ignored files or descend into directories outside the before tree.
type checkpointInventory struct {
	stamps  map[string]string
	entries map[string]bool // true only for a fully enumerated directory
}

func (g checkpointGit) inventory(ctx context.Context, oid string) (checkpointInventory, error) {
	var names strings.Builder
	var inv checkpointInventory
	if err := g.stream(ctx, &names, "ls-tree", "-r", "-z", "--name-only", oid); err != nil {
		return inv, err
	}
	root, err := os.OpenRoot(g.root)
	if err != nil {
		return inv, err
	}
	defer root.Close()
	dirs := map[string]bool{".": true}
	inv.stamps = make(map[string]string)
	inv.entries = make(map[string]bool)
	for name := range strings.SplitSeq(names.String(), "\x00") {
		if !localipc.ValidDiffPath(name) {
			continue
		}
		inv.stamps[name] = ""
		for dir := path.Dir(name); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		key := strings.ToLower(name)
		_, ambiguous := inv.entries[key]
		descend := entry.IsDir() && dirs[name]
		inv.entries[key] = descend && !ambiguous
		if descend {
			return nil
		}
		// An unvisited directory blocks proof of absence for its entire
		// subtree, even if a later .gitignore change exposes just one file.
		if entry.IsDir() {
			return fs.SkipDir
		}
		if _, tracked := inv.stamps[name]; tracked && entry.Type().IsRegular() {
			if f, info, err := openCheckpointFile(ctx, root, name); err == nil {
				inv.stamps[name], _ = checkpointFileStamp(f, info)
				f.Close()
			}
		}
		return nil
	})
	return inv, err
}

func (inv checkpointInventory) before(d checkpointChange) (string, bool) {
	if d.before != "" {
		stamp := inv.stamps[d.path]
		return stamp, stamp != ""
	}
	name := strings.ToLower(d.path)
	if _, existed := inv.entries[name]; existed {
		return "", false
	}
	// A missing path is proved absent only by a complete listing of
	// the nearest existing ancestor, including the workspace root.
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if listed, found := inv.entries[dir]; found || dir == "." {
			return "", listed
		}
	}
}

func (g checkpointGit) publish(ctx context.Context, k session.CheckpointKey, oid, expected string) error {
	// An empty expected value means the ref must not exist. Never follow
	// a symbolic checkpoint ref to a user-owned branch.
	_, err := g.run(ctx, "update-ref", "--no-deref", checkpointRef(k), oid, expected)
	return err
}

func (g checkpointGit) verify(ctx context.Context, m session.CheckpointMeta) error {
	raw, err := g.run(ctx, "rev-parse", "--verify", checkpointRef(m.CheckpointKey))
	if err != nil || gitLine(raw) != m.AfterOID {
		return errors.Join(session.ErrCheckpointUnavailable, err)
	}
	return nil
}

// Delete only this tree's numeric slots and node attempts. Match the observed
// old OID in one transaction, including when retrying after a partial cleanup.
func (g checkpointGit) removeRefs(ctx context.Context, tree string, keys map[string]bool) error {
	prefix := "refs/starscode/checkpoints/" + tree + "/"
	raw, err := g.run(ctx, "for-each-ref", "--format=%(objectname) %(refname) %(symref)", prefix)
	if err != nil {
		return err
	}
	var input strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(strings.TrimSuffix(line, "\r"), " ")
		if len(fields) != 3 || fields[2] != "" || !objectIDPattern.MatchString(fields[0]) || !strings.HasPrefix(fields[1], prefix) {
			return errUnsafeRepository
		}
		name := strings.TrimPrefix(fields[1], prefix)
		if keys != nil && !keys[fields[1]] {
			continue
		}
		if id, ok := strings.CutPrefix(name, "nodes/"); ok {
			digest, attempt, found := strings.Cut(id, "/")
			if !found || len(digest) != 64 || !objectIDPattern.MatchString(digest) {
				continue
			}
			name = attempt
		}
		seq, err := strconv.ParseInt(name, 10, 64)
		if err != nil || seq <= 0 || strconv.FormatInt(seq, 10) != name {
			continue
		}
		fmt.Fprintf(&input, "delete %s %s\n", fields[1], fields[0])
	}
	if input.Len() == 0 {
		return nil
	}
	_, err = g.diffGit.run(ctx, g.root, []byte(input.String()), "-c", "core.logAllRefUpdates=false", "update-ref", "--no-deref", "--stdin")
	return err
}
