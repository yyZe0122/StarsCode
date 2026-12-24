# Release process

[scripts/publish-release.sh](../scripts/publish-release.sh) is the publishing entry point. The [PowerShell wrapper](../scripts/publish-release.ps1) delegates to it. The script locates its own checkout, uses the current OS account and never changes Git identity.

The local command validates the committed release, creates an annotated tag if needed and atomically pushes `main` plus that tag. The [Release workflow](../.github/workflows/release.yml) builds the Windows desktop installer and six Go archives from a single tagged commit on `main`. All seven packages use the same Core version and ship in one GitHub Release. The `terminal` branch retains an independent maintenance baseline. Only the Ubuntu `publish` job uploads the Release, using the same script and open-source GoReleaser. Stable releases require a [separately approved desktop signature](#desktop-signing-setup).

## Desktop signing setup

Complete these steps **before pushing the first stable tag**. A local preview cannot inspect the repository settings. Prereleases and snapshots need no signing credentials.

1. Use a dedicated RSA-3072 key with public exponent 65537. Keep the encrypted backup in restricted storage outside the checkout, runner caches and release artifacts. Never reuse Git, package, deployment or Authenticode credentials. Limit who can edit Actions variables, workflows, signing tools and environment protections. Review changes to `main` and restrict creation, movement and deletion of `v*` tags.
2. In GitHub **Settings → Environments**, create `desktop-update-signing`. Restrict deployments to selected **tags** matching `v*`, enable required reviewers and disable administrator bypass before adding the secret. Approval must be manual for each signing job. Verify the Release workflow, tagged commit, workflow changes, installer artifact ID and Windows SHA-256 before approving. Decline requests from other workflows or unexpected commits.
   - **Multiple maintainers (recommended).** Assign an independent key custodian and reviewer. Enable **Prevent self-review** so the person who triggered the run cannot approve it.
   - **Single maintainer.** Designate the maintainer as the required reviewer and leave **Prevent self-review** off. The maintainer must inspect and approve that specific build. This retains the manual gate but provides no second-person review.
3. In **Settings → Secrets and variables → Actions → Variables**, set the repository variable `STARSCODE_UPDATE_PUBLIC_KEY` to the standard Base64 encoding of the **384-byte unsigned big-endian modulus**. Use the padded alphabet with no line breaks. For 384 bytes the result is 512 characters with no trailing `=`. Supply only the modulus. Exclude any ASN.1 sign byte, exponent or PEM envelope. Compare it with the custodian's copy.
4. In **Settings → Environments → desktop-update-signing → Environment secrets**, add `STARSCODE_UPDATE_PRIVATE_KEY`. Its value is single-line standard Base64 of the matching unencrypted PKCS#8 DER. Transfer it directly from the custodian's controlled tool to the environment secret. Keep it out of repository and organization secrets, command arguments, shell history, working files and logs. Only the signing step needs it. The workflow fails if the pair does not match.

For example, on a trusted provisioning host with OpenSSL, `xxd` and authenticated GitHub CLI, the custodian can obtain the public value from an existing encrypted PEM and provision the environment secret as follows. Verify the public exponent and repository settings first. Keep shell tracing off. The private export goes through a pipe. Never run these provisioning commands in the release workflow.

~~~sh
set -euo pipefail
set +x
openssl pkey -in "$ENCRYPTED_KEY" -pubout | openssl pkey -pubin -text -noout
export STARSCODE_UPDATE_PUBLIC_KEY
STARSCODE_UPDATE_PUBLIC_KEY="$(openssl rsa -in "$ENCRYPTED_KEY" -modulus -noout |
  sed 's/^Modulus=//' | xxd -r -p | openssl base64 -A)"
GOPROXY=off go run ./cmd/desktop-sign check-key
printf '%s' "$STARSCODE_UPDATE_PUBLIC_KEY" |
  gh variable set STARSCODE_UPDATE_PUBLIC_KEY --repo yyZe0122/StarsCode
openssl pkcs8 -topk8 -nocrypt -outform DER -in "$ENCRYPTED_KEY" | openssl base64 -A |
  gh secret set STARSCODE_UPDATE_PRIVATE_KEY --repo yyZe0122/StarsCode --env desktop-update-signing
