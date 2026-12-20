// Command desktop-sign signs and verifies stable Windows desktop updates.
// It uses only the standard library and never starts another process.
package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const signatureSize = 384

var (
	stableTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	pss       = rsa.PSSOptions{SaltLength: sha256.Size, Hash: crypto.SHA256}
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "desktop-sign:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "check-key" {
		_, err := publicKey()
		return err
	}
	if len(args) != 4 || (args[0] != "sign" && args[0] != "verify" && args[0] != "readback") {
		return errors.New("usage: desktop-sign check-key | (sign|verify|readback) TAG INSTALLER NOTES")
	}
	mode, tag, installer := args[0], args[1], args[2]
	notes, err := os.ReadFile(args[3])
	if err != nil {
		return err
	}
	if mode == "readback" {
		return checkRelease(os.Stdin, tag, installer, notes, strings.Fields(os.Getenv("GO_ARCHIVES")))
	}
	return checkUpdate(mode, tag, installer, notes)
}

func publicKey() (*rsa.PublicKey, error) {
	raw := os.Getenv("STARSCODE_UPDATE_PUBLIC_KEY")
	n, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(raw) != base64.StdEncoding.EncodedLen(signatureSize) ||
		len(n) != signatureSize || n[0]&0x80 == 0 || n[len(n)-1]&1 == 0 {
		return nil, errors.New("STARSCODE_UPDATE_PUBLIC_KEY must be a standard Base64 RSA-3072 modulus")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: 65537}, nil
}

func normalizedBody(body []byte) []byte {
	return bytes.TrimRight(bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n")), "\n")
}

func fileDigest(path string) (string, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", 0, fmt.Errorf("expected a nonempty regular file: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	if n != info.Size() {
		return "", 0, fmt.Errorf("size changed while reading %s", path)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), n, nil
}

func message(tag, installer string, body []byte) ([]byte, error) {
	if !stableTag.MatchString(tag) {
		return nil, errors.New("expected a stable vX.Y.Z tag")
	}
	name := "starscode-desktop_" + tag[1:] + "_windows_amd64_unsigned.exe"
	if filepath.Base(installer) != name {
		return nil, fmt.Errorf("expected installer %s", name)
	}
	body = normalizedBody(body)
	if !utf8.Valid(body) || !bytes.HasPrefix(body, []byte("# StarsCode "+tag+"\n")) {
		return nil, errors.New("release notes must start with the matching UTF-8 title")
	}
	sum, size, err := fileDigest(installer)
	if err != nil {
		return nil, err
	}
	if size > 256<<20 {
		return nil, errors.New("installer exceeds 256 MiB")
	}
	return fmt.Appendf(nil, "StarsCode/desktop-update/v1\nyyZe0122/StarsCode\nstable\nwindows-amd64\n%s\n%s\n%d\n%s\n%x\n",
		tag, name, size, sum, sha256.Sum256(body)), nil
}

func checkUpdate(mode, tag, installer string, body []byte) error {
	key, err := publicKey()
	if err != nil {
		return err
	}
	msg, err := message(tag, installer, body)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(msg)
	path := installer + ".sig"
	var signature []byte
	if mode == "sign" {
		signature, err = sign(key, digest)
	} else {
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() || info.Size() != signatureSize {
			return errors.New("expected a regular 384-byte .sig file")
		}
		signature, err = os.ReadFile(path)
	}
	if err != nil {
		return err
	}
	if len(signature) != signatureSize || rsa.VerifyPSS(key, crypto.SHA256, digest[:], signature, &pss) != nil {
		return errors.New("desktop update signature did not verify")
	}
	if mode == "sign" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(signature)
		return errors.Join(err, f.Close())
	}
	return nil
}

func sign(key *rsa.PublicKey, digest [sha256.Size]byte) ([]byte, error) {
	// Never include private material or parser diagnostics in workflow output.
	der, err := base64.StdEncoding.Strict().DecodeString(os.Getenv("STARSCODE_UPDATE_PRIVATE_KEY"))
	if err != nil {
		return nil, errors.New("invalid Base64 desktop signing key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	private, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok || !private.PublicKey.Equal(key) || private.Validate() != nil {
		return nil, errors.New("expected a matching RSA-3072 PKCS#8 signing key")
	}
	return rsa.SignPSS(rand.Reader, private, crypto.SHA256, digest[:], &pss)
}
