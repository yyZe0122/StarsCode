package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

const (
	searchFileBytes  = 8 << 20
	searchLineBytes  = 2048
	searchFileLimit  = 50000
	unknownEntryMode = ^fs.FileMode(0)
)

type searchReport struct {
	Matches           []string `json:"matches"`
	Truncated         bool     `json:"truncated"`
	TruncationReasons []string `json:"truncation_reasons"`
	ScannedFiles      int      `json:"scanned_files"`
	ScanLimitReached  bool     `json:"scan_limit_reached"`
	SizeLimitReached  bool     `json:"file_size_limit_reached"`
	SkippedIgnored    int      `json:"skipped_ignored"`
	SkippedNonRegular int      `json:"skipped_non_regular"`
	SkippedUnreadable int      `json:"skipped_unreadable"`
	SkippedOversized  int      `json:"skipped_oversized"`
	SkippedNonText    int      `json:"skipped_non_text"`
	IgnoreErrors      int      `json:"ignore_errors"`
}

func (p *searchReport) truncate(reason string) {
	p.Truncated = true
	p.TruncationReasons = append(p.TruncationReasons, reason)
}

func (p searchReport) result(maxBytes int) (JSONResult, error) {
	p.ScanLimitReached = p.ScannedFiles >= searchFileLimit
	p.SizeLimitReached = p.SkippedOversized > 0
	if p.SizeLimitReached {
		p.truncate("file_size_limit")
	}
	full, _ := json.Marshal(p)
	digest := sha256.Sum256(full)
	if len(full) > maxBytes {
		p.truncate("output_limit")
		matches := p.Matches
		p.Matches = nil
		empty, _ := json.Marshal(p)
		if len(empty) > maxBytes {
			return JSONResult{}, fmt.Errorf("search report metadata exceeds the %d-byte output limit", maxBytes)
		}
		// Measure the same JSON encoding that Registry.Execute will use.
		n := sort.Search(len(matches), func(i int) bool {
			p.Matches = matches[:i+1]
			encoded, _ := json.Marshal(p)
			return len(encoded) > maxBytes
		})
		p.Matches = nil
		if n > 0 {
			p.Matches = matches[:n]
		}
	}
	return JSONResult{Value: p, Failed: false, outputDigest: digest}, nil
}

func (r *Registry) search() {
	lang := r.lang
	schema := Schema(`{"path":{"type":"string"},"pattern":{"type":"string","minLength":1},"limit":{"type":"integer","minimum":1,"maximum":1000,"default":200},"respect_gitignore":{"type":"boolean","default":true}}`, "pattern")
	for _, tool := range []struct{ name, description string }{
		{"glob", lang.Text("用 glob 查找文件，** 匹配嵌套目录。可指定搜索路径，默认遵循 .gitignore。", "Find files by glob under an optional path. ** matches nested directories. Respects .gitignore by default.")},
		{"grep", lang.Text("用 Go 正则表达式搜索指定路径下不超过 8 MiB 的 UTF-8 文件。默认遵循 .gitignore。", "Search UTF-8 files up to 8 MiB by Go regular expression under an optional path. Respects .gitignore by default.")},
	} {
		r.Register(Tool{Name: tool.name, Description: tool.description, ReadOnly: true, Schema: schema, Handler: func(ctx context.Context, env Env, raw json.RawMessage) (any, error) {
			return runSearch(ctx, env, raw, tool.name == "grep", r.MaxOutput)
		}})
	}
}

type workspaceSearch struct {
	root             *os.Root
	realRoot         string
	ancestors        map[string]bool
	allowed          func(path string, dir bool) bool
	base             string
	pattern          *regexp.Regexp
	grep             bool
	isolated         bool
	respectGitignore bool
	limit            int
	report           searchReport
}

