package modelcatalog

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var errEmptyCatalog = errors.New("model catalog is empty")

const defaultRefreshTimeout = 5 * time.Second

// Count the embedded entries without building lookup indexes when a disk cache is available.
var embedCount = sync.OnceValue(func() int {
	var models map[string]struct{}
	if err := json.Unmarshal(embeddedModels, &models); err != nil {
		return 0
	}
	return len(models)
})

type CacheStatus uint8

const (
	CacheMissing CacheStatus = iota
	CacheHit
	CacheInvalid
	CacheTooSmall
	CacheReadFailed
)

// LoadObserver receives only the cache outcome and the number of entries
// parsed from disk. It is never retained by the catalog.
type LoadObserver func(status CacheStatus, count int)

// Load reads one configuration directory's cache, falling back to the
// embedded models. Refresh only affects subsequent loads.
func Load(configDir string) Catalog {
	return LoadWithObserver(configDir, nil)
}

// LoadWithObserver reports one cache attempt to the caller. Standalone
// callers keep the original logging behavior when no observer is supplied.
func LoadWithObserver(configDir string, observe LoadObserver) Catalog {
	if strings.TrimSpace(configDir) == "" {
		return Catalog{}
	}
	fallback := func(status CacheStatus) Catalog {
		if observe != nil {
			observe(status, 0)
		}
		return Catalog{}
	}
	raw, err := readCache(configDir)
	if errors.Is(err, os.ErrNotExist) {
		return fallback(CacheMissing)
	}
	if err != nil {
		return fallback(CacheReadFailed)
	}
	if len(raw) == 0 || len(raw) > maxFullBytes {
		return fallback(CacheInvalid)
	}
	if observe == nil {
		observe = logLoad
	}
	var c *index
	b, err := decodeBundle(raw)
	switch {
	case err != nil:
		return fallback(CacheInvalid)
	case b.Models != nil || b.Providers != nil:
		c, err = b.project()
	case len(raw) <= maxCatalogBytes:
		c, err = parse(raw)
	default:
		return fallback(CacheInvalid)
	}
	if err != nil || len(c.all) == 0 {
		observe(CacheInvalid, 0)
		return Catalog{}
	}
	if len(c.all) < embedCount() {
		observe(CacheTooSmall, len(c.all))
		return Catalog{}
	}
	observe(CacheHit, len(c.all))
	return Catalog{index: c}
}

func logLoad(status CacheStatus, count int) {
	switch status {
	case CacheInvalid:
		slog.Warn("model catalog cache ignored", "component", "modelcatalog", "operation", "init", "result", "warning")
	case CacheTooSmall:
		slog.Warn("model catalog cache older than embed, ignored", "component", "modelcatalog", "operation", "init", "result", "warning", "cache", count, "embed", embedCount())
	case CacheHit:
		slog.Info("model catalog loaded from cache", "component", "modelcatalog", "operation", "init", "result", "succeeded", "models", count)
	}
}

type RefreshResult struct {
	ModelCount   int    `json:"model_count"`
	Cache        string `json:"cache"`
	EffectiveFor string `json:"effective_for"`
	Reason       string `json:"reason,omitempty"`
}

// RefreshError is a fixed code, never a transport, filesystem or decoder error.
type RefreshError string

func (e RefreshError) Error() string { return string(e) }

func refreshFailure(err error, fallback RefreshError) RefreshError {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "deadline_exceeded"
	}
	return fallback
}

// Refresh publishes metadata for subsequent snapshots. A nil transport uses
// http.DefaultTransport. The caller's deadline covers the entire operation.
func Refresh(ctx context.Context, configDir string, transport http.RoundTripper) (RefreshResult, error) {
	return refresh(ctx, configDir, transport, false)
}

// RefreshFull publishes the base limits, service index and prices from one
// anonymous response and one atomic replacement.
func RefreshFull(ctx context.Context, configDir string, transport http.RoundTripper) (RefreshResult, error) {
	return refresh(ctx, configDir, transport, true)
}

