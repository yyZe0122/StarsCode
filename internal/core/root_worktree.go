package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

var (
	ErrRootWorktreeBaseChanged = errors.New("local base branch is missing or changed, select it again")
	ErrRootWorktreeIdentity    = errors.New("root worktree repository, directory or registration changed")
	ErrRootWorktreeCleaned     = errors.New("root worktree was cleaned, only history is available")
	ErrRootWorktreeBusy        = errors.New("root worktree has an active session or lease")
	ErrRootWorktreeDirty       = errors.New("root worktree contains changes, untracked or ignored files")
)

type RootWorktreeBranch struct {
	Ref string // full refs/heads/... name
	OID string
}

type RootWorktreeBranches struct {
	ProjectRoot, ProjectKey, ProjectToken string
	HeadRef, HeadOID, DefaultRef          string
	Branches                              []RootWorktreeBranch
}

// ID is a fresh session.NewID() for each intent. Keep it unchanged on retry.
// Echo the selected project token and exact branch pair from the listing.
type RootWorktreeCreate struct {
	ID, ProjectRoot, ProjectToken string
	BaseRef, BaseOID, Name        string
}

func (c *Core) RootWorktrees() session.RootWorktreeStore {
	return session.NewRootWorktreeStore(c.configDir, c.ephemeral)
}

// ProjectKey is shared with session indexing. The selection token also binds
// the actual .git directory, which can be replaced without moving the project.
func rootWorktreeToken(root, id, commonID string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(root+"\x00"+id+"\x00"+commonID)))
}

type rootWorktreeProject struct {
	root, id string
	git      diffGit
}

func (c *Core) rootWorktreeProject(ctx context.Context, path string) (rootWorktreeProject, error) {
	var empty rootWorktreeProject
	if c.ephemeral {
		return empty, session.ErrRootWorktreeUnavailable
	}
	if !localipc.ValidGitWorkspace(path) || !localDiffPath(path) || !recordedWorktreePath(filepath.FromSlash(path)) {
		return empty, errInvalidWorkspace
	}
	root, _, id, err := gitDirectory(path)
	if err != nil || !sameWorktreePath(root, path) {
		return empty, errors.Join(errInvalidWorkspace, err)
	}
	if err := pathsecurity.CheckOutsideGit(filepath.Dir(root)); err != nil {
		return empty, fmt.Errorf("cannot create a root worktree inside another repository: %w", err)
	}
	config, err := pathsecurity.RealPath(c.configDir)
	if err != nil || pathsecurity.Contains(config, root) || pathsecurity.Contains(root, config) {
		return empty, errors.Join(errInvalidWorkspace, err)
	}
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if errors.Is(err, os.ErrNotExist) {
		return empty, fmt.Errorf("project is not a Git repository: %w", errNotGitRoot)
	}
	if err != nil || !info.IsDir() || diffRedirected(info) {
		return empty, errors.Join(errors.New("select the main Git checkout to create a root worktree"), err)
	}
	git, err := c.openDiffGit(ctx, root, id)
	if err != nil {
		return empty, errors.Join(errors.New("cannot verify project Git repository"), err)
	}
	return rootWorktreeProject{root: root, id: id, git: git}, nil
}

func (c *Core) ListRootWorktreeBranches(ctx context.Context, project string) (RootWorktreeBranches, error) {
	w, err := c.rootWorktreeProject(ctx, project)
	if err != nil {
		return RootWorktreeBranches{}, err
	}
	return w.branches(ctx)
}

func (w rootWorktreeProject) branches(ctx context.Context) (RootWorktreeBranches, error) {
	out := RootWorktreeBranches{ProjectRoot: w.root, ProjectKey: workspaceKey(w.id),
		ProjectToken: rootWorktreeToken(w.root, w.id, w.git.commonID)}
	raw, err := w.git.run(ctx, w.root, nil, "for-each-ref", "--sort=refname",
		"--format=%(refname)%00%(objectname)%00%(objecttype)%00%(symref)%00%(HEAD)", "refs/heads/", "refs/remotes/origin/HEAD")
	if err != nil {
		return out, fmt.Errorf("cannot list local Git branches: %w", err)
	}
	var origin string
	for line := range strings.SplitSeq(gitLine(raw), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(strings.TrimSuffix(line, "\r"), "\x00")
		if len(fields) != 5 {
			return out, errGitFailed
		}
		if fields[0] == "refs/remotes/origin/HEAD" {
			if name, ok := strings.CutPrefix(fields[3], "refs/remotes/origin/"); ok {
				origin = "refs/heads/" + name
			}
			continue
		}
		name, local := strings.CutPrefix(fields[0], "refs/heads/")
		if !local || fields[3] != "" || fields[2] != "commit" {
			continue
		}
		if !localipc.ValidGitBranch(name) || !objectIDPattern.MatchString(fields[1]) {
			return out, errUnsafeRepository
		}
		out.Branches = append(out.Branches, RootWorktreeBranch{Ref: fields[0], OID: fields[1]})
		if fields[4] == "*" {
			out.HeadRef, out.HeadOID = fields[0], fields[1]
		}
	}
	if len(out.Branches) == 0 {
		return out, errRootNoBranches
	}
	if out.HeadRef == "" {
		raw, err := w.git.run(ctx, w.root, nil, "rev-parse", "--revs-only", "HEAD")
		if err != nil || len(raw) > 0 && !objectIDPattern.MatchString(gitLine(raw)) {
			return out, errGitFailed
		}
		out.HeadOID = gitLine(raw)
	}
	// Prefer the local counterpart of origin/HEAD. Never contact a remote.
	for _, ref := range []string{origin, out.HeadRef, "refs/heads/main", "refs/heads/master", out.Branches[0].Ref} {
		for _, b := range out.Branches {
			if b.Ref == ref {
				out.DefaultRef = ref
				return out, nil
			}
		}
	}
	return out, nil
}

