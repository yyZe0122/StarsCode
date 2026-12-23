#!/usr/bin/env bash
# The publishing entry point. Local runs push a tag; Actions builds and uploads.
set -euo pipefail

# A non-login Git Bash started by PowerShell may omit its own Unix tools.
case "$OSTYPE" in
  msys*|cygwin*) export PATH="/usr/bin:/bin:$PATH" ;;
esac

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
REPOSITORY="yyZe0122/StarsCode"
REMOTE="origin"
BRANCH="main"
TAG=""
MODE="release"
default_parallelism=1
if [[ "${CI:-}" == true || "${CI:-}" == 1 || "${GITHUB_ACTIONS:-}" == true ]]; then
  default_parallelism=2
fi
PARALLELISM="${GORELEASER_PARALLELISM:-$default_parallelism}"

log() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
require() { command -v "$1" >/dev/null 2>&1 || die "$1 is required."; }

usage() {
  cat <<'EOF'
One-command release through GitHub Actions. No root or local upload token needed.

  bash scripts/publish-release.sh vX.Y.Z
  bash scripts/publish-release.sh vX.Y.Z --dry-run
  bash scripts/publish-release.sh vX.Y.Z --check
  bash scripts/publish-release.sh --snapshot-only

Options (mutually exclusive):
  --dry-run        Show the plan and local blockers; no network or writes.
  --check          Validate the committed release notes and repository only.
  --snapshot-only  Build local archives in dist/; no tag, push or upload.
  --ci-publish     Internal: build/upload from the Release tag workflow only.
  -h, --help       Show help.

Normal release needs a clean main, committed versioned notes, and Git push access.
It creates an annotated tag and atomically pushes main + tag to origin.
It never commits files, changes Git identity, replaces tags, or runs local tests.
Snapshot mode needs Go 1.26+ and GoReleaser v2; normal release needs only Git.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --dry-run|--check|--snapshot-only|--ci-publish)
      [[ "$MODE" == release ]] || die "choose only one mode"
      MODE="${1#--}"
      ;;
    -*) die "unknown option: $1 (see --help)" ;;
    *)
      [[ -z "$TAG" ]] || die "unexpected argument: $1"
      TAG="$1"
      ;;
  esac
  shift
done

cd -- "$ROOT"
require git
git rev-parse --is-inside-work-tree >/dev/null
[[ "$PARALLELISM" =~ ^[1-9][0-9]*$ ]] || die "GORELEASER_PARALLELISM must be positive."

if [[ "$MODE" == snapshot-only ]]; then
  [[ -z "$TAG" ]] || die "snapshot uses the current checkout; omit the version."
  if ! command -v go >/dev/null 2>&1 && [[ -d "$ROOT/.cache/toolchain/go/bin" ]]; then
    export PATH="$ROOT/.cache/toolchain/go/bin:$PATH"
  fi
  require go
  require goreleaser
  export CGO_ENABLED=0
  export PACKAGE_GITHUB_TOKEN="${PACKAGE_GITHUB_TOKEN:-}"
  goreleaser check
  goreleaser release --snapshot --clean --parallelism "$PARALLELISM"
  log "Snapshot archives are in dist/; nothing was published."
  exit 0
fi

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] \
  || die "version must be vX.Y.Z or vX.Y.Z-rc.1"
NOTES="docs/history/changelog/${TAG}.md"
UNRELEASED="docs/history/changelog/unreleased.md"
version="${TAG#v}"
desktop_name="StarsCode-Desktop-${version}-Windows-x64-Setup.exe"
# Byte order in checksums.txt: six CLI archives, then the desktop installer.
archives=(
  "StarsCode-CLI-${version}-Linux-"{ARM64,x64}.tar.gz
  "StarsCode-CLI-${version}-Windows-"{ARM64,x64}.zip
  "StarsCode-CLI-${version}-macOS-"{AppleSilicon,Intel}.tar.gz
)
release_assets=("${archives[@]}" "$desktop_name" checksums.txt)
if [[ "$TAG" != *-* ]]; then
  release_assets+=("$desktop_name.sig")
