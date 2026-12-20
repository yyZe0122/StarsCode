package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTag       = "v2.10.0"
	testInstaller = "StarsCode-Desktop-2.10.0-Windows-x64-Setup.exe"
	testPackage   = "StarsCode desktop test installer\n"
	testNotes     = "# StarsCode v2.10.0\r\n\r\n## Highlights\r\n\r\n- Update Windows\r\n\r\n## 主要变化\r\n\r\n- 桌面更新\r\n\r\n"
)

type vector struct {
	PublicKey string `json:"public_key"`
	Message   string `json:"message"`
	Signature string `json:"signature"`
}

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(key.N.Bytes()))
	t.Setenv("STARSCODE_UPDATE_PRIVATE_KEY", base64.StdEncoding.EncodeToString(der))
	return key
}

func publicVector(t *testing.T) vector {
	t.Helper()
	var v vector
	decoder := json.NewDecoder(bytes.NewReader(get(t, "testdata/desktop-update-v1.json")))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPublicVector(t *testing.T) {
	v := publicVector(t)
	t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", v.PublicKey)
	t.Setenv("STARSCODE_UPDATE_PRIVATE_KEY", "")
	sig, err := base64.StdEncoding.DecodeString(v.Signature)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), testInstaller)
	put(t, path, []byte(testPackage))
	put(t, path+".sig", sig)
	msg, err := message(testTag, path, []byte(testNotes))
	if err != nil || string(msg) != v.Message {
		t.Fatalf("unexpected message %q: %v", msg, err)
	}
	if err := checkUpdate("verify", testTag, path, []byte(testNotes)); err != nil {
		t.Fatal(err)
	}
}

func TestKeyRejection(t *testing.T) {
	v := publicVector(t)
	key, err := base64.StdEncoding.DecodeString(v.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	short, even := bytes.Clone(key), bytes.Clone(key)
	short[0] &= 0x7f
	even[len(even)-1] &^= 1
	for _, raw := range []string{"", "not-base64", v.PublicKey + "\n", v.PublicKey[4:],
		base64.StdEncoding.EncodeToString(short), base64.StdEncoding.EncodeToString(even)} {
		t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", raw)
		if run([]string{"check-key"}) == nil {
			t.Fatal("accepted malformed update key")
		}
	}
	t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", v.PublicKey)
	if err := run([]string{"check-key"}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"invalid-secret!", base64.StdEncoding.EncodeToString([]byte("private test input"))} {
		t.Setenv("STARSCODE_UPDATE_PRIVATE_KEY", raw)
		pub, err := publicKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sign(pub, [sha256.Size]byte{}); err == nil || strings.Contains(err.Error(), raw) {
			t.Fatal("accepted or disclosed malformed signing key")
		}
	}
}

func TestSignAndVerify(t *testing.T) {
	v := publicVector(t)
	key := testKey(t)
	t.Chdir(t.TempDir())
	put(t, testInstaller, []byte(testPackage))
	put(t, "notes.md", []byte(testNotes))
	if err := run([]string{"sign", testTag, testInstaller, "notes.md"}); err != nil {
		t.Fatal(err)
	}
	sig := get(t, testInstaller+".sig")
	if len(sig) != 384 {
		t.Fatalf("signature size = %d", len(sig))
	}
	t.Run("wrong key", func(t *testing.T) {
		t.Setenv("STARSCODE_UPDATE_PUBLIC_KEY", v.PublicKey)
		if checkUpdate("verify", testTag, testInstaller, []byte(testNotes)) == nil {
			t.Fatal("verified a signature made by another key")
		}
		pub, err := publicKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sign(pub, [sha256.Size]byte{}); err == nil {
			t.Fatal("signed with a private key different from the embedded key")
		}
	})
	t.Setenv("STARSCODE_UPDATE_PRIVATE_KEY", "")
	verify := func() error { return run([]string{"verify", testTag, testInstaller, "notes.md"}) }
	put(t, "notes.md", normalizedBody([]byte(testNotes)))
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{testNotes + " ", strings.Replace(testNotes, "Windows", "Linux", 1),
		strings.Replace(testNotes, "Update", "Up\rdate", 1), strings.Replace(testNotes, testTag, "v2.9.0", 1)} {
		put(t, "notes.md", []byte(body))
		if verify() == nil {
			t.Fatal("accepted changed release notes")
		}
	}
	put(t, "notes.md", []byte(testNotes))
	put(t, testInstaller, bytes.ReplaceAll([]byte(testPackage), []byte("test"), []byte("fake")))
	if verify() == nil {
		t.Fatal("accepted a same-size package substitution")
	}
	put(t, testInstaller, []byte(testPackage))
	for _, tag := range []string{"v2.9.0", "2.10.0", "v02.10.0", "v2.10.0-rc.1", "v2.10.0+build", "v2.10.0\n"} {
		if checkUpdate("verify", tag, testInstaller, []byte(testNotes)) == nil {
			t.Fatalf("accepted tag %q", tag)
		}
	}
	for _, name := range []string{strings.Replace(testInstaller, "x64", "ARM64", 1),
		strings.ToLower(testInstaller), "starscode-desktop_2.10.0_windows_amd64_unsigned.exe",
		strings.Replace(testInstaller, "2.10.0", "2.9.0", 1), testInstaller + ".bak"} {
		put(t, name, []byte(testPackage))
		put(t, name+".sig", sig)
		if checkUpdate("verify", testTag, name, []byte(testNotes)) == nil {
			t.Fatalf("accepted installer %q", name)
		}
	}
	msg, err := message(testTag, testInstaller, []byte(testNotes))
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []struct {
		replace, with string
		salt          int
	}{
		{"windows-amd64", "windows-arm64", 32},
		{"yyZe0122/StarsCode", "other/StarsCode", 32},
		{"stable", "beta", 32},
		{"v2.10.0", "v2.9.0", 32},
		{"v1\n", "v2\n", 32},
		{"", "", 20},
	} {
		sum := sha256.Sum256(bytes.Replace(msg, []byte(variant.replace), []byte(variant.with), 1))
		bad, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, sum[:], &rsa.PSSOptions{SaltLength: variant.salt})
		if err != nil {
			t.Fatal(err)
		}
		put(t, testInstaller+".sig", bad)
		if verify() == nil {
			t.Fatalf("accepted mismatched signature for %+v", variant)
		}
	}
	sig[0] ^= 1
	for _, bad := range [][]byte{sig, sig[:383], append(sig, 0)} {
		put(t, testInstaller+".sig", bad)
		if verify() == nil {
			t.Fatal("accepted malformed signature")
		}
	}
	if err := os.Remove(testInstaller + ".sig"); err != nil {
		t.Fatal(err)
	}
	if verify() == nil || checkUpdate("sign", testTag, testInstaller, []byte(testNotes)) == nil {
		t.Fatal("accepted absent signature or private key")
	}
}
