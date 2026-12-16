package providerconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func findConfigPath(configDir string) (string, error) {
	if strings.TrimSpace(configDir) == "" {
		return "", errors.New("config directory is required")
	}
	candidates := []string{
		filepath.Join(configDir, LocalFilename),
		filepath.Join(configDir, Filename),
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("inspect provider config %s: %w", candidate, err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("provider config is not a regular file: %s", candidate)
		}
		return candidate, nil
	}
	return "", nil
}

// EnsureResult describes how provider config was made available under configDir.
type EnsureResult struct {
	Path    string // active config path under configDir (may be empty only on error)
	Created bool   // wrote the default template
	env     map[string]string
}

// EnsureConfig prepares configDir for provider loading:
//  1. MkdirAll configDir
//  2. Read optional env values and create missing env and rules templates
//  3. Use the existing config or write the default template as Filename
func EnsureConfig(configDir string) (EnsureResult, error) {
	if strings.TrimSpace(configDir) == "" {
		return EnsureResult{}, errors.New("config directory is required")
	}
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		return EnsureResult{}, fmt.Errorf("create config directory %s: %w", configDir, err)
	}
	env, err := LoadEnvFromConfigDir(configDir)
	if err != nil {
		return EnsureResult{}, err
	}
	if _, _, err := EnsureEnvFile(configDir); err != nil {
		return EnsureResult{}, err
	}
	if _, err := EnsureAgentsFile(configDir); err != nil {
		return EnsureResult{}, err
	}
	existing, err := findConfigPath(configDir)
	if err != nil {
		return EnsureResult{}, err
	}
	if existing != "" {
		return EnsureResult{Path: existing, env: env}, nil
	}
	dst := filepath.Join(configDir, Filename)
	if err := os.WriteFile(dst, []byte(defaultConfigTemplate), 0o600); err != nil {
		return EnsureResult{}, fmt.Errorf("write default provider config %s: %w", dst, err)
	}
	return EnsureResult{Path: dst, Created: true, env: env}, nil
}

// EnsureAgentsFile writes ConfigDir/AGENTS.md when missing. Existing files are left untouched.
func EnsureAgentsFile(configDir string) (created bool, err error) {
	if strings.TrimSpace(configDir) == "" {
		return false, errors.New("config directory is required")
	}
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		return false, fmt.Errorf("create config directory %s: %w", configDir, err)
	}
	path := filepath.Join(configDir, AgentsFilename)
	info, statErr := os.Lstat(path)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return false, ruleError(driver.GlobalRules, AgentsFilename, errors.New("expected a regular file"))
		}
		return false, nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return false, ruleError(driver.GlobalRules, AgentsFilename, statErr)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create AGENTS.md %s: %w", path, err)
	}
	_, err = file.WriteString(defaultRulesMarker + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return false, fmt.Errorf("write AGENTS.md %s: %w", path, err)
	}
	return true, nil
}

// defaultConfigTemplate is written when ConfigDir has no config and nothing to migrate.
// Keys use {env:…}; no literal secrets.
const defaultConfigTemplate = `{
  "model": "deepseek1/deepseek-chat",
  "provider": {
    "deepseek1": {
      "type": "openai-compatible",
      "options": {
        "baseURL": "https://api.deepseek.com/v1",
        "apiKey": "{env:DEEPSEEK1_API_KEY}"
      },
      "models": {
        "deepseek-chat": {
          "name": "DeepSeek Chat"
        }
      }
    }
  }
}
`
