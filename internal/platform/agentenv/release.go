package agentenv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentrelease"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	ClaudeVersion      = "2.1.332"
	AntigravityVersion = "1.5.30"
	// https://github.com/openai/codex/releases/expanded_assets/rust-v0.177.4
	codexWindowsVersion = "0.177.4"
	codexWindowsSHA256  = "a7e945068d6eee4c2f6ffbaf0e7532fb1f2fbee787f87c967c0303d81a19b03b"
	// Windows x64 standalone release and the native CLI shipped in Codex Desktop.
	codex1771Version = "0.177.1"
	codex1771SHA256  = "ab1015a9ca50a0cb7cbc97a80b7d4f8f91472a5f9d66c44db25eb357b9d56f50"
	codexStoreSHA256 = "c30054e1e11e6362f1f4f30ae50b0100cfc37fc5c5ff47a81ba541532fbbd8ef"
)

// Only the Windows x64 native images have been verified for these releases.
// Keep the six 1.5.30 pins below separate so a match always identifies one release.
var antigravityWindowsAMD64 = map[string]string{
	"1.5.31": "398ebccb80f95b5f181b8217efaa871d32ef98b4675b1d1188327102325e9c8b",
	"1.5.32": "bf14c83056131bbb96e0c33ce2596483664cfe94cd3702744f1644f41280902a",
}

// These are hashes of the final native files, not their archives or wrappers.
var nativeSHA256 = map[string]map[string][]string{
	// https://github.com/openai/codex/releases/expanded_assets/rust-v0.171.0
	// Published .exe hashes and binaries from the verified macOS and musl tarballs.
	providerconfig.CodexDriver: {
		"windows/amd64": {"cefea4ffee1fff04983a99c0dda99944d8b380e891e740a28b32f4b815a6e0b7"},
		"windows/arm64": {"33a3248aa0f0b31b69a987658915517b0faed6498956ad823396353845033730"},
		"linux/amd64":   {"b76a027d6b210f9a8da7aaf321dd235c700f0ef7a794d4a5314b9af6c134f0f0"},
		"linux/arm64":   {"9ba12ec7712e2905b2ea00791f4ebddc9528629cc955d11d25272de445e10643"},
		"darwin/amd64":  {"0cc2c99ee61041ecde0c848f85861ea9cb6e45c5c136fd66383a7eb2198e307c"},
		"darwin/arm64":  {"fc8d77cf7585aded2b9bc487dad29c4ee2f066123e4e76dd3b17653a8322ce42"},
	},
	// https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases/2.1.332/manifest.json
	providerconfig.ClaudeDriver: {
		"windows/amd64": {"e6652f9170a07df45f1db3e0520f1df0f7b385181ff74f70f49398a67b5fd320"},
		"windows/arm64": {"3e5f5a60279364592f2be7b35a7812f8474e5c8ac809203ceb0a4b12bcd02f32"},
		"linux/amd64":   {"a2df1f41bb00250992926420d0063f89b127cb81abdd284dbefb80c50ff1d026", "81f466623d672aed9504ad29b8bb2f240b24f3cc05c255054649250720a1900f"},
		"linux/arm64":   {"50c305fcb8912851ce774429131d94ed6f84edbe3d8d0ed7a59dade5d893acc0", "122dd3751257a9e769d8c08b19d16e45f3e86c43a09e18d7182fc01c81143246"},
		"darwin/amd64":  {"3ceb285194091d45b150561ac5d58ab5a58cddcdc6d086f883039a652c037cfa"},
		"darwin/arm64":  {"5b8214f8f082f3187420b27b4063b9b4f4d9412cd66ea436d6d1966ad582700f"},
	},
	// https://github.com/google-antigravity/antigravity-cli/releases/expanded_assets/1.5.30
	// antigravity[.exe] from each verified agy_cli archive.
	providerconfig.AntigravityDriver: {
		"windows/amd64": {"5e7a6620d8b46f020381b7e0b39b40eb962714e6c41f603dbb3311085c8efd66"},
		"windows/arm64": {"c47d8c1939696ebf8f6b8976b4d0dd00e676e88a01c32c3e769b6345b8dbfd7b"},
		"linux/amd64":   {"54665b3dac7445b08a0c2807e6db12de03ff5872e3d3adb59f8a0a8b1ead9c78"},
		"linux/arm64":   {"6c4c301c7aaf7387d9dfd79fdee3a6807b7a65834e99b9652be7162e063c29df"},
		"darwin/amd64":  {"2dcd2bae87fdf081ae931fcce9069fce545aad230b2be0ba1cc8cd62ba5bfdea"},
		"darwin/arm64":  {"7cd27f5a70f4ac8987f71f63bd46cea9be4eb02eb7782495dce665c7b37adc11"},
	},
}

var (
	errNativePlatform = errors.New("no verified official executable for this platform")
	errNativeMismatch = errors.New("official executable identity mismatch")
	errNativeVersion  = errors.New("incompatible official executable version")
	errNativeUnknown  = errors.New("could not verify the official executable")
)

