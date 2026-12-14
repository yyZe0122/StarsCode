# Release process

[scripts/publish-release.sh](../scripts/publish-release.sh) is the publishing entry point. The [PowerShell wrapper](../scripts/publish-release.ps1) delegates to it. The script locates its own checkout, uses the current OS account and never changes Git identity.

The local command validates the committed release, creates an annotated tag if needed and atomically pushes `main` plus that tag. The [Release workflow](../.github/workflows/release.yml) builds the Windows desktop installer and six Go archives from a single tagged commit on `main`. All seven packages use the same Core version and ship in one GitHub Release. The `terminal` branch retains an independent maintenance baseline. Only the Ubuntu job publishes, using the same script and open-source GoReleaser.

## Prepare and publish

1. Review changes and commit by feature. The script does not stage, commit, stash, merge or force-push.
2. Write and commit the chosen version's notes at docs/history/changelog/vX.Y.Z.md. The file must contain at least 400 bytes of meaningful notes and the exact headings shown below. Keep previously released notes unchanged.
3. Move completed entries out of [unreleased.md](history/changelog/unreleased.md), leaving its heading and an empty Highlights section, and include that reset in the notes commit.
4. Run the preview, resolve its blockers, then run the publishing command. Replace vX.Y.Z with the version you chose.

~~~markdown
# StarsCode vX.Y.Z

## Highlights

Describe the user-visible changes and any migration requirements.

## Assets

Six CLI/TUI archives cover Linux, macOS and Windows on amd64 and arm64.
The Windows x64 desktop installer is unsigned and installs for the current user.
Use checksums.txt to verify all seven downloads.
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

The command must run from a clean main checkout whose origin push URL points to yyZe0122/StarsCode. Notes must already be committed. A local tag on another commit, an existing remote tag, tracked ignored files or a CI skip marker in HEAD stops the release. The script does not run local tests. Its success means the tag was pushed; confirm the linked Release workflow finishes successfully before treating the release as published.

Do not put [skip ci], [ci skip], [skip actions], [actions skip], [no ci] or skip-checks: true in the release commit. These markers also suppress the tag-triggered workflow.

## Checks and local snapshots

| Purpose | Linux/macOS | Windows |
| --- | --- | --- |
| Format check and vet; no tests | make lint | ./scripts/dev.ps1 -Action lint |
| Format check, vet and tests, when requested | make check | ./scripts/dev.ps1 -Action check |
| Validate committed release inputs only | bash scripts/publish-release.sh vX.Y.Z --check | ./scripts/publish-release.ps1 vX.Y.Z -Check |
| Build Go-only snapshot archives without publishing | bash scripts/publish-release.sh --snapshot-only | ./scripts/publish-release.ps1 -SnapshotOnly |

Snapshot mode needs Go 1.26+ and GoReleaser v2. It accepts a dirty checkout, does not need versioned notes, and replaces the generated `dist/` directory. Omit the version argument to use the current Git state. `GORELEASER_PARALLELISM` defaults to 1. Snapshot checksums cover only the six Go archives. This mode neither builds nor requires a desktop installer.

To build a local **unsigned Windows x64 candidate**, use a clean checkout with Git, Go 1.26+, Rust MSVC, the Visual Studio C++ build tools and Windows SDK, Node.js and npm. Put NSIS 3.13 (`makensis.exe`) and 7-Zip (`7z.exe`) on the build shell's `PATH`. Run these commands from the repository root in PowerShell.

~~~powershell
npm --prefix desktop/ui ci
.\scripts\package-desktop.ps1
~~~

[Packaging](../scripts/package-desktop.ps1) calls the [paired build](../scripts/build-desktop.ps1) with the npm and Cargo lockfiles, then inspects the NSIS contents with 7-Zip without running the installer. It writes `desktop/src-tauri/target/installer/starscode-desktop_<Version>_windows_amd64_unsigned.exe` and prints its SHA-256. Without `-Tag`, the version is the desktop Cargo version followed by `-candidate.g` and the first 12 hex digits of the commit. For a tagged build, pass an existing tag pointing at `HEAD`. For example, `-Tag v1.2.3-rc.1` keeps the full `1.2.3-rc.1` version. A local build does not install or publish the app.

## Release workflow

Both jobs check the release inputs against the tag. General CI runs on branch pushes and pull requests.

1. **Build on Windows** (`desktop`, `windows-latest`, `contents: read`). The job installs locked frontend dependencies with Node.js 24, selects stable x64 Rust MSVC and verifies the NSIS 3.13 archive digest. It runs `package-desktop.ps1 -Tag` with the workflow tag, checks the exact installer name and nonzero size, and uploads the installer as a workflow artifact. It passes the artifact ID and the installer's SHA-256 to the next job.
2. **Publish on Ubuntu** (`release`, `ubuntu-latest`, `contents: write`). This job depends on `desktop`. It checks Go dependencies, module consistency, formatting, vet, tests, script syntax and the GoReleaser v2.18.3 configuration. It downloads the artifact by ID into `.cache/release-desktop/`, outside the `dist/` directory cleaned by GoReleaser, then calls `publish-release.sh` with the tag and `--ci-publish`. The script requires exactly one nonempty regular installer file with the expected name and Windows job digest. Missing, extra, misnamed or mismatched files stop publication.