~~~

Install the first trusted build through a trusted distribution channel. Existing clients keep their compiled public key. A change to the repository variable or a Release attachment cannot rotate it. If the private key is lost or compromised, stop signing, revoke environment access and distribute a newly trusted installer through an independently verified channel. Signing protects against an upload-only credential being used to replace a package or its notes. It cannot prevent someone from hiding a release or protect a compromised build system, signer or first installation.

## Prepare and publish

1. Review changes and commit by feature. The script does not stage, commit, stash, merge or force-push.
2. Write and commit the chosen version's notes at docs/history/changelog/vX.Y.Z.md. Use UTF-8 without a BOM, start with the matching title and include at least 400 bytes of meaningful notes and the exact headings shown below. Keep previously released notes unchanged.
3. Move completed entries out of [unreleased.md](history/changelog/unreleased.md), leaving only `# Unreleased` and an empty `## Highlights` section, and include that reset in the notes commit.
4. Run the preview, resolve its blockers, then run the publishing command. Replace vX.Y.Z with the version you chose.

~~~markdown
# StarsCode vX.Y.Z

## Highlights

Describe the user-visible changes and any migration requirements.

## Assets

Choose x64 for Intel or AMD PCs, ARM64 for ARM PCs, and Intel or AppleSilicon for Macs.
The Windows x64 installer runs for the current user and has no Authenticode signature.
Stable desktop updates carry a separate .sig file. Use checksums.txt for the seven packages.
~~~

Windows needs Git for Windows, including Git Bash, and working Git push credentials. The PowerShell wrapper locates Git Bash even when Git was installed through Scoop. Normal publishing does not require local Go, make, GoReleaser, gh, administrator privileges or a manually supplied upload token.

~~~powershell
# Preview: local checks only; no network, file writes, tags or push.
.\scripts\publish-release.ps1 vX.Y.Z -DryRun

# Publish: push main + tag, then let Actions build and upload.
.\scripts\publish-release.ps1 vX.Y.Z
~~~

Linux/macOS use Bash and Git:

~~~sh
bash scripts/publish-release.sh vX.Y.Z --dry-run
bash scripts/publish-release.sh vX.Y.Z
~~~

The command must run from a clean main checkout whose origin push URL points to yyZe0122/StarsCode. Notes must already be committed. The script rejects a failed `git status`, tracked ignored files, a CI skip marker in HEAD, a lightweight tag or an annotated tag on a different commit. Download names and versioned asset links in the notes must match the tag. Publishing also rejects an existing remote tag. Immediately before pushing, it rechecks HEAD and atomically sends the reviewed commit and tag object to their exact remote refs. Local publishing skips test and packaging jobs. Wait for Actions to finish before announcing the release.

Do not put [skip ci], [ci skip], [skip actions], [actions skip], [no ci] or skip-checks: true in the release commit. These markers also suppress the tag-triggered workflow.

## Checks and local snapshots

| Purpose | Linux/macOS | Windows |
| --- | --- | --- |
| Format check and vet | make lint | ./scripts/dev.ps1 -Action lint |
| Format check, vet and cacheable Go tests | make check | ./scripts/dev.ps1 -Action check |
| Short Go tests | make test-unit | ./scripts/dev.ps1 -Action test-unit |
| Full Go tests with `-count=1` | make test-integration | ./scripts/dev.ps1 -Action test-integration |
| Production frontend build and UI tests | make test-ui | ./scripts/dev.ps1 -Action test-ui |
| Locked Rust suite | make test-rust | ./scripts/dev.ps1 -Action test-rust |
| Rust suite including ignored Go integration tests | make test-rust-integration | ./scripts/dev.ps1 -Action test-rust-integration |
| Check generated IPC files, offline Wiki and Codex contract tests | make check-generated | ./scripts/dev.ps1 -Action check-generated |
| Lint, generated files, full Go, UI and full Rust suites | make check-all | ./scripts/dev.ps1 -Action check-all |
| Validate committed release inputs only | bash scripts/publish-release.sh vX.Y.Z --check | ./scripts/publish-release.ps1 vX.Y.Z -Check |
| Build Go-only snapshot archives without publishing | bash scripts/publish-release.sh --snapshot-only | ./scripts/publish-release.ps1 -SnapshotOnly |

