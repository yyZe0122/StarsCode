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
TERMINAL_LOCK="packaging/terminal.sha"
TERMINAL_DIR=".cache/release-terminal"
TAG=""
MODE="release"
PARALLELISM="${GORELEASER_PARALLELISM:-1}"

log() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
require() { command -v "$1" >/dev/null 2>&1 || die "$1 is required."; }
BLOCKED=0
block() { printf 'blocked: %s\n' "$*" >&2; BLOCKED=1; }

# Branch tips prove membership only. All source and metadata come from the
# exact commit recorded by the desktop release, including during retries.
read_terminal_lock() {
  local ref="refs/heads/terminal" path
  TERMINAL_COMMIT="$(git show "HEAD:$TERMINAL_LOCK" 2>/dev/null || true)"
  if [[ ! "$TERMINAL_COMMIT" =~ ^[0-9a-f]{40}$ ]] ||
     ! git show "HEAD:$TERMINAL_LOCK" | cmp -s - <(printf '%s\n' "$TERMINAL_COMMIT"); then
    block "$TERMINAL_LOCK must contain one committed full terminal SHA followed by LF."
    return
  fi
  if [[ "$(git cat-file -t "$TERMINAL_COMMIT" 2>/dev/null)" != commit ]]; then
    block "locked terminal commit $TERMINAL_COMMIT is unavailable."
    return
  fi
  if [[ "${GITHUB_ACTIONS:-}" == true ]] || ! git show-ref --verify --quiet "$ref"; then
    ref="refs/remotes/origin/terminal"
  fi
  git merge-base --is-ancestor "$TERMINAL_COMMIT" "$ref" 2>/dev/null ||
    block "fetch terminal history and verify $TERMINAL_COMMIT belongs to $ref."
  for path in go.mod go.sum cmd/starscode/main.go README.md README.zh.md LICENSE \
      configs/agent.json.example configs/agent.schema.json \
      packaging/scripts/{install-user.sh,uninstall.sh,install.ps1}; do
    [[ "$(git ls-tree "$TERMINAL_COMMIT" -- "$path")" == 100???' blob '* ]] ||
      block "missing regular file in locked terminal commit: $path."
  done
}

use_terminal_checkout() {
  [[ -e "$TERMINAL_DIR/.git" && ! -L "$TERMINAL_DIR" &&
     "$(git -C "$TERMINAL_DIR" rev-parse --verify HEAD)" == "$TERMINAL_COMMIT" ]] ||
    die "expected a separate checkout of $TERMINAL_COMMIT in $TERMINAL_DIR."
  local changes ignored
  changes="$(git -C "$TERMINAL_DIR" --no-optional-locks status --porcelain --untracked-files=all --ignored)"
  ignored="$(git -C "$TERMINAL_DIR" ls-files --cached --ignored --exclude-standard)"
  [[ -z "$changes" && -z "$ignored" ]] || die "terminal checkout contains modified, untracked or ignored files."
  TERMINAL_TIMESTAMP="$(git show -s --format=%ct "$TERMINAL_COMMIT")"
  TERMINAL_DATE="$(TZ=UTC git show -s --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ "$TERMINAL_COMMIT")"
  export TERMINAL_COMMIT TERMINAL_TIMESTAMP TERMINAL_DATE
  export GOWORK=off CGO_ENABLED=0
  log "Building terminal sources from $TERMINAL_COMMIT."
}

usage() {
  cat <<'EOF'
One-command release through GitHub Actions. No root or local upload token needed.

  bash scripts/publish-release.sh vX.Y.Z
  bash scripts/publish-release.sh vX.Y.Z --dry-run
  bash scripts/publish-release.sh vX.Y.Z --check
  bash scripts/publish-release.sh --snapshot-only

Options (mutually exclusive):
  --dry-run        Show the plan and local blockers; no network or writes.
  --check          Validate the repository, committed notes and terminal lock.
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
  [[ -z "$TAG" ]] || die "snapshot uses the committed terminal lock; omit the version."
  if ! command -v go >/dev/null 2>&1 && [[ -d "$ROOT/.cache/toolchain/go/bin" ]]; then
    export PATH="$ROOT/.cache/toolchain/go/bin:$PATH"
  fi
  require go
  require goreleaser
  read_terminal_lock
  [[ "$BLOCKED" -eq 0 ]] || die "invalid terminal lock."
  [[ ! -e "$TERMINAL_DIR" && ! -L "$TERMINAL_DIR" ]] || die "$TERMINAL_DIR is already in use."
  git worktree add --detach "$TERMINAL_DIR" "$TERMINAL_COMMIT"
  trap 'git worktree remove "$TERMINAL_DIR"' EXIT
  use_terminal_checkout
  export PACKAGE_GITHUB_TOKEN="${PACKAGE_GITHUB_TOKEN:-}"
  goreleaser check
  goreleaser release --snapshot --clean --parallelism "$PARALLELISM"
  log "Snapshot archives are in dist/; nothing was published."
  exit 0
fi

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] \
  || die "version must be vX.Y.Z or vX.Y.Z-rc.1"