func rootWorktreeSlug(name string) string {
	var slug strings.Builder
	separator := false
	for _, r := range strings.ToLower(name) {
		if slug.Len() >= 48 {
			break
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			separator = slug.Len() > 0
			continue
		}
		if separator {
			slug.WriteByte('-')
			separator = false
		}
		slug.WriteRune(r)
	}
	if slug.Len() == 0 {
		return "work"
	}
	if !filepath.IsLocal(slug.String()) {
		return "work-" + slug.String()
	}
	return slug.String()
}

func (refs RootWorktreeBranches) selectBranch(req RootWorktreeCreate, slug string) (string, error) {
	if refs.ProjectToken != req.ProjectToken {
		return "", ErrRootWorktreeIdentity
	}
	matched := false
	used := make(map[string]bool)
	for _, b := range refs.Branches {
		matched = matched || b.Ref == req.BaseRef && b.OID == req.BaseOID
		name, ok := strings.CutPrefix(strings.ToLower(b.Ref), "refs/heads/starscode/")
		if ok {
			// A child ref also prevents creating its parent as a branch.
			first, _, _ := strings.Cut(name, "/")
			used[first] = true
		}
	}
	if !matched {
		return "", ErrRootWorktreeBaseChanged
	}
	name := slug
	for n := 2; used[name]; n++ {
		name = fmt.Sprintf("%s-%d", slug, n)
	}
	return "starscode/" + name, nil
}

func (c *Core) CreateRootWorktree(ctx context.Context, req RootWorktreeCreate) (session.RootWorktree, error) {
	var empty session.RootWorktree
	if c.ephemeral {
		return empty, session.ErrRootWorktreeUnavailable
	}
	name, ok := strings.CutPrefix(req.BaseRef, "refs/heads/")
	if !idPattern.MatchString(req.ID) || !ok || !localipc.ValidGitBranch(name) || !objectIDPattern.MatchString(req.BaseOID) ||
		!localipc.ValidGitWorkspace(req.ProjectRoot) || !recordedWorktreePath(req.ProjectRoot) ||
		!utf8.ValidString(req.Name) || len(req.Name) > 1024 || req.ProjectToken == "" {
		return empty, errors.New("invalid root worktree creation request")
	}
	root, err := c.worktreeRoot()
	if err != nil {
		return empty, err
	}
	slug := rootWorktreeSlug(req.Name)
	created := false
	m, err := c.RootWorktrees().Create(ctx, req.ID, func() (session.RootWorktree, error) {
		w, err := c.rootWorktreeProject(ctx, req.ProjectRoot)
		if err != nil {
			return empty, err
		}
		refs, err := w.branches(ctx)
		if err != nil {
			return empty, err
		}
		branch, err := refs.selectBranch(req, slug)
		if err != nil {
			return empty, err
		}
		m := session.RootWorktree{
			ID: req.ID, ProjectRoot: w.root, ProjectID: w.id, ProjectKey: refs.ProjectKey,
			CommonDir: filepath.Join(w.root, ".git"), CommonID: w.git.commonID,
			Branch: branch, Slug: slug, BaseRef: req.BaseRef, BaseOID: req.BaseOID,
			Status: session.RootWorktreeActive, CreatedAt: time.Now().UTC(),
		}
		m.Directory = filepath.Join(root, m.DirectoryName())
		m.RegistrationDir = filepath.Join(m.CommonDir, "worktrees", m.DirectoryName())
		// Refuse a checkout whose creation receipt could never be delivered.
		if _, err := localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: rootWorktreeReceipt(m)}); err != nil {
			return empty, localipc.CommandError("receipt_too_large")
		}
		created = true
		return c.addRootWorktree(ctx, w.git, m)
	})
	if err != nil {
		return empty, err
	}
	if !created {
		if m.ProjectRoot != req.ProjectRoot || rootWorktreeToken(m.ProjectRoot, m.ProjectID, m.CommonID) != req.ProjectToken ||
			m.BaseRef != req.BaseRef || m.BaseOID != req.BaseOID || m.Slug != slug {
			return empty, errRootIDConflict
		}
		if _, _, err := c.verifyRootWorktree(ctx, m); err != nil {
			return empty, err
		}
	}
	return m, nil
}