func nativeFailure(err error) *providerapi.Failure {
	switch err {
	case errNativeMismatch:
		return providerapi.OfficialFailure("agentenv", "digest_mismatch")
	case errNativeVersion:
		return providerapi.OfficialFailure("agentenv", "version_mismatch")
	case errNativePlatform:
		return providerapi.NewFailure("executable_unavailable")
	default:
		return providerapi.NewFailure("verification_unknown")
	}
}

// The inspection wire only accepts three numbers plus build metadata.
// Keep the original SemVer for IDs, scopes, launch and protocol comparisons.
func InspectionVersion(version string) string {
	release, build, built := strings.Cut(version, "+")
	core, pre, prerelease := strings.Cut(release, "-")
	if !prerelease {
		return version
	}
	label := core + "+pre." + pre
	if built {
		label += ".build." + build
	}
	return label
}

// CompatibleVersion compares with a stable minimum. A prerelease, e.g. a
// bundled Codex alpha, must have a strictly newer major/minor/patch tuple.
func CompatibleVersion(product, version string) bool {
	label := InspectionVersion(version)
	if len(label) > 64 {
		return false
	}
	minimum := (LocalCLI{Product: product}).VerifiedVersion(ClaudeVersion)
	release, _, _ := strings.Cut(version, "+")
	if _, pre, ok := strings.Cut(release, "-"); ok {
		// The release comparator validates the common identifier alphabet and
		// nonempty components. Numeric prerelease identifiers also forbid 01.
		for part := range strings.SplitSeq(pre, ".") {
			if len(part) > 1 && part[0] == '0' && strings.Trim(part, "0123456789") == "" {
				return false
			}
		}
		newer := agentrelease.UpdateAvailable(minimum, label)
		return newer != nil && *newer
	}
	older := agentrelease.UpdateAvailable(version, minimum)
	return older != nil && !*older
}

func officialProduct(instance providerconfig.OfficialInstance) string {
	if instance.Driver() == providerconfig.ACPDriver {
		return instance.ACPProfile()
	}
	return instance.Driver()
}

// Keep the diagnostic tied to the exact image check. Equal version strings
// can come from different release channels.
type nativeCheck struct {
	version, verification string
}

func knownRelease(version string) nativeCheck {
	return nativeCheck{version, "known_sha256"}
}

func inspectNativeVersion(ctx context.Context, product, path string) (string, error) {
	check, err := inspectNativeImage(ctx, product, path)
	return check.version, err
}

// Installation scans take a short shared lock. Launches and installers already
// hold their own lock across verification and subsequent process cleanup.
func inspectNativeImage(ctx context.Context, product, path string) (nativeCheck, error) {
	var use InstallationUse
	if err := use.acquire(path); err != nil {
		return nativeCheck{}, err
	}
	defer use.Release()
	return verifyNativeImage(ctx, product, path)
}

func nativeVersion(ctx context.Context, product, path string) (string, error) {
	check, err := verifyNativeImage(ctx, product, path)
	return check.version, err
}

// Identify the final native image before trusting any self-reported version.
func verifyNativeImage(ctx context.Context, product, path string) (nativeCheck, error) {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	want := nativeSHA256[product][platform]
	if product == providerconfig.KimiCodeACPProfile {
		want = []string{expectedKimiCodeSHA256(runtime.GOOS, runtime.GOARCH)}
	}
	if len(want) == 0 || want[0] == "" {
		return nativeCheck{}, errNativePlatform
	}
	file, err := openNativeImage(path)
	if err != nil {
		return nativeCheck{verification: "read_failed"}, errNativeUnknown
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, inspectionReader{ctx, file}); err != nil {
		if ctx.Err() != nil {
			return nativeCheck{}, ctx.Err()
		}
		return nativeCheck{verification: "read_failed"}, errNativeUnknown
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	if product == providerconfig.AntigravityDriver && platform == "windows/amd64" {
		for version, hash := range antigravityWindowsAMD64 {
			if hash == sum {
				return knownRelease(version), nil
			}
		}
	}
	if product == providerconfig.CodexDriver && platform == "windows/amd64" {
		switch sum {
		case codexWindowsSHA256:
			return knownRelease(codexWindowsVersion), nil
		case codex1771SHA256:
			return knownRelease(codex1771Version), nil
		case codexStoreSHA256:
			if registeredCodexCLI(path) {
				return knownRelease(codex1771Version), nil
			}
			return nativeCheck{}, errNativeMismatch
		}
	}
	if slices.Contains(want, sum) {
		return knownRelease((LocalCLI{Product: product}).VerifiedVersion(ClaudeVersion)), nil
	}
	if product == providerconfig.KimiCodeACPProfile {
		return nativeCheck{}, errNativeMismatch
	}
	version, err := signedNativeVersion(ctx, product, file)
	if err != nil {
		return nativeCheck{}, err
	}
	return nativeCheck{version, "windows_signature"}, nil
}
