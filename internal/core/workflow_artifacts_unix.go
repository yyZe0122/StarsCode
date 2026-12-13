//go:build darwin || linux

package core

import (
	"os"
	"syscall"
)

func singleLinkWorkflowFile(_ *os.File, info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Nlink == 1
}
