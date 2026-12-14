//go:build !darwin

package agentenv

import "context"

func checkCodexManagedPreferences(context.Context, func([]byte) error) error { return nil }
