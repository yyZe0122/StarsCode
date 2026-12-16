// Package evidence bounds file metadata before it leaves a tool settlement.
package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RelativeFile only checks the target. Never open a file for its contents
// based on a path supplied by an external agent.
func RelativeFile(workspace, name string) string {
	if workspace == "" || name == "" || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ""
	}
	for part := range strings.SplitSeq(filepath.ToSlash(name), "/") {
		if part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, "git~1") ||
			filepath.Separator == '\\' && part != "." && strings.TrimRight(part, ". ") != part {
			return ""
		}
	}
	if filepath.IsAbs(name) {
		var err error
		name, err = filepath.Rel(workspace, name)
		if err != nil {
			return ""
		}
	}
	rel := filepath.ToSlash(filepath.Clean(name))
	if !filepath.IsLocal(rel) || len(rel) > 1024 || strings.ContainsAny(rel, `\:`) || strings.TrimSpace(rel) != rel {
		return ""
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return ""
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return rel
}