NOTES="docs/history/changelog/${TAG}.md"
HEAD_COMMIT="$(git rev-parse HEAD)"
CI_TAG=0
if [[ "${GITHUB_ACTIONS:-}" == true && "${GITHUB_REF_TYPE:-}" == tag && "${GITHUB_REF_NAME:-}" == "$TAG" ]]; then
  CI_TAG=1
fi
if [[ "$MODE" == ci-publish && "$CI_TAG" -ne 1 ]]; then
  die "--ci-publish is reserved for the Release tag workflow."
fi

# Collect all local blockers so a dry run is useful before notes are ready.
read_terminal_lock
branch="$(git symbolic-ref --quiet --short HEAD || true)"
if [[ "$CI_TAG" -ne 1 && "$branch" != "$BRANCH" ]]; then
  block "release from main (current branch: ${branch:-detached HEAD})."
fi
if [[ -n "$(git --no-optional-locks status --porcelain --untracked-files=all)" ]]; then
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
  grep -Fxq "# StarsCode $TAG" <<< "$notes_text" || block "notes title must be '# StarsCode $TAG'."
  grep -Fxq "## Highlights" <<< "$notes_text" || block "notes need a '## Highlights' section."
  grep -Fxq "## Assets" <<< "$notes_text" || block "notes need an '## Assets' section."
  git cat-file -e "HEAD:$NOTES" 2>/dev/null || block "$NOTES must be committed."
fi
if git log -1 --format=%B | grep -Eiq '\[(skip ci|ci skip|no ci|skip actions|actions skip)\]|skip-checks:[[:space:]]*true'; then
  block "HEAD has a CI skip marker; its tag would not trigger the Release workflow."
fi
local_tag="$(git rev-parse --verify --quiet "refs/tags/${TAG}^{commit}" || true)"
if [[ -n "$local_tag" && "$local_tag" != "$HEAD_COMMIT" ]]; then
  block "local $TAG points at a different commit; use a new version."
fi
if [[ "$CI_TAG" -eq 1 && "$local_tag" != "$HEAD_COMMIT" ]]; then
  block "the workflow checkout must match $TAG."
fi
if [[ "$CI_TAG" -eq 1 && "${GITHUB_REPOSITORY:-}" != "$REPOSITORY" ]]; then
  block "the workflow must run in $REPOSITORY."
fi
remote_url="$(git remote get-url --push --all "$REMOTE")"
case "$remote_url" in
  "https://github.com/$REPOSITORY"|"https://github.com/$REPOSITORY.git"|"git@github.com:$REPOSITORY.git"|"ssh://git@github.com/$REPOSITORY.git") ;;
  *) block "origin push URL must point to $REPOSITORY on github.com." ;;
esac

