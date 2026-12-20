package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseReadback(t *testing.T) {
	v := publicVector(t)
	t.Setenv("STARSCODE_UPDATE_PRIVATE_KEY", "")
	for _, tag := range []string{testTag, testTag + "-rc.1"} {
		t.Run(tag, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.Mkdir("dist", 0o755); err != nil {
				t.Fatal(err)
			}
			prerelease, draft := tag != testTag, false
			notes := []byte(strings.Replace(testNotes, testTag, tag, 1))
			r := release{Tag: tag, Draft: &draft, Prerelease: &prerelease, Body: string(normalizedBody(notes)) + "\n"}
			installer := strings.Replace(testInstaller, testTag[1:], tag[1:], 1)
			add := func(path string, data []byte) {
				put(t, path, data)
				r.Assets = append(r.Assets, asset{
					ID: int64(len(r.Assets) + 1), Name: filepath.Base(path), State: "uploaded",
					Size: int64(len(data)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)),
				})
			}
			var archives []string
			for _, suffix := range []string{"Linux-ARM64.tar.gz", "Linux-x64.tar.gz", "Windows-ARM64.zip",
				"Windows-x64.zip", "macOS-AppleSilicon.tar.gz", "macOS-Intel.tar.gz"} {
				name := "StarsCode-CLI-" + tag[1:] + "-" + suffix
				archives = append(archives, name)
				add(filepath.Join("dist", name), []byte(name))
			}
			add(installer, []byte(testPackage))
			var manifest strings.Builder
			for _, a := range r.Assets {
				fmt.Fprintf(&manifest, "%s  %s\n", strings.TrimPrefix(a.Digest, "sha256:"), a.Name)
			}
			add(filepath.Join("dist", "checksums.txt"), []byte(manifest.String()))
			check := func(data release) error {
				raw, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				return checkRelease(bytes.NewReader(raw), tag, installer, notes, archives)
			}
			if prerelease {
				t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", "")
			} else {
				t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", v.PublicKey)
				if check(r) == nil {
					t.Fatal("accepted an unsigned stable release")
				}
				sig, err := base64.StdEncoding.DecodeString(v.Signature)
				if err != nil {
					t.Fatal(err)
				}
				add(installer+".sig", sig)
			}
			if err := check(r); err != nil {
				t.Fatal(err)
			}
			for name, change := range map[string]func(*release){
				"wrong tag":      func(b *release) { b.Tag = "v2.9.0" },
				"changed body":   func(b *release) { b.Body += " " },
				"draft":          func(b *release) { b.Draft = new(true) },
				"channel":        func(b *release) { b.Prerelease = new(!prerelease) },
				"missing asset":  func(b *release) { b.Assets = b.Assets[:len(b.Assets)-1] },
				"extra asset":    func(b *release) { b.Assets = append(b.Assets, asset{}) },
				"duplicate ID":   func(b *release) { b.Assets[1].ID = b.Assets[0].ID },
				"duplicate name": func(b *release) { b.Assets[1].Name = b.Assets[0].Name },
				"wrong case":     func(b *release) { b.Assets[0].Name = strings.ToLower(b.Assets[0].Name) },
				"wrong size":     func(b *release) { b.Assets[0].Size++ },
				"wrong digest":   func(b *release) { b.Assets[len(b.Assets)-1].Digest = "sha256:bad" },
				"pending":        func(b *release) { b.Assets[0].State = "pending" },
			} {
				bad := r
				bad.Assets = append([]asset(nil), r.Assets...)
				change(&bad)
				if check(bad) == nil {
					t.Errorf("accepted %s", name)
				}
			}
			// Even a matching remote digest cannot authorize an eighth checksum.
			badManifest := []byte(manifest.String() + strings.Repeat("0", 64) + "  " + installer + ".sig\n")
			put(t, filepath.Join("dist", "checksums.txt"), badManifest)
			r.Assets[7].Size = int64(len(badManifest))
			r.Assets[7].Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(badManifest))
			if check(r) == nil {
				t.Fatal("accepted an extra manifest entry")
			}
		})
	}
}