func runSearch(ctx context.Context, env Env, raw json.RawMessage, grep bool, maxOutput int) (JSONResult, error) {
	var args struct {
		Path             string          `json:"path"`
		Pattern          string          `json:"pattern"`
		Limit            json.RawMessage `json:"limit"`
		RespectGitignore bool            `json:"respect_gitignore"`
	}
	args.RespectGitignore = true
	if err := Decode(raw, &args); err != nil {
		return JSONResult{}, err
	}
	if args.Pattern == "" {
		return JSONResult{}, errors.New("pattern is required")
	}
	limit := 200
	if len(args.Limit) > 0 {
		value := string(args.Limit)
		if strings.Trim(strings.TrimPrefix(value, "-"), "0123456789") != "" {
			return JSONResult{}, errors.New("limit must be an integer")
		}
		if n, err := strconv.Atoi(value); err == nil && n >= 1 && n <= 1000 {
			limit = n
		}
	}
	pattern := args.Pattern
	if !grep {
		pattern = regexp.QuoteMeta(filepath.ToSlash(pattern))
		pattern = strings.NewReplacer(`\*\*/`, `(?s:.*/)?`, `\*\*`, `(?s:.*)`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(pattern)
		pattern = "^" + pattern + "$"
	}
	matcher, err := regexp.Compile(pattern)
	if err != nil {
		return JSONResult{}, err
	}
	if env.Workspace == "" {
		return JSONResult{}, errors.New("search workspace is required")
	}
	workspace, err := filepath.Abs(env.Workspace)
	if err != nil {
		return JSONResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return JSONResult{}, err
	}
	root := env.Worktree
	if root == nil {
		// Only an explicitly selected path can establish an external search
		// root. Links encountered later stay within that root or the workspace.
		if args.Path != "" {
			rawPath := args.Path
			mustBeDir := searchPathRequiresDir(rawPath)
			requested, err := env.FilePath(rawPath)
			if err != nil {
				return JSONResult{}, err
			}
			inside := pathsecurity.Contains(workspace, requested)
			lookup := requested
			if !inside {
				if !filepath.IsAbs(rawPath) {
					return JSONResult{}, fmt.Errorf("search path %q is outside the workspace", rawPath)
				}
				// Check the prefix before resolving links. An absolute link
				// can already resolve inside despite a different root spelling.
				if anchored, ok := searchWorkspaceCaseAlias(workspace, requested); ok {
					lookup, inside = anchored, true
				}
			}
			resolvedInside := pathsecurity.ContainsResolved(workspace, lookup)
			if !inside || !resolvedInside {
				info, err := os.Stat(requested)
				switch {
				case err != nil && inside:
					// A failed lookup does not establish an external root. Let
					// start validate the original components, including file/child.
				case err != nil:
					return JSONResult{}, searchLookupError(rawPath, err)
				case info.IsDir():
					workspace, args.Path = requested, "."
				case mustBeDir:
					return JSONResult{}, fmt.Errorf("search path %q is not a directory", rawPath)
				default:
					// When the real target is outside the workspace, its parent
					// only anchors the file handle; ignore rules there are
					// outside the explicitly selected search root.
					workspace, args.Path = filepath.Dir(requested), filepath.Base(requested)
					if !resolvedInside {
						args.RespectGitignore = false
					}
				}
			}
		}
		root, err = os.OpenRoot(workspace)
		if err != nil {
			return JSONResult{}, fmt.Errorf("open search workspace: %w", err)
		}
		defer root.Close()
	} else {
		if _, err := env.FilePath(orSearchRoot(args.Path)); err != nil {
			return JSONResult{}, searchLookupError(args.Path, err)
		}
		workspace = root.Name()
	}
	workspaceInfo, err := root.Stat(".")
	if err != nil {
		return JSONResult{}, fmt.Errorf("stat search workspace: %w", err)
	}
	start, err := searchPathParts(workspace, workspaceInfo, args.Path)
	if err != nil {
		return JSONResult{}, err
	}

	realRoot, err := pathsecurity.RealPath(workspace)
	if err != nil {
		return JSONResult{}, err
	}
	scan := workspaceSearch{
		root: root, pattern: matcher, grep: grep, limit: limit,
		realRoot: realRoot, ancestors: make(map[string]bool),
		allowed:          env.searchAllowed,
		isolated:         env.Worktree != nil,
		respectGitignore: args.RespectGitignore,
		report:           searchReport{TruncationReasons: []string{}},
	}
	pruned := args.RespectGitignore && args.Path == "" && !scan.isolated && searchWorkspacePruned(workspace, workspaceInfo, os.ReadDir)
	if err := scan.start(ctx, start, pruned); err != nil {
		return JSONResult{}, err
	}
	result, err := scan.report.result(maxOutput)
	if ctx.Err() != nil {
		return JSONResult{}, ctx.Err()
	}
	return result, err
}

// Permission and worktree checks may encounter a non-directory parent
// before the rooted walk can diagnose that component.
func searchLookupError(path string, err error) error {
	notDir := errors.Is(err, syscall.ENOTDIR)
	if runtime.GOOS == "windows" && errors.Is(err, fs.ErrNotExist) {
		// Windows also uses ENOTDIR for missing paths. For an external
		// absolute path only a component walk can tell the two apart.
		notDir = false
		if filepath.IsAbs(path) {
			_, componentErr := filepath.EvalSymlinks(filepath.Clean(path))
			notDir = componentErr == syscall.ENOTDIR
		}
	}
	if notDir {
		return fmt.Errorf("search path %q: a parent is not a directory", path)
	}
	return fmt.Errorf("search path %q: %w", path, err)
}

func orSearchRoot(path string) string {
	if path == "" {
		return "."
	}
	return path
}

type searchPath struct {
	parts     []string
	route     []int
	mustBeDir bool
}

func searchPathRequiresDir(input string) bool {
	if input == "" {
		return false
	}
	last := filepath.Base(input)
	return os.IsPathSeparator(input[len(input)-1]) || last == "." || last == ".."
}

func searchWorkspaceCaseAlias(workspace, requested string) (string, bool) {
	info, err := os.Stat(workspace)
	if err != nil {
		return "", false
	}
	start, err := searchPathParts(workspace, info, requested)
	if err != nil {
		return "", false
	}
	// Only the verified prefix changes. Keep other aliases, such as
	// NTFS short names, as explicitly selected search roots.
	anchored := filepath.Join(workspace, filepath.Join(start.parts...))
	return anchored, strings.EqualFold(anchored, requested)
}

func searchPathParts(workspace string, workspaceInfo fs.FileInfo, input string) (searchPath, error) {
	outside := fmt.Errorf("search path %q is outside the workspace", input)
	volume := filepath.VolumeName(input)
	absolute := filepath.IsAbs(input)
	if !absolute && (volume != "" || (input != "" && os.IsPathSeparator(input[0]))) {
		return searchPath{}, outside
	}
	start := searchPath{
		parts:     splitSearchPath(input[len(volume):]),
		mustBeDir: searchPathRequiresDir(input),
	}
	if absolute {
		workspaceVolume := filepath.VolumeName(workspace)
		workspaceParts := splitSearchPath(workspace[len(workspaceVolume):])
		n := len(workspaceParts)
		if len(start.parts) < n || !strings.EqualFold(filepath.ToSlash(volume), filepath.ToSlash(workspaceVolume)) ||
			!sameSearchWorkspacePrefix(workspaceInfo, workspaceVolume, volume, workspaceParts, start.parts[:n], os.Lstat) {
			return searchPath{}, outside
		}
		start.parts = start.parts[n:]
	}
	// Preserve raw components for link checks, and record which components
	// remain ancestors of the search start after processing "..".
	for i, part := range start.parts {
		if part == ".." {
			if len(start.route) == 0 {
				return searchPath{}, outside
			}
			start.route = start.route[:len(start.route)-1]
		} else {
			if !filepath.IsLocal(part) {
				return searchPath{}, fmt.Errorf("invalid search path component %q", part)
			}
			start.route = append(start.route, i)
		}
	}
	return start, nil
}

func sameSearchWorkspacePrefix(workspaceInfo fs.FileInfo, workspaceVolume, prefixVolume string, workspace, prefix []string, lstat func(string) (fs.FileInfo, error)) bool {
	if slices.Equal(prefix, workspace) {
		return true
	}
	// The shared prefix is already part of the configured workspace path.
	// After the spelling diverges, each component must name the same directory directly.
	workspacePath := workspaceVolume + string(filepath.Separator)
	path := prefixVolume + string(filepath.Separator)
	different := false
	for i, part := range prefix {
		different = different || part != workspace[i]
		if different && !filepath.IsLocal(part) {
			return false
		}
		path = filepath.Join(path, part)
		workspacePath = filepath.Join(workspacePath, workspace[i])
		if !different {
			continue
		}
		info, err := lstat(path)
		if err != nil || info.Mode().Type() != fs.ModeDir {
			return false
		}
		expected := workspaceInfo
		if i < len(workspace)-1 {
			expected, err = os.Stat(workspacePath)
			if err != nil {
				return false
			}
		}
		if !os.SameFile(expected, info) {
			return false
		}
	}
	return true
}

func splitSearchPath(path string) []string {
	parts := strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' })
	return slices.DeleteFunc(parts, func(part string) bool { return part == "." })
}

func searchWorkspacePruned(workspace string, info fs.FileInfo, readDir func(string) ([]os.DirEntry, error)) bool {
	name := filepath.Base(workspace)
	parent := filepath.Dir(workspace)
	if parent == workspace {
		return hardSkippedDirectory(name)
	}
	entries, err := readDir(parent)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			candidate, err := entry.Info()
			if err == nil && candidate.Mode().Type() == fs.ModeDir && os.SameFile(info, candidate) {
				return hardSkippedDirectory(entry.Name())
			}
		}
	} else {
		for _, skipped := range hardSkippedDirectories {
			candidate, err := os.Lstat(filepath.Join(parent, skipped))
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) && strings.EqualFold(name, skipped) {
					return true
				}
				continue
			}
			if candidate.Mode().Type() == fs.ModeDir && os.SameFile(info, candidate) {
				return true
			}
		}
	}
	return hardSkippedDirectory(name)
}

