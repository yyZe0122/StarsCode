package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/evidence"
)

// Serialize built-in mutations and the registration of read snapshots.
var fileMutation sync.Mutex

// FileCheckpointHook runs under fileMutation immediately before a Native
// write/edit. Buffers are read-only and valid until the callback returns.
// Completion reports publication, including success followed by cleanup error.
type FileCheckpointHook func(path string, existed bool, before, after []byte) func(published bool)

type fileCheckpointKey struct{}

func WithFileCheckpoint(ctx context.Context, hook FileCheckpointHook) context.Context {
	return context.WithValue(ctx, fileCheckpointKey{}, hook)
}

const fileSizeLimit = 8 << 20

var fileSHA256 = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

func Path(workspace, p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path is required")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workspace, p)
	}
	return filepath.Abs(p)
}
func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func ReadFile(path string, maxBytes int64) ([]byte, error) {
	return (Env{}).readUserFile(path, maxBytes)
}

func (env Env) readUserFile(path string, maxBytes int64) ([]byte, error) {
	f, _, e := env.openRegularUserFile(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if e == nil && int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return b, e
}

func (env Env) openRegularUserFile(path string) (*os.File, os.FileInfo, error) {
	f, err := env.openUserFile(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, errors.New("path is not a regular file")
	}
	return f, info, nil
}

func atomicWrite(ctx context.Context, path string, b []byte, replace bool) (published bool, err error) {
	mode := os.FileMode(0644)
	if replace {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("file deletion conflict: %w", err)
		}
		if err != nil {
			return false, err
		}
		mode = info.Mode().Perm()
	} else if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return false, err
	}
	return writeStagedFile(ctx, path, b, mode, replace)
}

func writeStagedFile(ctx context.Context, path string, b []byte, mode os.FileMode, replace bool) (published bool, err error) {
	f, err := createStagedFile(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	var consumed bool
	defer func() {
		if cleanup := finishStagedFile(f, consumed); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("clean up staged file: %w", cleanup))
		}
	}()
	if err = f.Chmod(mode); err != nil {
		return false, err
	}
	if _, err = f.Write(b); err != nil {
		return false, err
	}
	if err = f.Sync(); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	consumed, err = publishStagedFile(f, path, replace)
	if err != nil {
		if !replace && errors.Is(err, os.ErrExist) {
			return false, fmt.Errorf("file creation conflict: %w", err)
		}
		return false, err
	}
	return true, nil
}

func renameOrLinkNewFile(source, target string, rename func(string, string) error) (consumed bool, err error) {
	err = rename(source, target)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.ENOTSUP):
		return false, os.Link(source, target)
	default:
		return false, &os.LinkError{Op: "rename", Old: source, New: target, Err: err}
	}
}