## Assets and authentication

The eight expected Release assets are listed below. `VERSION` omits the leading `v` and retains any prerelease suffix.

~~~text
starscode_VERSION_linux_amd64.tar.gz
starscode_VERSION_linux_arm64.tar.gz
starscode_VERSION_darwin_amd64.tar.gz
starscode_VERSION_darwin_arm64.tar.gz
starscode_VERSION_windows_amd64.zip
starscode_VERSION_windows_arm64.zip
starscode-desktop_VERSION_windows_amd64_unsigned.exe
checksums.txt
~~~

[GoReleaser](../.goreleaser.yaml) builds `cmd/starscode` with `CGO_ENABLED=0`. Each Go archive contains `starscode` (or `starscode.exe`), both READMEs, LICENSE, the config example and schema, and user installers. The separate [NSIS installer](../packaging/windows/desktop.nsi) includes the paired x64 desktop and Go executables, LICENSE and setup components. It leaves `PATH` and user data intact. Users upgrade manually with the complete installer. [Installation and WebView2 requirements](wiki/installation.md#windows-桌面安装包)

One `checksums.txt` lists exactly seven SHA-256 digests, one for each Go archive and one for the unsigned installer. Before creating the release, GoReleaser's header template compares the generated list with the Windows digest and the hashes of all six nonempty archives. A mismatch stops publication. Checksums verify file integrity and cannot authenticate the publisher.

The workflow uses its automatic GITHUB_TOKEN with contents write permission for this repository's Release. Local Git push access is separate; a credential used to push workflow changes must also allow those changes.

Homebrew Cask and Scoop updates are optional and cover only the standalone Go executable. To enable them, configure the repository's Actions secret PACKAGE_GITHUB_TOKEN with Contents write access to both yyZe0122/homebrew-tap and yyZe0122/scoop-bucket. Without that secret, GoReleaser skips those two uploads and still publishes the GitHub Release assets. It never reuses the repository-scoped GITHUB_TOKEN for other repositories. Tags with a prerelease suffix also skip package updates.

To configure automatic package updates:

1. Create a [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new) owned by yyZe0122, with an expiration date and access to only homebrew-tap and scoop-bucket.
2. Grant repository Contents: Read and write; keep the automatically required Metadata read access. No additional account or workflow permissions are needed for these manifest updates.
3. In StarsCode, open Settings → Secrets and variables → Actions → New repository secret. Use PACKAGE_GITHUB_TOKEN as the name and the token as its value.
4. Renew the token and update that secret before it expires. The existing Release workflow supplies it to GoReleaser; do not put its value in Git, release notes or chat.

The package files are Casks/starscode.rb in homebrew-tap and starscode.json in scoop-bucket. After a stable release, verify their version, asset URLs and hashes against that release's checksums.txt before announcing package-manager availability. Adding the secret alone does not update an already published package; do not rerun a completed release just to change package metadata.

Plain `vX.Y.Z` tags publish as stable GitHub releases. Tags with a suffix such as `-rc.1` publish as prereleases. The script supplies the committed versioned notes as the release body. After publication it reads the body back, downloads and compares `checksums.txt` byte for byte, and checks that the release is no longer a draft. It requires exactly eight nonempty assets in the uploaded state and verifies their names and GitHub-reported SHA-256 digests, including the digest of `checksums.txt` itself.

## Failure and retry

- A failed atomic push leaves the remote main and tag unchanged by that push. A new local tag may remain; after fixing access or branch divergence, retry only if it still points at the reviewed HEAD.
- Once a remote tag exists, the script refuses to push it again. Open [Release workflow runs](https://github.com/yyZe0122/StarsCode/actions/workflows/release.yml) and rerun the failed job for that tag. Re-pushing an unchanged tag does not start another run.
- Workflow retries use the code and notes at the original tag. Code changes need a new version. No force-tag or tag-deletion option is provided.
- **A failed readback cannot retract a published release.** Release and package uploads are separate operations. Inspect the job, public release, assets and any package updates before retrying. A failed run can leave partial or already public results. GitHub release immutability or other repository policies may prevent replacing published assets.

Keep personal plans, unpublished notes, temporary files and backups under .cache/. Existing local helpers there are not the supported publishing entry point. Never commit tokens or real configs. Root env, agent.json, .starscode/, .yunmengze/, sessions/ and legacy database files are ignored. Keep sanitized config examples under configs/.