func (s *workspaceSearch) start(ctx context.Context, start searchPath, pruned bool) error {
	path, display, mode := ".", ".", fs.ModeDir
	route := start.route
	var parents []string
	var rules []ignoreLayer
	for i, part := range start.parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if part == ".." {
			if err := s.checkTraversal(path); err != nil {
				if errors.Is(err, fs.ErrPermission) {
					s.report.SkippedUnreadable++
					return nil
				}
				return fmt.Errorf("search path %q: %w", display, err)
			}
			path = parents[len(parents)-1]
			parents = parents[:len(parents)-1]
			display = filepath.Dir(display)
			continue
		}
		child := filepath.Join(path, part)
		info, err := s.root.Lstat(child)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				s.report.SkippedUnreadable++
				return nil
			}
			return fmt.Errorf("search path %q: %w", child, err)
		}
		onRoute := !pruned && len(route) > 0 && route[0] == i
		name := part
		if onRoute {
			entries, err := readSearchDirectory(s.root, path)
			if err != nil {
				s.report.SkippedUnreadable++
				return nil
			}
			name, err = s.explicitEntryName(ctx, path, part, info, entries)
			if err != nil {
				return fmt.Errorf("search path %q: %w", child, err)
			}
			child = filepath.Join(path, name)
			route = route[1:]
		}
		child, mode, err = s.resolveEntry(child, info.Mode().Type())
		if err != nil {
			return fmt.Errorf("search path %q: %w", part, err)
		}
		if mode != fs.ModeDir && (i+1 < len(start.parts) || start.mustBeDir) {
			return fmt.Errorf("search path %q is not a directory", child)
		}
		shown := filepath.Join(display, name)
		if !s.permits(child, shown, mode == fs.ModeDir) {
			return fs.ErrPermission
		}
		if s.protected(child, shown) {
			pruned = true
		} else if onRoute {
			if mode == fs.ModeDir && hardSkippedDirectory(name) {
				// An explicitly selected cache or dependency tree overrides
				// inherited exclusions. Honor its own ignore files below it.
				rules = nil
			} else {
				rules = s.appendIgnore(rules, path, display)
				pruned = ignoredByRules(rules, filepath.ToSlash(shown), mode == fs.ModeDir)
			}
		}
		parents = append(parents, path)
		path, display = child, shown
	}
	if pruned || s.protected(path, display) {
		s.report.SkippedIgnored++
		return nil
	}
	s.base = display
	s.walk(ctx, path, display, mode, rules)
	return ctx.Err()
}

