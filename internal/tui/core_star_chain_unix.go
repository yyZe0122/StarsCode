//go:build !windows

package tui

import "os"

func chainRedirect(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }
