//go:build !windows

package providerconfig

import (
	"os"
	"syscall"
	"testing"
)

func checkPrivateFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0600 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		t.Fatalf("not private: %v %v", info, err)
	}
}