if [[ "$MODE" == dry-run ]]; then
  log "Repository: $ROOT"
  log "Version: $TAG; desktop: $HEAD_COMMIT; terminal: $TERMINAL_COMMIT; notes: $NOTES"
  log "Plan: validate -> annotated tag -> atomic push of main + tag -> Release workflow."
  log "Actions builds six Go archives, the Windows x64 desktop installer and checksums.txt, then verifies the release body and assets."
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
  require sha256sum
  require cmp
  [[ -n "${GITHUB_TOKEN:-}" ]] || die "the workflow must supply GITHUB_TOKEN."
  [[ "${DESKTOP_COMMIT:-}" == "$HEAD_COMMIT" ]] || die "Windows job commit differs from $TAG."
  use_terminal_checkout
  version="${TAG#v}"
  export DESKTOP_INSTALLER=".cache/release-desktop/starscode-desktop_${version}_windows_amd64_unsigned.exe"
  desktop_files="$(find .cache/release-desktop -mindepth 1 -print)"
  [[ "$desktop_files" == "$DESKTOP_INSTALLER" && -f "$DESKTOP_INSTALLER" && ! -L "$DESKTOP_INSTALLER" && -s "$DESKTOP_INSTALLER" ]] \
    || die "expected only a nonempty $DESKTOP_INSTALLER from the Windows job."
  [[ "${DESKTOP_SHA256:-}" =~ ^[0-9a-f]{64}$ ]] || die "missing or invalid Windows installer SHA-256."
  printf '%s  %s\n' "$DESKTOP_SHA256" "$DESKTOP_INSTALLER" | sha256sum --check --strict - \
    || die "Windows installer SHA-256 mismatch."

  # GoReleaser sorts checksums by filename, with starscode-desktop before starscode_.
  archives=(
    "starscode_${version}"_{darwin,linux}_{amd64,arm64}.tar.gz
    "starscode_${version}"_windows_{amd64,arm64}.zip
  )
  export GO_ARCHIVES="${archives[*]}"
  export GH_TOKEN="$GITHUB_TOKEN"
  export GORELEASER_CURRENT_TAG="$TAG"
  # An absent cross-repository token skips only Homebrew/Scoop in GoReleaser.
  export PACKAGE_GITHUB_TOKEN="${PACKAGE_GITHUB_TOKEN:-}"
  if [[ -z "$PACKAGE_GITHUB_TOKEN" ]]; then
    log "PACKAGE_GITHUB_TOKEN is unset; publishing GitHub assets only."
  fi
  goreleaser release --clean --parallelism "$PARALLELISM" --release-notes "$NOTES"
  body="$(gh release view "$TAG" --repo "$REPOSITORY" --json body --jq .body)"
  expected="$(cat "$NOTES")"
  [[ "$body" == "$expected" ]] || die "published release body differs from $NOTES."
  gh release download "$TAG" --repo "$REPOSITORY" --pattern checksums.txt --output - | cmp - dist/checksums.txt \
    || die "published checksums.txt differs from the verified manifest."
  assets="$(gh release view "$TAG" --repo "$REPOSITORY" --json isDraft,assets --jq '
    select(.isDraft == false and (.assets | length) == 8) |
    .assets | sort_by(.name)[] | select(.state == "uploaded" and .size > 0) |
    "\(.digest)  \(.name)"')"
  expected="$(cd dist && (sha256sum checksums.txt && cat checksums.txt) | sed 's/^/sha256:/')"
  [[ "$assets" == "$expected" ]] || die "expected eight nonempty published assets with matching names and SHA-256 digests."
  log "Published and verified https://github.com/$REPOSITORY/releases/tag/$TAG"
  exit 0
fi

# An unchanged remote tag push does not start another workflow.
remote_terminal="$(git ls-remote --refs "$remote_url" refs/heads/terminal)"
[[ "$remote_terminal" =~ ^([0-9a-f]{40})[[:space:]]refs/heads/terminal$ ]] ||
  die "publish the reviewed terminal branch separately before releasing."
git merge-base --is-ancestor "$TERMINAL_COMMIT" "${BASH_REMATCH[1]}" ||
  die "fetch origin/terminal and ensure it contains $TERMINAL_COMMIT before releasing."
remote_tag="$(git ls-remote --tags "$remote_url" "refs/tags/$TAG")"
[[ -z "$remote_tag" ]] || die "remote $TAG already exists. Re-run its failed Release workflow, or use a new version for code changes."
if [[ -z "$local_tag" ]]; then
  git var GIT_COMMITTER_IDENT >/dev/null
  git tag -a "$TAG" -m "StarsCode $TAG"
fi
git push --atomic "$REMOTE" "HEAD:refs/heads/$BRANCH" "refs/tags/$TAG:refs/tags/$TAG"
log "Tag pushed. GitHub Actions will build and upload the release."
log "Progress: https://github.com/$REPOSITORY/actions/workflows/release.yml"
log "Release appears after a successful workflow: https://github.com/$REPOSITORY/releases/tag/$TAG"