fi
HEAD_COMMIT="$(git rev-parse HEAD)"
CI_TAG=0
if [[ "${GITHUB_ACTIONS:-}" == true && "${GITHUB_REF_TYPE:-}" == tag && "${GITHUB_REF_NAME:-}" == "$TAG" ]]; then
  CI_TAG=1
fi
if [[ "$MODE" == ci-publish && "$CI_TAG" -ne 1 ]]; then
  die "--ci-publish is reserved for the Release tag workflow."
fi

# Collect all local blockers so a dry run is useful before notes are ready.
BLOCKED=0
block() { printf 'blocked: %s\n' "$*" >&2; BLOCKED=1; }
branch="$(git symbolic-ref --quiet --short HEAD || true)"
if [[ "$CI_TAG" -ne 1 && "$branch" != "$BRANCH" ]]; then
  block "release from main (current branch: ${branch:-detached HEAD})."
fi
if ! status="$(git --no-optional-locks status --porcelain --untracked-files=all)"; then
  block "git status failed. Cannot verify the working tree."
elif [[ -n "$status" ]]; then
  block "working tree is not clean; review and commit changes by feature first."
fi
ignored="$(git ls-files --cached --ignored --exclude-standard)"
if [[ -n "$ignored" ]]; then
  printf '%s\n' "$ignored" >&2
  block "tracked files match .gitignore; remove local data from Git before release."
fi
if [[ ! -f "$NOTES" ]]; then
  block "missing $NOTES."
else
  [[ "$(wc -c < "$NOTES")" -ge 400 ]] || block "$NOTES needs at least 400 bytes of meaningful notes."
  # Accept CRLF worktrees; the committed release file is normalized to LF.
  notes_text="$(tr -d '\r' < "$NOTES")"
  if [[ "$TAG" == *-* ]]; then
    grep -Fxq "# StarsCode $TAG" <<< "$notes_text" || block "notes title must be '# StarsCode $TAG'."
  else
    [[ "${notes_text%%$'\n'*}" == "# StarsCode $TAG" ]] || block "stable notes must start with '# StarsCode $TAG'."
  fi
  grep -Fxq "## Highlights" <<< "$notes_text" || block "notes need a '## Highlights' section."
  grep -Fxq "## Assets" <<< "$notes_text" || block "notes need an '## Assets' section."
  git cat-file -e "$HEAD_COMMIT:$NOTES" 2>/dev/null || block "$NOTES must be committed."
  # Detect current and legacy names case-insensitively, then require exact spelling.
  # Keep the full URL and any extra suffix, stopping at Markdown delimiters.
  asset_start='(starscode-(cli|desktop)-|starscode(-desktop)?_v?[[:digit:]]|checksums\.[[:alnum:]])'
  token_char="[^][:space:]()<>|\"'\`]"
  download_pattern="(^|[^[:alnum:]_.-])($token_char*/)?(releases/download/|$asset_start)$token_char*"
  downloads="$(
    { grep -Eio "$download_pattern" <<< "$notes_text" || [[ $? == 1 ]]; } |
      sed -E 's/^[^[:alnum:]_.-]//; s/[.,:;!?。，、：；！？]+$//' | LC_ALL=C sort -u
  )"
  while IFS= read -r download; do
    [[ -n "$download" ]] || continue
    file="${download##*/}"
    if [[ " ${release_assets[*]} " != *" $file "* ||
          ( "$download" != "$file" && "$download" != "releases/download/$TAG/$file" &&
            "$download" != "https://github.com/$REPOSITORY/releases/download/$TAG/$file" ) ]]; then
      block "$NOTES contains a download that does not match $TAG: $download"
    fi
  done <<< "$downloads"
fi
if [[ ! -f "$UNRELEASED" ]] || ! git cat-file -e "$HEAD_COMMIT:$UNRELEASED" 2>/dev/null; then
  block "$UNRELEASED must be committed."
elif [[ "$(sed -e 's/[[:space:]]*$//' -e '/^$/d' "$UNRELEASED")" != $'# Unreleased\n## Highlights' ]]; then
  block "reset $UNRELEASED to '# Unreleased' and an empty '## Highlights' section."
