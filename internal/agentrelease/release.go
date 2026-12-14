// Package agentrelease checks public CLI releases without inspecting or launching a local installation.
package agentrelease

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	maxReleaseBytes = 1 << 20
	invalidResponse = "response_invalid"
	unavailable     = "remote_unavailable"
)

type Upstream struct {
	State     string  `json:"state"`
	Version   string  `json:"version,omitempty"`
	CheckedAt *string `json:"checked_at"`
	Reason    string  `json:"reason,omitempty"`
}

// Check reports upstream failures as observations. Only cancellation or expiry
// of the caller's context fails the operation. A nil transport uses http.DefaultTransport.
func Check(ctx context.Context, product string, checkUpstream bool, transport http.RoundTripper) (Upstream, error) {
	if err := ctx.Err(); err != nil {
		return Upstream{}, err
	}
	var endpoint string
	switch product {
	case providerconfig.CodexDriver:
		endpoint = "https://api.github.com/repos/openai/codex/releases/latest"
	case providerconfig.ClaudeDriver:
		endpoint = "https://registry.npmjs.org/@anthropic-ai%2Fclaude-code/latest"
	case providerconfig.KimiCodeACPProfile:
		endpoint = "https://api.github.com/repos/MoonshotAI/kimi-code/releases/latest"
	case providerconfig.AntigravityDriver:
		endpoint = "https://api.github.com/repos/google-antigravity/antigravity-cli/releases/latest"
	default:
		return Upstream{State: "unsupported"}, nil
	}
	if !checkUpstream {
		return Upstream{State: "not_checked"}, nil
	}

	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	version, reason := fetch(requestCtx, endpoint, product, transport)
	if requestCtx.Err() != nil {
		reason = "deadline_exceeded"
	}
	if err := ctx.Err(); err != nil {
		return Upstream{}, err
	}
	at := new(time.Now().UTC().Format(time.RFC3339Nano))
	if reason != "" {
		return Upstream{State: "unknown", CheckedAt: at, Reason: reason}, nil
	}
	return Upstream{State: "available", Version: version, CheckedAt: at}, nil
}

func fetch(ctx context.Context, endpoint, product string, transport http.RoundTripper) (version, reason string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", unavailable
	}
	req.Header.Set("User-Agent", "StarsCode/0")
	if transport == nil {
		transport = http.DefaultTransport
	}
	// One anonymous exchange. Never follow Location or release asset URLs.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return "", failure(err, unavailable)
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	defer resp.Body.Close()
	if ctx.Err() != nil {
		return "", unavailable
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "", "redirect_blocked"
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", "rate_limited"
	case resp.StatusCode == http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return "", "rate_limited"
		}
		return "", "forbidden"
	case resp.StatusCode != http.StatusOK:
		return "", unavailable
	}

	// The default transport normally removes gzip before returning the body.
	body := io.Reader(resp.Body)
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		z, err := gzip.NewReader(body)
		if err != nil {
			return "", failure(err, invalidResponse)
		}
		defer z.Close()
		body = z
	default:
		return "", invalidResponse
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxReleaseBytes+1))
	if len(raw) > maxReleaseBytes {
		return "", "response_too_large"
	}
	if err != nil {
		return "", failure(err, invalidResponse)
	}
	return releaseVersion(raw, product)
}

func failure(err error, fallback string) string {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return "deadline_exceeded"
	}
	return fallback
}

func releaseVersion(raw []byte, product string) (version, reason string) {
	// Use the strict object decoder so duplicate flags or tags cannot hide a mismatch.
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(raw) != nil {
		return "", invalidResponse
	}
	if product == providerconfig.ClaudeDriver {
		if fields["name"] != "@anthropic-ai/claude-code" {
			return "", invalidResponse
		}
		version, _ = fields["version"].(string)
	} else {
		var tagPrefix string
		switch product {
		case providerconfig.CodexDriver:
			tagPrefix = "rust-v"
		case providerconfig.KimiCodeACPProfile:
			tagPrefix = "@moonshot-ai/kimi-code@"
		case providerconfig.AntigravityDriver:
			// The release tag is the bare version.
		default:
			return "", invalidResponse
		}
		tag, _ := fields["tag_name"].(string)
		var ok bool
		version, ok = strings.CutPrefix(tag, tagPrefix)
		if !ok || fields["draft"] != false || fields["prerelease"] != false {
			return "", invalidResponse
		}
	}
	if stableParts(version) == nil {
		return "", invalidResponse
	}
	return version, ""
}

var stableVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func stableParts(version string) []string {
	// Bound the public scalar independently of the full release document.
	if len(version) > 512 {
		return nil
	}
	return stableVersion.FindStringSubmatch(version)
}

// UpdateAvailable compares actual stable releases, ignoring build metadata.
// A missing or unrecognized version leaves the result unknown.
func UpdateAvailable(local, upstream string) *bool {
	a, b := stableParts(local), stableParts(upstream)
	if a == nil || b == nil {
		return nil
	}
	// Canonical decimal components compare by length then digits, without overflow.
	for i := 1; i <= 3; i++ {
		if len(a[i]) != len(b[i]) {
			return new(len(a[i]) < len(b[i]))
		}
		if a[i] != b[i] {
			return new(a[i] < b[i])
		}
	}
	return new(false)
}