func refresh(ctx context.Context, configDir string, transport http.RoundTripper, full bool) (RefreshResult, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRefreshTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return RefreshResult{}, refreshFailure(err, "cancelled")
	}
	raw, count, err := downloadCatalog(ctx, transport, full)
	if stopped := ctx.Err(); stopped != nil {
		return RefreshResult{}, refreshFailure(stopped, "cancelled")
	}
	if err != nil {
		return RefreshResult{}, err
	}
	result := RefreshResult{ModelCount: count, Cache: "unchanged", EffectiveFor: "none"}
	if count < embedCount() {
		result.Reason = "catalog_too_small"
		return result, nil
	}
	if err := publishCache(ctx, configDir, raw, full); err != nil {
		if stopped := ctx.Err(); stopped != nil {
			return RefreshResult{}, refreshFailure(stopped, "cancelled")
		}
		result.Reason = "cache_write_failed"
		return result, nil
	}
	return RefreshResult{ModelCount: count, Cache: "stored", EffectiveFor: "next_snapshot"}, nil
}

func downloadCatalog(ctx context.Context, transport http.RoundTripper, full bool) ([]byte, int, error) {
	source, limit := SourceURL, int64(maxCatalogBytes)
	if full {
		source, limit = fullSourceURL, maxFullBytes
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, 0, RefreshError("remote_unavailable")
	}
	req.Header.Set("User-Agent", "StarsCode/0")
	if transport == nil {
		transport = http.DefaultTransport
	}
	// A single anonymous exchange. Never parse or follow Location.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return nil, 0, refreshFailure(err, "remote_unavailable")
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	defer resp.Body.Close()
	if err := ctx.Err(); err != nil {
		return nil, 0, refreshFailure(err, "cancelled")
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, 0, RefreshError("redirect_blocked")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, 0, RefreshError("rate_limited")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, RefreshError("remote_unavailable")
	}
	body := io.Reader(resp.Body)
	// The default transport normally decompresses gzip itself.
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		z, err := gzip.NewReader(body)
		if err != nil {
			return nil, 0, refreshFailure(err, "response_invalid")
		}
		defer z.Close()
		body = z
	default:
		return nil, 0, RefreshError("response_invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(body, limit+1))
	if int64(len(raw)) > limit {
		return nil, 0, RefreshError("response_too_large")
	}
	if err != nil {
		return nil, 0, refreshFailure(err, "response_invalid")
	}
	if full {
		projected, count, err := projectBundle(raw)
		if err != nil {
			return nil, 0, RefreshError("response_invalid")
		}
		if len(projected) > maxFullBytes {
			return nil, 0, RefreshError("response_too_large")
		}
		return projected, count, nil
	}
	c, err := parse(raw)
	if err != nil {
		return nil, 0, RefreshError("response_invalid")
	}
	return raw, len(c.all), nil
}

func cachePath(configDir string) string {
	return filepath.Join(configDir, CacheDirName, CacheFilename)
}

func readCache(configDir string) ([]byte, error) {
	f, err := os.Open(cachePath(configDir))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxFullBytes+1))
}

func writeCache(ctx context.Context, configDir string, raw []byte) error {
	return publishCache(ctx, configDir, raw, false)
}

func publishCache(ctx context.Context, configDir string, raw []byte, full bool) (err error) {
	if strings.TrimSpace(configDir) == "" {
		return errors.New("config directory is required")
	}
	dir := filepath.Join(configDir, CacheDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	path := cachePath(configDir)
	// The exclusive staging file also serializes CLI and Core publishers.
	// Read any previous services only after acquiring the publication slot.
	tmp, err := os.OpenFile(filepath.Join(dir, ".models.dev.tmp"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()
	if !full {
		raw, err = preserveServices(configDir, raw)
		if err != nil {
			tmp.Close()
			return err
		}
	}
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Rename is the publication point. Never downgrade a completed replacement
	// to a cancellation if the caller disconnects after this check.
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func preserveServices(dir string, models []byte) ([]byte, error) {
	old, err := readCache(dir)
	if errors.Is(err, os.ErrNotExist) {
		return models, nil
	}
	if err != nil {
		return nil, err
	}
	b, err := decodeBundle(old)
	if err != nil || b.Providers == nil {
		return models, nil
	}
	b.Models = nil
	if err := json.Unmarshal(models, &b.Models); err != nil {
		return nil, err
	}
	if _, err := b.project(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(b)
	if len(data) > maxFullBytes {
		return nil, errors.New("model catalog too large")
	}
	return data, err
}