fi
if git log -1 --format=%B "$HEAD_COMMIT" | grep -Eiq '\[(skip ci|ci skip|no ci|skip actions|actions skip)\]|skip-checks:[[:space:]]*true'; then
  block "HEAD has a CI skip marker; its tag would not trigger the Release workflow."
fi
local_tag="$(git rev-parse --verify --quiet "refs/tags/$TAG" || true)"
if [[ -n "$local_tag" ]]; then
  if [[ "$(git cat-file -t "$local_tag")" != tag ]]; then
    block "$TAG must be an annotated tag."
  elif [[ "$(git rev-parse --verify "$local_tag^{commit}")" != "$HEAD_COMMIT" ]]; then
    block "local $TAG points at a different commit. Use a new version."
  fi
elif [[ "$CI_TAG" -eq 1 ]]; then
  block "the workflow checkout must contain $TAG."
fi
if [[ "$CI_TAG" -eq 1 ]]; then
  if ! git show-ref --verify --quiet "refs/remotes/$REMOTE/$BRANCH"; then
    block "missing $REMOTE/$BRANCH. Check out the full branch and tag history."
  elif ! git merge-base --is-ancestor "$HEAD_COMMIT" "refs/remotes/$REMOTE/$BRANCH"; then
    block "$TAG must point to a commit in the history of $REMOTE/$BRANCH."
  fi
fi
remote_url="$(git remote get-url --push --all "$REMOTE")"
case "$remote_url" in
  "https://github.com/$REPOSITORY"|"https://github.com/$REPOSITORY.git"|"git@github.com:$REPOSITORY.git"|"ssh://git@github.com/$REPOSITORY.git") ;;
  *) block "origin push URL must point to $REPOSITORY on github.com." ;;
esac

if [[ "$MODE" == dry-run ]]; then
  log "Repository: $ROOT"
  log "Version: $TAG; commit: $HEAD_COMMIT; notes: $NOTES"
  log "Plan: validate -> annotated tag -> atomic push of main + tag -> Release workflow."
  log "Actions builds six Go archives, the Windows x64 desktop installer and checksums.txt. Stable tags require a separately approved desktop signature."
  log "No local files, Git state or remote services were changed."
  exit "$BLOCKED"
fi
[[ "$BLOCKED" -eq 0 ]] || die "resolve the blockers above before releasing."
if [[ "$MODE" == check ]]; then
  log "Release inputs are valid for $TAG (local validation only)."
  exit 0
fi