func (r *Registry) files(versions *FileVersions) {
	lang := r.lang
	expectedSHA256Schema := `{"type":"string","description":"` + lang.Text("整个文件的 SHA-256，含 64 个十六进制数字", "64 hexadecimal digits from a full file SHA-256") + `"}`
	for _, name := range []string{"write", "edit"} {
		properties := `{"path":{"type":"string"},"expected_sha256":` + expectedSHA256Schema + `,"content":{"type":"string"}}`
		required := []string{"path", "content"}
		description := lang.Text("以独占方式创建 UTF-8 文件。替换已有文件前，须在本会话中读取文件或提供 expected_sha256。",
			"Create a UTF-8 file exclusively, or replace an existing file after reading it in this session or providing expected_sha256.")
		if name == "edit" {
			properties = `{"path":{"type":"string"},"expected_sha256":` + expectedSHA256Schema + `,"old_text":{"type":"string"},"new_text":{"type":"string"},"all":{"type":"boolean"}}`
			required = []string{"path", "old_text", "new_text"}
			description = lang.Text("在本会话中读取文件或提供 expected_sha256 后，精确替换文本。匹配多处时，只有设置 all=true 才能替换。",
				"Replace exact text after reading the file in this session or providing expected_sha256. Ambiguous matches fail unless all=true.")
		}
		r.Register(Tool{Name: name, Description: description, Schema: Schema(properties, required...), Effects: driver.FileWrite, Handler: func(ctx context.Context, e Env, raw json.RawMessage) (any, error) {
			var a struct {
				Path     string  `json:"path"`
				Expected *string `json:"expected_sha256"`
				Content  string  `json:"content"`
				Old      string  `json:"old_text"`
				New      string  `json:"new_text"`
				All      bool    `json:"all"`
			}
			if err := Decode(raw, &a); err != nil {
				return nil, err
			}
			var expected string
			if a.Expected != nil {
				if !fileSHA256.MatchString(*a.Expected) {
					return nil, errors.New("expected_sha256 must be exactly 64 hexadecimal digits")
				}
				expected = strings.ToLower(*a.Expected)
			}
			p, err := e.FilePath(a.Path)
			if err != nil {
				return nil, err
			}
			fileMutation.Lock()
			defer fileMutation.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			targetPath, parentErr := resolveFileTarget(p)
			var target fileTarget
			err = parentErr
			if err == nil {
				target, err = snapshotFileTarget(targetPath)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			exists := err == nil
			var b []byte
			if exists {
				targetPath = target.exactPath
				cached := versions.lookupExisting(e.SessionID, target)
				if cached == "" && expected == "" {
					return nil, errors.New("file already exists. Read a page or provide expected_sha256")
				}
				b, err = e.readUserFile(targetPath, fileSizeLimit)
				if err != nil {
					return nil, err
				}
				current := digest(b)
				if cached != "" && cached != current || expected != "" && expected != current {
					return nil, errors.New("file changed since read. Read it again and use the current SHA-256")
				}
			} else {
				if expected != "" || versions.hasMissingProof(e.SessionID, targetPath) {
					return nil, fmt.Errorf("file deletion conflict: %w", err)
				}
				if name == "edit" || parentErr != nil {
					return nil, err
				}
				target.exactPath = targetPath
			}
			if name == "edit" {
				if a.Old == "" {
					return nil, errors.New("old_text cannot be empty")
				}
				if !utf8.Valid(b) {
					return nil, errors.New("file is not UTF-8 text")
				}
				original := strings.TrimPrefix(string(b), "\ufeff")
				old := strings.ReplaceAll(strings.TrimPrefix(a.Old, "\ufeff"), "\r\n", "\n")
				if old == "" {
					return nil, errors.New("old_text cannot contain only a BOM")
				}
				pattern := strings.ReplaceAll(regexp.QuoteMeta(old), "\n", "(?:\r\n|\n)")
				matcher, err := regexp.Compile(pattern)
				if err != nil {
					return nil, err
				}
				matches, err := editMatches(original, matcher, a.All)
				if err != nil {
					return nil, err
				}
				replacement := strings.ReplaceAll(a.New, "\r\n", "\n")
				crlfReplacement := strings.ReplaceAll(replacement, "\n", "\r\n")
				hasCRLF := strings.Contains(original, "\r\n")
				replacementFor := func(match string) string {
					if strings.Contains(match, "\r\n") || (!strings.Contains(match, "\n") && hasCRLF) {
						return crlfReplacement
					}
					return replacement
				}
				size := len(b)
				for _, match := range matches {
					size += len(replacementFor(original[match[0]:match[1]])) - (match[1] - match[0])
				}
				if size > fileSizeLimit {
					return nil, errors.New("write exceeds 8 MiB")
				}
				var edited strings.Builder
				edited.Grow(size)
				if strings.HasPrefix(string(b), "\ufeff") {
					edited.WriteString("\ufeff")
				}
				offset := 0
				for _, match := range matches {
					edited.WriteString(original[offset:match[0]])
					edited.WriteString(replacementFor(original[match[0]:match[1]]))
					offset = match[1]
				}
				edited.WriteString(original[offset:])
				a.Content = edited.String()
			}
			if len(a.Content) > fileSizeLimit {
				return nil, errors.New("write exceeds 8 MiB")
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// Both write and edit pass here before publication can create a
			// directory or stage a file. Rejected edits have had no effect.
			if e.BeforeEffect != nil {
				if err := e.BeforeEffect(); err != nil {
					return nil, err
				}
			}
			content := []byte(a.Content)
			var finish func(bool)
			if hook, _ := ctx.Value(fileCheckpointKey{}).(FileCheckpointHook); hook != nil {
				finish = hook(targetPath, exists, b, content)
			}
			published, err := e.publishUserFile(ctx, targetPath, content, exists)
			if finish != nil {
				finish(published)
			}
			var hash string
			if published {
				hash = digest(content)
				publishedTarget, _ := snapshotFileTarget(targetPath)
				versions.recordWrite(e.SessionID, target, publishedTarget, hash)
			}
			if err != nil {
				return nil, err
			}
			e.recordFile(targetPath, hash)
			return map[string]any{"path": e.displayFilePath(p), "sha256": hash, "diff": changePreview(string(b), a.Content)}, nil
		}})
	}
}

func editMatches(text string, matcher *regexp.Regexp, all bool) ([][]int, error) {
	// old_text is nonempty. Count every occurrence, but keep only the
	// first ten offsets for an ambiguous single replacement.
	var matches [][]int
	count := 0
	for offset := 0; offset < len(text); {
		match := matcher.FindStringIndex(text[offset:])
		if match == nil {
			break
		}
		match[0] += offset
		match[1] += offset
		count++
		if all || count <= 10 {
			matches = append(matches, match)
		}
		offset = match[1]
	}
	if count == 0 {
		return nil, errors.New("old_text matched 0 times")
	}
	if all || count == 1 {
		return matches, nil
	}
	var detail strings.Builder
	fmt.Fprintf(&detail, "old_text matched %d times. Include more context or use all=true.", count)
	line, prev := 1, 0
	for _, match := range matches {
		start := match[0]
		line += strings.Count(text[prev:start], "\n")
		prev = start
		lineStart := strings.LastIndexByte(text[:start], '\n') + 1
		column := utf8.RuneCountInString(text[lineStart:start]) + 1
		left, right := max(lineStart, start-32), min(len(text), start+64)
		for !utf8.RuneStart(text[left]) {
			left++
		}
		for right < len(text) && !utf8.RuneStart(text[right]) {
			right--
		}
		fmt.Fprintf(&detail, "\nline %d, column %d: %q", line, column, text[left:right])
	}
	return nil, errors.New(detail.String())
}

func (e Env) recordFile(path, hash string) {
	if e.Evidence != nil {
		if rel := evidence.RelativeFile(e.Workspace, path); rel != "" {
			e.Evidence.Path, e.Evidence.SHA256 = rel, hash
		}
	}
}

func changePreview(before, after string) string {
	old := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	new := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")
	start := 0
	for start < len(old) && start < len(new) && old[start] == new[start] {
		start++
	}
	if start == len(old) && start == len(new) {
		return "No content changes"
	}
	a, b := len(old), len(new)
	for a > start && b > start && old[a-1] == new[b-1] {
		a--
		b--
	}
	var out strings.Builder
	fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", start+1, a-start, start+1, b-start)
	for _, line := range old[start:min(a, start+80)] {
		out.WriteString("-" + line + "\n")
	}
	if a-start > 80 {
		out.WriteString("... removed lines omitted ...\n")
	}
	for _, line := range new[start:min(b, start+80)] {
		out.WriteString("+" + line + "\n")
	}
	if b-start > 80 {
		out.WriteString("... added lines omitted ...\n")
	}
	return BoundText(out.String(), 24<<10)
}