// Resolve only directory links. Use the canonical relative name for all
// handle-based reads so absolute links and Windows junctions also work.
func (s *workspaceSearch) resolveEntry(path string, mode fs.FileMode) (string, fs.FileMode, error) {
	if mode == fs.ModeDir || mode.IsRegular() {
		return path, mode, nil
	}
	if mode&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		target, err := pathsecurity.RealPath(filepath.Join(s.realRoot, path))
		if err != nil {
			return "", 0, err
		}
		rel, err := filepath.Rel(s.realRoot, target)
		if err != nil || !filepath.IsLocal(rel) || s.isolated && !safeWorktreeRelative(rel) {
			return "", 0, fs.ErrPermission
		}
		info, err := s.root.Lstat(rel)
		if err != nil {
			return "", 0, err
		}
		if info.Mode().Type() == fs.ModeDir {
			return rel, fs.ModeDir, nil
		}
	}
	return "", 0, errors.New("expected a directory or regular file, found a special file")
}

func (s *workspaceSearch) checkTraversal(path string) error {
	_, err := s.root.Lstat(path + "/.")
	if runtime.GOOS == "windows" || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// Go's Unix Root opens intermediate directories for reading. A native
	// lookup of "/." can traverse an execute-only directory. Verify its identity
	// against the directory in the opened root before accepting that lookup.
	dir, err := s.root.Lstat(path)
	if err != nil {
		return err
	}
	if dir.Mode().Type() != fs.ModeDir {
		return errors.New("directory changed before traversal")
	}
	entered, err := os.Lstat(filepath.Join(s.root.Name(), path) + "/.")
	if err != nil {
		return err
	}
	if !os.SameFile(dir, entered) {
		return errors.New("directory changed before traversal")
	}
	return nil
}