if [[ "$MODE" == ci-publish ]]; then
  require go
  require goreleaser
  require gh
  require jq
  require sha256sum
  require cmp
  [[ -n "${GITHUB_TOKEN:-}" ]] || die "the workflow must supply GITHUB_TOKEN."
  export DESKTOP_INSTALLER=".cache/release-desktop/$desktop_name"
  export DESKTOP_SIGNATURE="" DESKTOP_SIGNATURE_SHA256=""
  expected_files="$DESKTOP_INSTALLER"
  if [[ "$TAG" != *-* ]]; then
    DESKTOP_SIGNATURE="$DESKTOP_INSTALLER.sig"
    expected_files+=$'\n'"$DESKTOP_SIGNATURE"
  fi
  desktop_files="$(find .cache/release-desktop -mindepth 1 -print | LC_ALL=C sort)"
  [[ "$desktop_files" == "$expected_files" && -f "$DESKTOP_INSTALLER" && ! -L "$DESKTOP_INSTALLER" && -s "$DESKTOP_INSTALLER" ]] \
    || die "unexpected or missing desktop release files for $TAG."
  [[ "${DESKTOP_SHA256:-}" =~ ^[0-9a-f]{64}$ ]] || die "missing or invalid Windows installer SHA-256."
  printf '%s  %s\n' "$DESKTOP_SHA256" "$DESKTOP_INSTALLER" | sha256sum --check --strict - \
    || die "Windows installer SHA-256 mismatch."

  git cat-file blob "$HEAD_COMMIT:$NOTES" | cmp - "$NOTES" || die "release notes differ from the tagged commit."
  verifier=".cache/desktop-sign"
  CGO_ENABLED=0 GOPROXY=off GOWORK=off GOTOOLCHAIN=local go build -trimpath -buildvcs=false -o "$verifier" ./cmd/desktop-sign
  if [[ -n "$DESKTOP_SIGNATURE" ]]; then
    "$verifier" verify "$TAG" "$DESKTOP_INSTALLER" "$NOTES"
    signature_sum="$(sha256sum "$DESKTOP_SIGNATURE")"
    DESKTOP_SIGNATURE_SHA256="${signature_sum%% *}"
  fi

  export GO_ARCHIVES="${archives[*]}"
  export GH_TOKEN="$GITHUB_TOKEN"
  export CGO_ENABLED=0
  export GORELEASER_CURRENT_TAG="$TAG"
  # An absent cross-repository token skips only Homebrew/Scoop in GoReleaser.
  export PACKAGE_GITHUB_TOKEN="${PACKAGE_GITHUB_TOKEN:-}"
  if [[ -z "$PACKAGE_GITHUB_TOKEN" ]]; then
    log "PACKAGE_GITHUB_TOKEN is unset; publishing GitHub assets only."
  fi
  goreleaser release --clean --parallelism "$PARALLELISM" --release-notes "$NOTES"
  gh release download "$TAG" --repo "$REPOSITORY" --pattern checksums.txt --output - | cmp - dist/checksums.txt \
    || die "published checksums.txt differs from the verified manifest."
  if [[ -n "$DESKTOP_SIGNATURE" ]]; then
    gh release download "$TAG" --repo "$REPOSITORY" --pattern "$desktop_name.sig" --output - | cmp - "$DESKTOP_SIGNATURE" \
      || die "published desktop signature differs from the approved signature."
  fi
  release_api="repos/$REPOSITORY/releases"
  pending_archive_labels() {
    local metadata
    metadata="$(gh api "$release_api/tags/$TAG")" || return 1
    # Verify the tag and every asset before trusting IDs. Download names stay unchanged.
    "$verifier" readback "$TAG" "$DESKTOP_INSTALLER" "$NOTES" <<< "$metadata" || return 1
    jq -r --args '
      .assets as $assets |
      $ARGS.positional[] as $name |
      ($name | sub("^StarsCode-CLI-"; "StarsCode-TUI-")) as $label |
      if any($assets[]; .name != $name and .label == $label) then
        error("another asset already uses \($label)")
      else
        $assets[] | select(.name == $name and .label != $label) | [.id, $label] | @tsv
      end
    ' "${archives[@]}" <<< "$metadata"
  }
  updates="$(pending_archive_labels)" || die "could not verify published assets and labels for $TAG."
  if [[ -n "$updates" ]]; then
    while IFS=$'\t' read -r id label; do
      gh api --silent --method PATCH "$release_api/assets/$id" -f "label=$label" \
        || die "could not set $label. Inspect the published $TAG before retrying."
    done <<< "$updates"
    updates="$(pending_archive_labels)" || die "could not verify $TAG after updating labels."
    [[ -z "$updates" ]] || die "published $TAG still needs these archive labels: $updates"
  fi
  log "Published and verified https://github.com/$REPOSITORY/releases/tag/$TAG"
  exit 0
fi

# An unchanged remote tag push does not start another workflow.
remote_tag="$(git ls-remote --tags "$remote_url" "refs/tags/$TAG")"
[[ -z "$remote_tag" ]] || die "remote $TAG already exists. Re-run its failed Release workflow, or use a new version for code changes."
if [[ -z "$local_tag" ]]; then
  git var GIT_COMMITTER_IDENT >/dev/null
  git tag -a "$TAG" -m "StarsCode $TAG" "$HEAD_COMMIT"
  local_tag="$(git rev-parse --verify "refs/tags/$TAG")"
fi
[[ "$(git rev-parse HEAD)" == "$HEAD_COMMIT" ]] || die "HEAD changed after validation. Review the release again."
git push --atomic "$REMOTE" "$HEAD_COMMIT:refs/heads/$BRANCH" "$local_tag:refs/tags/$TAG"
log "Tag pushed. GitHub Actions will build and upload the release."
log "Progress: https://github.com/$REPOSITORY/actions/workflows/release.yml"
log "Release appears after a successful workflow: https://github.com/$REPOSITORY/releases/tag/$TAG"
