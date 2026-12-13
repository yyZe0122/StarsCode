package modelcatalog

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadObserverCacheBoundaries(t *testing.T) {
	if got := LoadWithObserver("\u3000", func(CacheStatus, int) {
		t.Fatal("reported a load without a configuration directory")
	}); got.index != nil {
		t.Fatal("expected the embedded catalog")
	}
	const id = "SENSITIVE-model"
	full := fullCatalog(t, id, Limits{Context: 90000})
	padded := append(full, bytes.Repeat([]byte(" "), maxCatalogBytes+1-len(full))...)
	for _, tc := range []struct {
		name   string
		raw    []byte
		status CacheStatus
		count  int
	}{
		{"empty", nil, CacheInvalid, 0},
		{"empty-index", []byte(`{}`), CacheInvalid, 0},
		{"malformed", []byte(`{"SENSITIVE":`), CacheInvalid, 0},
		{"exact-limit", padded[:maxCatalogBytes], CacheHit, embedCount() + 1},
		{"oversize", padded, CacheInvalid, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, CacheDirName), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cachePath(dir), tc.raw, 0600); err != nil {
				t.Fatal(err)
			}
			calls := 0
			catalog := LoadWithObserver(dir, func(status CacheStatus, count int) {
				calls++
				if status != tc.status || count != tc.count {
					t.Fatalf("cache outcome = %d/%d, want %d/%d", status, count, tc.status, tc.count)
				}
			})
			hit := tc.status == CacheHit
			if calls != 1 || (catalog.index != nil) != hit || (catalog.Lookup(id).Context == 90000) != hit {
				t.Fatalf("observer calls = %d, expected cache hit = %t", calls, hit)
			}
		})
	}
}
