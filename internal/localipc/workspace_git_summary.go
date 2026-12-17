package localipc

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	WorkspaceGitSummary  = "workspace_git_summary"
	MaxGitSubrepos       = 32
	MaxGitSummaryEntries = 10_000
	MaxGitLineCount      = 1<<53 - 1 // Exact JSON integers in the desktop client.
)

type workspaceGitSummaryHost interface {
	WorkspaceGitSummary(context.Context, WorkspaceGitSummaryParams) (WorkspaceGitSummaryResult, error)
}

type WorkspaceGitSummaryParams struct {
	Workspace string `json:"workspace"`
}

type WorkspaceGitSummaryResult struct {
	WorkspaceGitSummary WorkspaceGitSummaryPage `json:"workspace_git_summary"`
}

type WorkspaceGitSummaryPage struct {
	GitSummary
	Subrepos []GitSubrepo `json:"subrepos"`
}

type GitSubrepo struct {
	Path string `json:"path"`
	GitSummary
}

type GitSummary struct {
	HeadState         string   `json:"head_state"`
	Branch            string   `json:"branch,omitempty"`
	ShortSHA          string   `json:"short_sha,omitempty"`
	Additions         uint64   `json:"additions"`
	Deletions         uint64   `json:"deletions"`
	UntrackedCount    uint32   `json:"untracked_count"`
	Incomplete        bool     `json:"incomplete"`
	IncompleteReasons []string `json:"incomplete_reasons"`
}

var errGitSummary = errors.New("localipc: invalid workspace Git summary")

func workspaceGitMethod(method string) bool {
	return method == WorkspaceDiff || method == WorkspaceGitSummary
}

func decodeWorkspaceGitSummaryParams(o object) (WorkspaceGitSummaryParams, error) {
	var p WorkspaceGitSummaryParams
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace)}, nil) != nil || !ValidGitWorkspace(p.Workspace) {
		return WorkspaceGitSummaryParams{}, errGitSummary
	}
	return p, nil
}

func ValidGitWorkspace(path string) bool {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, "//") {
		return false
	}
	volume := filepath.VolumeName(path)
	if filepath.Separator == '\\' && (len(volume) != 2 || volume[1] != ':' ||
		!strings.Contains("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", volume[:1])) {
		return false
	}
	rel := strings.Trim(filepath.ToSlash(path[len(volume):]), "/")
	return rel == "" || validGitPath(rel)
}

func validGitPath(path string) bool {
	return ValidDiffPath(path) && (filepath.Separator != '\\' ||
		!strings.ContainsAny(path, "<>\"|?*") && !strings.ContainsFunc(path, func(r rune) bool { return r < 32 }))
}

func ValidGitSubrepo(name string) bool {
	return len(name) <= 1024 && !strings.ContainsAny(name, "/\r\n") && validGitPath(name)
}

func ValidGitBranch(name string) bool {
	if name == "" || name == "HEAD" || len(name) > 1024 || !utf8.ValidString(name) ||
		strings.HasPrefix(name, "-") || strings.HasSuffix(name, ".") || strings.Contains(name, "..") ||
		strings.Contains(name, "@{") || strings.ContainsAny(name, " ~^:?*[\\") ||
		strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (s *GitSummary) decode(raw []byte, key string, extra any) error {
	o, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) || o.decode(map[string]any{
		"head_state": &s.HeadState, "additions": &s.Additions, "deletions": &s.Deletions,
		"untracked_count": &s.UntrackedCount, "incomplete": &s.Incomplete,
		"incomplete_reasons": &s.IncompleteReasons, key: extra,
	}, map[string]any{"branch": &s.Branch, "short_sha": &s.ShortSHA}) != nil ||
		(o["branch"] != nil) != (s.HeadState == "branch") || (o["short_sha"] != nil) != (s.HeadState != "unborn") {
		return errGitSummary
	}
	return nil
}

func (s *GitSubrepo) UnmarshalJSON(raw []byte) error {
	return s.GitSummary.decode(raw, "path", &s.Path)
}

func (v *WorkspaceGitSummaryPage) UnmarshalJSON(raw []byte) error {
	if err := v.GitSummary.decode(raw, "subrepos", &v.Subrepos); err != nil {
		return err
	}
	return v.validate()
}

func (v WorkspaceGitSummaryPage) validate() error {
	if v.Subrepos == nil || len(v.Subrepos) > MaxGitSubrepos || !v.GitSummary.valid(true) {
		return errGitSummary
	}
	last := ""
	for _, sub := range v.Subrepos {
		if sub.Path <= last || !ValidGitSubrepo(sub.Path) || !sub.GitSummary.valid(false) {
			return errGitSummary
		}
		last = sub.Path
	}
	return nil
}

func (s GitSummary) valid(parent bool) bool {
	switch s.HeadState {
	case "branch":
		if !ValidGitBranch(s.Branch) {
			return false
		}
	case "detached", "unborn":
		if s.Branch != "" {
			return false
		}
	default:
		return false
	}
	if s.HeadState == "unborn" {
		if s.ShortSHA != "" {
			return false
		}
	} else if len(s.ShortSHA) < 7 || len(s.ShortSHA) > 12 || strings.Trim(s.ShortSHA, "0123456789abcdef") != "" {
		return false
	}
	if s.Additions > MaxGitLineCount || s.Deletions > MaxGitLineCount || s.UntrackedCount > MaxGitSummaryEntries ||
		s.IncompleteReasons == nil || s.Incomplete != (len(s.IncompleteReasons) != 0) {
		return false
	}
	for i, reason := range s.IncompleteReasons {
		switch reason {
		case "binary", "conflicts", "truncated", "unreadable":
		case "subrepo_limit":
			if !parent {
				return false
			}
		default:
			return false
		}
		if slices.Contains(s.IncompleteReasons[:i], reason) {
			return false
		}
	}
	return true
}

// Correlate private replies without retaining the caller's project path.
type workspaceGitSummaryReply struct{}

func (workspaceGitSummaryReply) matches(value any) bool {
	_, ok := value.(WorkspaceGitSummaryResult)
	return ok
}
