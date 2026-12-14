//go:build darwin || linux

package core

import (
	"os"
	"path/filepath"
	"strings"
)

func localDiffPath(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(path, "//") && !strings.ContainsRune(path, 0)
}

func diffRedirected(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}
