//go:build !windows

package agentenv

import (
	"context"
	"os"
)

func openNativeImage(path string) (*os.File, error) {
	return os.Open(path)
}

func signedNativeVersion(context.Context, string, *os.File) (string, error) {
	return "", errNativeMismatch
}
