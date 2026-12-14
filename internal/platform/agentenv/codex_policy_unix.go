//go:build !windows

package agentenv

func codexSystemConfig() (string, error) {
	return "/etc/codex/config.toml", nil
}

func codexPolicyFiles() ([]policyFile, error) {
	return []policyFile{
		{name: "system requirements", path: "/etc/codex/requirements.toml"},
		{name: "legacy managed policy", path: "/etc/codex/managed_config.toml"},
	}, nil
}
