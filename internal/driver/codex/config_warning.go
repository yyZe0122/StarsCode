package codex

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errConfigFallback = providerapi.WithFailure(errors.New("Codex loaded default settings after a configuration error"), providerapi.OfficialFailure(ID, "config_fallback"))

// A warning can veto startup, never authorize it. Ignored keys and system
// notices can share this channel. Only the explicit defaults signal applies
// here. Runtime settings, managed policy and feature checks are independent.
func configWarning(raw []byte) error {
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(raw) != nil || hasConfigAlias(fields, "summary") {
		return errConfigEvidence
	}
	summary, _ := fields["summary"].(string)
	if summary == "Invalid configuration; using defaults." {
		return errConfigFallback
	}
	return nil
}

func (t *transport) noteFallback() {
	t.fallbackOnce.Do(func() { close(t.configFallback) })
}

// Bootstrap may report a fallback only on stderr. Keep just the matched
// length across writes, and keep draining after a match. This signal can
// veto a launch, never prove that configuration loaded successfully.
type fallbackDetector struct {
	matched int
	signal  func()
}

func (d *fallbackDetector) Write(p []byte) (int, error) {
	const marker = "configuration is unavailable; using default settings"
	if d.matched < len(marker) {
		for _, b := range p {
			// Only the first byte of this fixed marker is 'c'.
			if b == marker[0] {
				d.matched = 1
			} else if b == marker[d.matched] {
				d.matched++
				if d.matched == len(marker) {
					d.signal()
					break
				}
			} else {
				d.matched = 0
			}
		}
	}
	return len(p), nil
}
