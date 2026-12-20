package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Read the REST response supplied by gh. Do not pretty-print or shell-expand
// the release body before verifying it against the signed bytes.
type release struct {
	Tag        string  `json:"tag_name"`
	Draft      *bool   `json:"draft"`
	Prerelease *bool   `json:"prerelease"`
	Body       string  `json:"body"`
	Assets     []asset `json:"assets"`
}

type asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func checkRelease(input io.Reader, tag, installer string, notes []byte, archives []string) error {
	var r release
	raw, err := io.ReadAll(io.LimitReader(input, (1<<20)+1))
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("release metadata exceeds 1 MiB")
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	prerelease := strings.Contains(tag, "-")
	if r.Tag != tag || r.Draft == nil || *r.Draft || r.Prerelease == nil || *r.Prerelease != prerelease {
		return errors.New("unexpected published tag, draft or prerelease status")
	}
	if !bytes.Equal(normalizedBody([]byte(r.Body)), normalizedBody(notes)) {
		return errors.New("published release body differs from the committed notes")
	}
	if len(archives) != 6 {
		return errors.New("expected six Go archives")
	}
	files := map[string]string{
		"checksums.txt":          filepath.Join("dist", "checksums.txt"),
		filepath.Base(installer): installer,
	}
	for _, name := range archives {
		files[name] = filepath.Join("dist", name)
	}
	if len(files) != 8 {
		return errors.New("duplicate release file names")
	}
	if !prerelease {
		if err := checkUpdate("verify", tag, installer, []byte(r.Body)); err != nil {
			return err
		}
		files[filepath.Base(installer)+".sig"] = installer + ".sig"
	}
	if len(r.Assets) != len(files) {
		return fmt.Errorf("expected %d published assets", len(files))
	}
	seen := make(map[int64]bool)
	// GoReleaser sorts the seven package hashes by file name. Keep the
	// signature outside that list even when checking a stable release.
	slices.SortFunc(r.Assets, func(a, b asset) int { return strings.Compare(a.Name, b.Name) })
	var manifest strings.Builder
	for _, a := range r.Assets {
		path, ok := files[a.Name]
		if !ok || a.ID <= 0 || seen[a.ID] || a.State != "uploaded" {
			return errors.New("unexpected, duplicate or incomplete release asset")
		}
		seen[a.ID] = true
		delete(files, a.Name)
		sum, size, err := fileDigest(path)
		if err != nil {
			return err
		}
		if a.Size != size || a.Digest != "sha256:"+sum {
			return fmt.Errorf("published size or digest differs for %s", a.Name)
		}
		if a.Name != "checksums.txt" && !strings.HasSuffix(a.Name, ".sig") {
			fmt.Fprintf(&manifest, "%s  %s\n", sum, a.Name)
		}
	}
	checksums, err := os.ReadFile(filepath.Join("dist", "checksums.txt"))
	if err != nil {
		return err
	}
	if string(checksums) != manifest.String() {
		return errors.New("checksums.txt does not match the seven published packages")
	}
	return nil
}
