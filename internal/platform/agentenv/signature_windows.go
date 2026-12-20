package agentenv

import (
	"context"
	"crypto/rand"
	"debug/buildinfo"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
	"golang.org/x/sys/windows"
)

var (
	winVerifyTrust   = windows.NewLazySystemDLL("wintrust.dll").NewProc("WinVerifyTrust")
	crypt32          = windows.NewLazySystemDLL("crypt32.dll")
	cryptMsgGetParam = crypt32.NewProc("CryptMsgGetParam")
	cryptMsgClose    = crypt32.NewProc("CryptMsgClose")
)

// Hold a read-only share through hashing, WinTrust, the path-based certificate
// query and the version probe, so all four refer to the same image.
func openNativeImage(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func signedNativeVersion(ctx context.Context, product string, file *os.File) (string, error) {
	base := strings.ToLower(filepath.Base(file.Name()))
	var publisher string
	switch {
	case product == providerconfig.AntigravityDriver && (base == "agy.exe" || base == "antigravity.exe"):
		publisher = "Google LLC"
	case product == providerconfig.CodexDriver && base == "codex.exe":
		publisher = "OpenAI OpCo, LLC"
	case product == providerconfig.ClaudeDriver && base == "claude.exe":
		publisher = "Anthropic, PBC"
	default:
		return "", errNativeMismatch
	}
	if err := verifyPublisher(file, publisher, product == providerconfig.ClaudeDriver); err != nil {
		return "", err
	}
	// Desktop applications can share both the publisher and the basename.
	image, err := pe.NewFile(file)
	if err != nil {
		return "", errNativeUnknown
	}
	var subsystem uint16
	switch header := image.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		subsystem = header.Subsystem
	case *pe.OptionalHeader32:
		subsystem = header.Subsystem
	}
	if subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		return "", errNativeMismatch
	}
	if product == providerconfig.AntigravityDriver {
		// agy can print a bare version. Identify the signed CLI entry point
		// independently before allowing a Google binary to run.
		info, err := buildinfo.Read(file)
		if err != nil || info.Path != "google3/third_party/jetski/cmd/cli/cli" {
			return "", errNativeMismatch
		}
	}
	return probeSignedVersion(ctx, product, file.Name())
}