Use Go 1.26+ and Python 3.9+ for these checks. `go run ./cmd/ipcgen -check` and `python scripts/build_wiki_offline.py --check` report missing or stale output without updating it. The Wiki check compares the generated bytes in memory with `docs/wiki/assets/offline-pages.js`.

Install locked frontend dependencies with `npm --prefix desktop/ui ci` before building or testing. The Rust desktop integration suite requires the Windows build tools listed below and Go on `PATH`. Both `test-rust-integration` and `check-all` run `go mod download` before Cargo so the integration tests can build Go binaries from the same module cache with `GOPROXY=off`. The download step needs network access when modules are missing.

The Makefile and `scripts/dev.ps1` give each Go package 30 minutes to run its tests (`-timeout=30m`). `test` and `check` allow cached results. PowerShell respects existing Go cache settings unless `-LocalCache` is requested. `make clean` removes `bin/` and `dist/` without clearing the global Go cache.

Snapshot mode needs Go 1.26+ and GoReleaser v2. It accepts a dirty checkout, does not need versioned notes, and replaces the generated `dist/` directory. Omit the version argument to use the current Git state. `GORELEASER_PARALLELISM` defaults to 1 locally and 2 in CI. Set a positive integer to override it. Snapshot checksums cover only the six Go archives. This mode neither builds nor requires a desktop installer.

To build a local **unsigned Windows x64 candidate**, use a clean checkout with Git, Go 1.26+, Rust MSVC, the Visual Studio C++ build tools and Windows SDK, Node.js and npm. Put NSIS 3.13 (`makensis.exe`) and 7-Zip (`7z.exe`) on the build shell's `PATH`. Run these commands from the repository root in PowerShell.

~~~powershell
npm --prefix desktop/ui ci
.\scripts\package-desktop.ps1
~~~

[Packaging](../scripts/package-desktop.ps1) calls the [paired build](../scripts/build-desktop.ps1) with the npm and Cargo lockfiles, then inspects the NSIS contents with 7-Zip without running the installer. It writes `desktop/src-tauri/target/installer/StarsCode-Desktop-<Version>-Windows-x64-Setup.exe` and prints its SHA-256. Without `-Tag`, the version is the desktop Cargo version followed by `-candidate.g` and the first 12 hex digits of the commit. For a tagged build, pass an existing tag pointing at `HEAD`. For example, `-Tag v1.2.3-rc.1` keeps the full `1.2.3-rc.1` version. A local build does not install or publish the app.

## Agent compatibility checks

When changing a driver or the version of an external agent, record the platform, program version, and paths exercised. Keep protocol replay, a local run of the official executable, and a signed-in desktop run separate. An account check or a successful chat covers only that operation.

| Scope | What to verify |
| --- | --- |
| Native, Codex and Claude Code | Start a normal turn and a workflow. Read the requirements, publish the initial artifact, run a dependent node once, then finish. Check that a resumed thread keeps its original tool registration. |
| Generic ACP | Check the negotiated capabilities and permission mode before dispatch. Verify ordinary delegation when supported. Reject workflow roles. |
| Kimi Code and Antigravity CLI | Exercise a root turn, session ownership, and handoff receipts. Reject child and workflow roles before dispatch. |
| Handoff and recovery | Interrupt before sending, after sending but before acknowledgement, and after receipt. Reopen the same test store. An unknown delivery must stay pending without a resend. |
| Workflow subscribers | Check that a recovered artifact keeps its producing attempt, port, type, modality, size, and digest across pages, deltas, and refreshes. |

Use synthetic inputs in a disposable workspace with no account data. Keep only the protocol fields needed to replay the exchange. Exclude credentials, real conversations, local paths, and raw logs. When the upstream format changes, review which side sends the field and how the driver uses it before updating any expectations. Keep identity, permission, and delivery checks in force.

### Checking a Codex upgrade

