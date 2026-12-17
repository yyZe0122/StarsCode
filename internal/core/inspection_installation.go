package core

import (
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func installationBusy() error {
	return providerapi.WithFailure(localipc.CommandError("inspection_busy"), providerapi.NewFailure("installation_busy"))
}

// A leased snapshot may start child drivers after admission, even after an
// edit removes the old instance. Bare Codex selectors can use the global
// install while it is being replaced, so reserve them even if absent now.
func snapshotUsesCLI(s *providerconfig.Snapshot, key string) bool {
	for _, entry := range s.Catalog().Instances {
		if !entry.Enabled || entry.Driver == driver.NativeID {
			continue
		}
		inst, err := s.OfficialInstance(entry.Driver, entry.ID)
		if err != nil {
			return true
		}
		path := inst.Executable()
		if !filepath.IsAbs(path) {
			if inst.Driver() == providerconfig.CodexDriver {
				return true
			}
			continue
		}
		if real, err := pathsecurity.RealPath(path); err == nil {
			path = real
		}
		if agentenv.InstallationKey(path) == key {
			return true
		}
	}
	return false
}

// Writers hold configMu and mu, readers hold either. Neither lock is held
// across the package manager, and new conflicting users fail immediately.
func (c *Core) reserveInstallation(key string) (func(), error) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	if c.installing != "" {
		return nil, installationBusy()
	}
	for snapshot := range c.inUse {
		if snapshotUsesCLI(snapshot, key) {
			return nil, installationBusy()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return nil, errClosing
	}
	unlock, err := agentenv.ClaimUpdate(key)
	if err == agentenv.ErrInstallationBusy {
		return nil, installationBusy()
	}
	if err != nil {
		return nil, err
	}
	c.invalidateQuotasLocked()
	c.installing = key
	return func() {
		c.configMu.Lock()
		c.mu.Lock()
		unlock()
		c.installing = ""
		c.mu.Unlock()
		c.configMu.Unlock()
	}, nil
}