func verifyPublisher(file *os.File, publisher string, either bool) error {
	if _, err := file.Seek(0, 0); err != nil {
		return errNativeUnknown
	}
	path, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(file.Name()))
	if err != nil || winVerifyTrust.Find() != nil || cryptMsgGetParam.Find() != nil || cryptMsgClose.Find() != nil {
		return errNativeUnknown
	}
	// Verify the primary embedded signature, the same signer queried below.
	const verifySpecific = 1 // WSS_VERIFY_SPECIFIC, signature index 0
	settings := windows.WinTrustSignatureSettings{Size: uint32(unsafe.Sizeof(windows.WinTrustSignatureSettings{})), Flags: verifySpecific}
	info := windows.WinTrustFileInfo{
		Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: path, File: windows.Handle(file.Fd()),
	}
	data := windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&info),
		StateAction:                     windows.WTD_STATEACTION_IGNORE, SignatureSettings: &settings,
		ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_REVOCATION_CHECK_NONE,
	}
	status, _, _ := winVerifyTrust.Call(uintptr(windows.InvalidHWND), uintptr(unsafe.Pointer(&windows.WINTRUST_ACTION_GENERIC_VERIFY_V2)), uintptr(unsafe.Pointer(&data)))
	if code := windows.Handle(uint32(status)); code != 0 {
		switch {
		case code == windows.CERT_E_REVOCATION_FAILURE:
			return errNativeUnknown
		case code >= windows.TRUST_E_NOSIGNATURE && code <= windows.CERT_E_INVALID_NAME,
			code >= windows.TRUST_E_NO_SIGNER_CERT && code <= windows.TRUST_E_FINANCIAL_CRITERIA,
			code == windows.TRUST_E_SUBJECT_NOT_TRUSTED, code == windows.TRUST_E_SUBJECT_FORM_UNKNOWN,
			code == windows.NTE_BAD_SIGNATURE, code == windows.CRYPT_E_BAD_MSG:
			return errNativeMismatch
		default:
			return errNativeUnknown
		}
	}

	var store, msg windows.Handle
	if err := windows.CryptQueryObject(windows.CERT_QUERY_OBJECT_FILE, unsafe.Pointer(path),
		windows.CERT_QUERY_CONTENT_FLAG_PKCS7_SIGNED_EMBED, windows.CERT_QUERY_FORMAT_FLAG_BINARY,
		0, nil, nil, nil, &store, &msg, nil); err != nil {
		return errNativeUnknown
	}
	defer windows.CertCloseStore(store, 0)
	defer cryptMsgClose.Call(uintptr(msg))
	const signerCount = 5 // CMSG_SIGNER_COUNT_PARAM
	var count uint32
	size := uint32(unsafe.Sizeof(count))
	ok, _, _ := cryptMsgGetParam.Call(uintptr(msg), signerCount, 0, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return errNativeUnknown
	}
	if count != 1 || settings.VerifiedSigIndex != 0 {
		return errNativeMismatch
	}
	// Resolve the signer by issuer and serial, never by searching the
	// certificate bag for a matching name or using the timestamp authority.
	const signerCertInfo = 7 // CMSG_SIGNER_CERT_INFO_PARAM
	ok, _, _ = cryptMsgGetParam.Call(uintptr(msg), signerCertInfo, 0, 0, uintptr(unsafe.Pointer(&size)))
	if ok == 0 || uintptr(size) < unsafe.Sizeof(windows.CertInfo{}) || size > 1<<20 {
		return errNativeUnknown
	}
	buf := make([]byte, size)
	ok, _, _ = cryptMsgGetParam.Call(uintptr(msg), signerCertInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return errNativeUnknown
	}
	cert, err := windows.CertFindCertificateInStore(store, windows.X509_ASN_ENCODING|windows.PKCS_7_ASN_ENCODING,
		0, windows.CERT_FIND_SUBJECT_CERT, unsafe.Pointer(&buf[0]), nil)
	if err != nil {
		return errNativeUnknown
	}
	defer windows.CertFreeCertificateContext(cert)
	// Read individual Subject attributes, including commas inside a name.
	matches := func(oid string) (bool, error) {
		id, _ := windows.BytePtrFromString(oid)
		var name [256]uint16
		n := windows.CertGetNameString(cert, windows.CERT_NAME_ATTR_TYPE, 0, unsafe.Pointer(id), &name[0], uint32(len(name)))
		if n == 0 {
			return false, errNativeUnknown
		}
		return int(n) == len(publisher)+1 && windows.UTF16ToString(name[:n]) == publisher, nil
	}
	cn, cnErr := matches("2.5.4.3")
	org, orgErr := matches("2.5.4.10")
	if cnErr != nil || orgErr != nil {
		return errNativeUnknown
	}
	if cn && org || either && (cn || org) {
		return nil
	}
	return errNativeMismatch
}

// Only a trusted publisher's native console program reaches this probe.
// No project, instance configuration, login directory or parent environment.
func probeSignedVersion(ctx context.Context, product, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cache, err := installationCache()
	if err != nil {
		return "", errNativeUnknown
	}
	home := filepath.Join(cache, ".starscode-version-"+rand.Text())
	policy, err := currentUserDirectories()
	if err != nil || policy.createPrivateDirectory(home) != nil {
		return "", errNativeUnknown
	}
	defer os.RemoveAll(home)
	cmd := exec.Command(path, "--version")
	cmd.Dir = home
	cmd.Env, err = appendSystemEnv([]string{
		"HOME=" + home, "USERPROFILE=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home,
		"TEMP=" + home, "TMP=" + home, "CODEX_HOME=" + home, "CLAUDE_CONFIG_DIR=" + home,
		antigravityNoUpdate, "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	})
	if err != nil {
		return "", errNativeUnknown
	}
	deadline := time.Now().Add(5 * time.Second)
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	output, err := runManagedProbe(probe, cmd, product, "official CLI version", 512, deadline, true)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if f := providerapi.FailureOf(err); f != nil && f.Code == "protocol_invalid" {
			return "", errNativeVersion
		}
		return "", errNativeUnknown
	}
	return parseSignedVersion(product, string(output))
}

func parseSignedVersion(product, output string) (string, error) {
	version := strings.TrimSuffix(strings.TrimSuffix(output, "\n"), "\r")
	var ok bool
	switch product {
	case providerconfig.CodexDriver:
		version, ok = strings.CutPrefix(version, "codex-cli ")
	case providerconfig.ClaudeDriver:
		version, ok = strings.CutSuffix(version, " (Claude Code)")
	case providerconfig.AntigravityDriver:
		version, ok = strings.TrimPrefix(version, "Version: "), true
	}
	if !ok || !CompatibleVersion(product, version) {
		return "", errNativeVersion
	}
	return version, nil
}