1. Run `make check-generated` or `./scripts/dev.ps1 -Action check-generated`. This runs [synthetic schema mutations](../scripts/test_check_codex_protocol.py) without Codex. The regular Go suite runs `TestCodexWorkflowReplay` with [redacted Windows x64 frames](../internal/core/testdata/codexfixture/workflow-0.179.0.ndjson). Neither requires an account.
2. Use a trusted native executable and a populated Go module cache. Set `STARSCODE_TEST_CODEX_EXE` to the absolute path for this shell only. Run both checks below from the repository root. In PowerShell use `"$env:STARSCODE_TEST_CODEX_EXE"` in the first command.

```sh
python -B scripts/check_codex_protocol.py --codex "$STARSCODE_TEST_CODEX_EXE"
go test -mod=readonly -count=1 -v ./internal/core -run '^TestCodexWorkflow(Replay|Loopback)$'
```

3. Require two passes and record the CLI version printed by the loopback test. An unset variable skips that test. The [loopback test](../internal/core/codex_workflow_loopback_test.go) starts the real app-server in isolated directories and serves synthetic model responses on localhost. It checks tool registration, the requirements receipt, publication, one dependent execution and completion. Clear the variable after the check.
4. To inspect an existing `app-server generate-json-schema --experimental` export, use `--schema` with the export directory or full JSON bundle in place of `--codex`. The [contract](../protocol/codex-contract.json) tracks the shapes StarsCode consumes and sends. Check any mismatch against the driver and add a regression case before changing the baseline. The check never rewrites it.

## Release workflow

General [CI](../.github/workflows/ci.yml) runs on branch pushes and pull requests. It checks Go code, scripts and generated files, builds and tests the UI and runs the regular locked Rust suite. Stable tags follow `preflight → (desktop + verify) → sign → publish`. The Windows build and Ubuntu verification run in parallel. Prereleases skip `sign`.

1. **Preflight on Ubuntu** (`preflight`). Each job checks out the triggering commit by SHA with full history. The tag must be annotated and point to the checked-out commit, which must be an ancestor of or equal to `origin/main`. A missing tracking ref stops the release. The script validates the committed notes, asset names and empty [unreleased template](history/changelog/unreleased.md). Stable tags require one validated public key shared by the build, signing and publishing jobs. The generated-file checks and offline Codex contract tests must pass.
2. **Build on Windows** (`desktop`). The job caches npm, Cargo and NSIS inputs, installs locked dependencies with Node.js 24, runs the UI tests and verifies the NSIS 3.13 archive digest. `package-desktop.ps1 -Tag` builds the production UI and receives `STARSCODE_UPDATE_PUBLIC_KEY` for stable builds. The job runs the locked Rust suite including ignored Go integration tests, checks the installer name and size, and uploads the installer as an artifact. It passes the artifact ID and SHA-256 to the downstream jobs.
3. **Verify on Ubuntu** (`verify`). With `CGO_ENABLED=0`, the job checks Go dependencies and module consistency, formatting and vet, runs the full Go suite with `-count=1`, validates script syntax and checks the GoReleaser configuration.
4. **Sign on Ubuntu** (`sign`). After both jobs pass and the protected environment grants approval, this read-only job builds the [standalone Go tool](../cmd/desktop-sign/main.go) without a shared cache, extracts notes from the tagged Git object and fetches the installer by artifact ID. It verifies the Windows digest without running the installer. Only the prebuilt signer's `sign TAG INSTALLER NOTES` step receives the private key. It recomputes the message and verifies its own signature before writing `INSTALLER.sig`. A separate step uploads only that file.
5. **Publish on Ubuntu** (`publish`). Only this job has `contents: write`. It downloads the installer and, for stable tags, the approved signature by distinct artifact IDs into `.cache/release-desktop/`, outside `dist/`. It runs `publish-release.sh` with the tag and `--ci-publish`. Before GoReleaser starts, the script checks the file set, Windows digest and committed notes, builds its own verifier and checks the stable signature with the pinned public key. A missing or invalid signature blocks publication.

## Assets and authentication