type searchEntry struct {
	name string
	mode fs.FileMode
}

func (s *workspaceSearch) explicitEntryName(ctx context.Context, dir, name string, requested fs.FileInfo, entries []searchEntry) (string, error) {
	if _, found := slices.BinarySearchFunc(entries, name, func(e searchEntry, name string) int {
		return strings.Compare(e.name, name)
	}); found {
		return name, nil
	}
	// Filesystems can resolve case variants and other aliases, including NTFS
	// short names. Apply filters to the real directory entry name.
	mode := requested.Mode().Type()
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if entry.mode != unknownEntryMode && entry.mode != mode {
			continue
		}
		info, err := s.root.Lstat(filepath.Join(dir, entry.name))
		if err == nil && os.SameFile(requested, info) {
			return entry.name, nil
		}
	}
	return "", fs.ErrNotExist
}

func (s *workspaceSearch) entryMode(path string, known fs.FileMode) (fs.FileMode, error) {
	if known != unknownEntryMode {
		return known, nil
	}
	info, err := s.root.Lstat(path)
	if err != nil {
		return 0, err
	}
	return info.Mode().Type(), nil
}

var hardSkippedDirectories = [...]string{".git", ".cache", "node_modules"}

func hardSkippedDirectory(name string) bool {
	return slices.Contains(hardSkippedDirectories[:], name)
}

func gitObjects(path string) bool {
	return strings.Contains("/"+strings.ToLower(filepath.ToSlash(path))+"/", "/.git/objects/")
}

func (s *workspaceSearch) protected(path, display string) bool {
	if s.isolated && (worktreeGitEntry(filepath.Base(display)) || worktreeGitEntry(filepath.Base(path))) {
		return true
	}
	return gitObjects(filepath.Join(s.realRoot, path)) || gitObjects(filepath.Join(s.root.Name(), display))
}

func (s *workspaceSearch) permits(path, display string, dir bool) bool {
	if s.allowed == nil {
		return true
	}
	physical := filepath.Join(s.realRoot, path)
	shown := filepath.Join(s.root.Name(), display)
	return s.allowed(shown, dir) && (shown == physical || s.allowed(physical, dir))
}

func (s *workspaceSearch) appendIgnore(rules []ignoreLayer, dir, display string) []ignoreLayer {
	if !s.respectGitignore || !s.permits(filepath.Join(dir, ".gitignore"), filepath.Join(display, ".gitignore"), false) {
		return rules
	}
	layer := s.readIgnore(dir)
	layer.dirPrefix = searchDirectoryPrefix(display)
	return append(rules, layer)
}

func (s *workspaceSearch) walk(ctx context.Context, path, display string, mode fs.FileMode, rules []ignoreLayer) {
	if ctx.Err() != nil || !s.permits(path, display, mode == fs.ModeDir) {
		return
	}
	if mode.IsRegular() {
		s.scanFile(ctx, path, display)
		return
	}
	// Only ancestors are cycles. Different aliases may match different
	// glob patterns or have different permission and ignore rules.
	key := fileRuleName(path)
	if s.ancestors[key] {
		s.report.SkippedNonRegular++
		return
	}
	s.ancestors[key] = true
	defer delete(s.ancestors, key)
	entries, err := readSearchDirectory(s.root, path)
	if err != nil {
		s.report.SkippedUnreadable++
		return
	}
	if ctx.Err() != nil {
		return
	}
	rules = s.appendIgnore(rules, path, display)
	for _, entry := range entries {
		if s.report.Truncated || ctx.Err() != nil {
			return
		}
		child := filepath.Join(path, entry.name)
		shown := filepath.Join(display, entry.name)
		mode, err := s.entryMode(child, entry.mode)
		if err != nil {
			s.report.SkippedUnreadable++
			continue
		}
		child, mode, err = s.resolveEntry(child, mode)
		if err != nil {
			s.report.SkippedNonRegular++
			continue
		}
		dir := mode == fs.ModeDir
		if s.protected(child, shown) || s.respectGitignore && (dir && hardSkippedDirectory(entry.name) ||
			ignoredByRules(rules, filepath.ToSlash(shown), dir)) {
			s.report.SkippedIgnored++
			continue
		}
		s.walk(ctx, child, shown, mode, rules)
	}
}

