package tools

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

func TestMediaExportCompetingPublisher(t *testing.T) {
	dir, err := pathsecurity.RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := t.TempDir()
	// Force a second export to win between the first one's sync and rename.
	ctx := fileCheckContext{Context: t.Context(), check: func() {
		if !stagedFileExists(t, dir) {
			t.Fatal("expected a staged export")
		}
		if err := ExportMedia(t.Context(), dir, config, "img", []byte("winner")); err != nil {
			t.Fatal(err)
		}
	}}
	if err := ExportMedia(ctx, dir, config, "img", []byte("loser")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("competing export = %v", err)
	}
	checkFileFixture(t, filepath.Join(dir, "img"), "winner")
	if stagedFileExists(t, dir) {
		t.Fatal("conflict left a staged export")
	}
}