Starting with v2.3.0, every release contains the following eight assets. A stable release also includes a ninth file, `StarsCode-Desktop-VERSION-Windows-x64-Setup.exe.sig`. `VERSION` omits the leading `v` and retains any prerelease suffix. Windows and Linux use `x64` for Intel and AMD 64-bit PCs and `ARM64` for ARM PCs. The Mac archives distinguish Apple silicon from Intel.

~~~text
StarsCode-CLI-VERSION-Linux-ARM64.tar.gz
StarsCode-CLI-VERSION-Linux-x64.tar.gz
StarsCode-CLI-VERSION-Windows-ARM64.zip
StarsCode-CLI-VERSION-Windows-x64.zip
StarsCode-CLI-VERSION-macOS-AppleSilicon.tar.gz
StarsCode-CLI-VERSION-macOS-Intel.tar.gz
StarsCode-Desktop-VERSION-Windows-x64-Setup.exe
checksums.txt
~~~

Starting with v2.5.2, the GitHub Release **Assets** list shows the six terminal archives with `StarsCode-TUI-` labels. For example, `StarsCode-TUI-2.5.2-Windows-x64.zip` downloads as `StarsCode-CLI-2.5.2-Windows-x64.zip`. Use the actual `StarsCode-CLI-` filenames above in download URLs and when checking `checksums.txt`. Installers, package managers and desktop updates continue to use those names.

