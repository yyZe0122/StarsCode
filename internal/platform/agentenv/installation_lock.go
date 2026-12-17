package agentenv

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var ErrInstallationBusy = providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("installation_busy"))

// Keep a stable lock file outside both the installation and STARSCODE_HOME.
// Removing the file on release could split competing users across two inodes.
func claimInstallation(key string, exclusive bool) (func(), error) {
	cache, err := installationCache()
	if err != nil || !filepath.IsAbs(cache) {
		return nil, ErrRuntimeDirectory
	}
	dir := filepath.Join(cache, "StarsCode", "cli-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, ErrRuntimeDirectory
	}
	file, err := os.OpenFile(filepath.Join(dir, key+".lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, ErrRuntimeDirectory
	}
	if err := lockInstallation(file, exclusive); err != nil {
		file.Close()
		if err == ErrInstallationBusy {
			return nil, err
		}
		return nil, ErrRuntimeDirectory
	}
	return sync.OnceFunc(func() { unlockInstallation(file) }), nil
}

func ClaimUpdate(key string) (func(), error) { return claimInstallation(key, true) }

// InstallationUse follows a launch into its handle until process reclamation.
type InstallationUse struct{ release func() }

func (u *InstallationUse) acquire(path string) error {
	release, err := claimInstallation(InstallationKey(path), false)
	u.release = release
	return err
}

func (u InstallationUse) Release() {
	if u.release != nil {
		u.release()
	}
}

func (u *InstallationUse) ReleaseOnError(err *error) {
	if *err != nil {
		u.Release()
	}
}
