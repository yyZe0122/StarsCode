package providerconfig

// OfficialSetupInstance limits pre-save inspection to fixed local products.
// No saved declaration, credential, executable path or extra argument is used.
func OfficialSetupInstance(product string) (OfficialInstance, error) {
	var program string
	switch product {
	case CodexDriver:
		program = "codex"
	case ClaudeDriver:
		program = "claude"
	case AntigravityDriver:
		program = "agy"
	default:
		return OfficialInstance{}, ConfigError
	}
	return OfficialInstance{id: product, driver: product, executable: program, authMode: "local"}, nil
}

// WithExecutable pins the selected CLI for a single host-side inspection.
// The launch boundary must verify the location and native digest again.
func (i OfficialInstance) WithExecutable(path string) OfficialInstance {
	i.executable = path
	return i
}