[GoReleaser](../.goreleaser.yaml) builds `cmd/starscode` with `CGO_ENABLED=0`. Each Go archive contains `starscode` (or `starscode.exe`), both READMEs, LICENSE, the config example and schema, and user installers. The separate [NSIS installer](../packaging/windows/desktop.nsi) includes the paired x64 desktop and Go executables, LICENSE and setup components. It leaves `PATH` and user data intact. Only an eligible stable installation can use the signed desktop update path. Local candidates and prereleases use manual installation. [Installation and WebView2 requirements](wiki/installation.md#windows-桌面安装包)

For `latest`, the standalone CLI installers use the exact `vX.Y.Z` tag of a published, stable release. Only an explicit version (`-Version` or `STARSCODE_VERSION`) may omit the leading `v` or select a prerelease. The [PowerShell installer](../packaging/scripts/install.ps1) creates missing configuration templates as UTF-8 without a BOM and never imports values from the `env` file into the calling process. The [Unix installer](../packaging/scripts/install-user.sh) uses `0750` only when creating the configuration directory, preserves existing permissions and atomically replaces the executable using a temporary file in the destination directory.

Use the current installer scripts to download v2.3.0 or later. Older scripts only recognize the previous names. After resolving the tag, both scripts select the previous naming scheme only for `v2.0.0`, `v2.1.0` and `v2.2.1`. They require a single matching checksum entry with the exact filename and stop on failure without trying another name.

One `checksums.txt` lists exactly seven SHA-256 digests in byte order by filename, matching the first seven entries above. Only `release.extra_files` includes the detached signature. Before creating the release, GoReleaser's header template compares the generated list with the hashes of all six nonempty archives followed by the Windows installer digest. It also checks the stable signature file against the verified copy's digest. A mismatch stops publication.

The workflow uses its automatic GITHUB_TOKEN with contents write permission for this repository's Release. Local Git push access is separate; a credential used to push workflow changes must also allow those changes.

Homebrew Cask and Scoop updates are optional and cover only the standalone Go executable. To enable them, configure the repository's Actions secret PACKAGE_GITHUB_TOKEN with Contents write access to both yyZe0122/homebrew-tap and yyZe0122/scoop-bucket. Without that secret, GoReleaser skips those two uploads and still publishes the GitHub Release assets. It never reuses the repository-scoped GITHUB_TOKEN for other repositories. Tags with a prerelease suffix also skip package updates.

To configure automatic package updates:

1. Create a [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new) owned by yyZe0122, with an expiration date and access to only homebrew-tap and scoop-bucket.
2. Grant repository Contents: Read and write; keep the automatically required Metadata read access. No additional account or workflow permissions are needed for these manifest updates.
3. In StarsCode, open Settings → Secrets and variables → Actions → New repository secret. Use PACKAGE_GITHUB_TOKEN as the name and the token as its value.
4. Renew the token and update that secret before it expires. The existing Release workflow supplies it to GoReleaser; do not put its value in Git, release notes or chat.

The package files are Casks/starscode.rb in homebrew-tap and starscode.json in scoop-bucket. After a stable release, verify their version, asset URLs and hashes against that release's checksums.txt before announcing package-manager availability. Adding the secret alone does not update an already published package; do not rerun a completed release just to change package metadata.

Plain `vX.Y.Z` tags publish as stable GitHub releases. Tags with a suffix such as `-rc.1` publish as prereleases. The script supplies the committed notes as the release body. It downloads and compares `checksums.txt` and any required `.sig` byte for byte. The [readback check](../cmd/desktop-sign/readback.go) reads the actual GitHub REST response, checks the tag, publication state and normalized body, and re-verifies the stable signature against that body. It requires exactly nine stable or eight prerelease assets with unique names and IDs, uploaded state, matching positive sizes and matching SHA-256 digests. It also reconstructs the seven-entry manifest.

After readback, `--ci-publish` uses `gh api` and `jq` on Ubuntu to update only the `label` field of this tag's six terminal archives. It skips correct labels and stops if another asset already uses a requested label. After any changes, it reads the release again and verifies the assets and all six labels.

## Desktop signature format

The Windows installer has **no Authenticode signature**. Desktop updates use a detached 384-byte binary RSA-PSS signature with SHA-256, MGF1-SHA256, 32 bytes of salt and exponent 65537. Hash the following nine fields as UTF-8 without a BOM, separated by LF with exactly one final LF. Keep the platform field `windows-amd64` even though the filename uses `Windows-x64`. Use the full strict stable tag, exact installer basename, decimal byte length and lowercase hex digests. Normalize the **entire** release body by replacing CRLF with LF, then removing trailing LF bytes only. Preserve all spaces and internal blank lines.

~~~text
StarsCode/desktop-update/v1
yyZe0122/StarsCode
stable
windows-amd64
vX.Y.Z
StarsCode-Desktop-X.Y.Z-Windows-x64-Setup.exe
<installer byte length>
<installer SHA-256>
<normalized release body SHA-256>
~~~

To verify a downloaded package offline, place the binary `.sig` beside its installer, obtain the trusted public value independently and set `STARSCODE_UPDATE_PUBLIC_KEY`. Run `GOPROXY=off go run ./cmd/desktop-sign verify vX.Y.Z /path/to/StarsCode-Desktop-X.Y.Z-Windows-x64-Setup.exe docs/history/changelog/vX.Y.Z.md` in a trusted checkout. The [public test vector](../cmd/desktop-sign/testdata/desktop-update-v1.json) contains only the Base64 test modulus, literal UTF-8 message and Base64 signature. Decode the two binary fields and hash the message exactly as stored. The fixture is for offline interoperability tests only.

## Failure and retry

- A failed atomic push leaves the remote main and tag unchanged by that push. A new local tag may remain; after fixing access or branch divergence, retry only if it still points at the reviewed HEAD.
- Once a remote tag exists, the script refuses to push it again. Open [Release workflow runs](https://github.com/yyZe0122/StarsCode/actions/workflows/release.yml) and check where the job failed. If uploads have not started, rerun the failed job for that tag. Re-pushing an unchanged tag does not start another run.
- Workflow retries use the code and notes at the original tag. Code changes need a new version. No force-tag or tag-deletion option is provided.
- **A failed readback cannot retract a published release.** Release and package uploads are separate operations. Inspect the job, public release, assets and any package updates before retrying. A failed run can leave partial or already public results. GitHub release immutability or other repository policies may prevent replacing published assets.
- If labeling fails after upload, inspect the existing release and correct only the affected archive labels. Recheck all six labels against the download names. Do not republish the release to fix labels.

Keep personal plans, unpublished notes, temporary files and backups under .cache/. Existing local helpers there are not the supported publishing entry point. Never commit tokens or real configs. Root env, agent.json, .starscode/, .yunmengze/, sessions/ and legacy database files are ignored. Keep sanitized config examples under configs/.