func (s *workspaceSearch) scanFile(ctx context.Context, path, shown string) {
	if s.report.ScannedFiles == searchFileLimit {
		s.report.truncate("scan_limit")
		return
	}
	s.report.ScannedFiles++
	display := shown
	if !s.isolated {
		display = filepath.Join(s.root.Name(), shown)
	}
	if !s.grep {
		relative := "."
		if shown != s.base {
			relative = strings.TrimPrefix(filepath.ToSlash(shown), searchDirectoryPrefix(s.base))
		}
		if s.pattern.MatchString(relative) || shown == s.base && s.pattern.MatchString(filepath.Base(shown)) {
			s.match(display)
		}
		return
	}
	data, err := readSearchFile(s.root, path)
	switch {
	case err != nil:
		s.report.SkippedUnreadable++
	case len(data) > searchFileBytes:
		s.report.SkippedOversized++
	case !searchText(data):
		s.report.SkippedNonText++
	default:
		lineNumber := 0
		for line := range bytes.Lines(data) {
			if ctx.Err() != nil {
				return
			}
			lineNumber++
			line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
			if match := s.pattern.FindIndex(line); match != nil {
				s.match(fmt.Sprintf("%s:%d:%s", display, lineNumber, searchPreview(line, match)))
				if s.report.Truncated {
					return
				}
			}
		}
	}
}

// The regexp returns byte offsets. Clamp the window at either end of the
// line before moving both boundaries inward to whole UTF-8 characters.
func searchPreview(line []byte, match []int) []byte {
	if len(line) <= searchLineBytes {
		return line
	}
	center := (match[0] + match[1]) / 2
	start := min(max(center-searchLineBytes/2, 0), len(line)-searchLineBytes)
	end := start + searchLineBytes
	for !utf8.RuneStart(line[start]) {
		start++
	}
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	return line[start:end]
}

func (s *workspaceSearch) match(value string) {
	s.report.Matches = append(s.report.Matches, value)
	if len(s.report.Matches) == s.limit {
		s.report.truncate("match_limit")
	}
}

func searchDirectoryPrefix(dir string) string {
	if dir == "." {
		return ""
	}
	return filepath.ToSlash(dir) + "/"
}

func searchText(data []byte) bool {
	return bytes.IndexByte(data, 0) < 0 && utf8.Valid(data)
}

func readSearchDirectory(root *os.Root, path string) ([]searchEntry, error) {
	dir, err := openSearchEntry(root, path, fs.ModeDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var entries []searchEntry
	if runtime.GOOS == "windows" {
		// Windows gets types from the directory handle even for ACL-denied files.
		children, err := dir.ReadDir(-1)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			entries = append(entries, searchEntry{child.Name(), child.Type()})
		}
	} else {
		// ReadDir can fall back to path-based Lstat on Unix for unknown types.
		names, err := dir.Readdirnames(-1)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			entries = append(entries, searchEntry{name, unknownEntryMode})
		}
	}
	slices.SortFunc(entries, func(a, b searchEntry) int { return strings.Compare(a.name, b.name) })
	return entries, nil
}

func readSearchFile(root *os.Root, path string) ([]byte, error) {
	file, err := openSearchEntry(root, path, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, searchFileBytes+1))
}

func openSearchEntry(root *os.Root, path string, mode fs.FileMode) (*os.File, error) {
	before, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if before.Mode().Type() != mode {
		return nil, fmt.Errorf("unexpected type for search path %q", path)
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || after.Mode().Type() != mode || !os.SameFile(before, after) {
		file.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("search path %q changed before opening", path)
	}
	return file, nil
}
