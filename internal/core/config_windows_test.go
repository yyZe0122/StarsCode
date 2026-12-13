package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"golang.org/x/sys/windows"
)

func TestCredentialRetryAfterReplacementDenied(t *testing.T) {
	dir := configHome(t)
	path := filepath.Join(dir, "env")
	const before = "KEY=old\r\n"
	if err := os.WriteFile(path, []byte(before), 0600); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	init, err := c.ConfigInit(localipc.ConfigInitParams{ExpectedRevision: currentView(t, c).SavedRevision, Main: "p/m",
		Provider: providerconfig.NewProvider{ID: "p", Fields: providerconfig.Fields{"options": providerconfig.Fields{"baseURL": "https://example.invalid", "apiKey": "{env:KEY}"}}}})
	if err != nil {
		t.Fatal(err)
	}
	p := localipc.CredentialSetParams{ExpectedRevision: init.ConfigWrite.SavedRevision,
		Target: providerconfig.CredentialTarget{ProviderID: "p", Field: "apiKey"}, Key: "KEY", Value: "replacement"}
	// Permit the revision reads but deny replacement of the existing file.
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CredentialSet(p)
	if closeErr := windows.CloseHandle(h); closeErr != nil {
		t.Fatal(closeErr)
	}
	requireCode(t, err, "config_io_error")
	if raw, err := os.ReadFile(path); err != nil || string(raw) != before {
		t.Fatal("denied rename changed env")
	}
	if v := currentView(t, c); v.Main != "p/m" || v.SavedRevision != p.ExpectedRevision {
		t.Fatal("credential failure rolled back initialization")
	}
	if paths, _ := filepath.Glob(filepath.Join(dir, ".config-*")); len(paths) != 0 {
		t.Fatal("private temp remains")
	}
	wrote, err := c.CredentialSet(p)
	if err != nil || wrote.ConfigWrite.SavedRevision == p.ExpectedRevision {
		t.Fatalf("credential retry: %v", err)
	}
}
