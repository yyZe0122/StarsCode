#!/bin/sh
# User install: binaries → ~/.local/bin (or STARSCODE_INSTALL_DIR),
# PATH in shell rc, ConfigDir template + optional env file.
# apiKey may use {env:}, {file:}, or a literal string in JSON — none is forced.
set -eu

REPOSITORY=${STARSCODE_REPOSITORY:-yyZe0122/StarsCode}
VERSION=${STARSCODE_VERSION:-latest}
INSTALL_DIR=${STARSCODE_INSTALL_DIR:-"${HOME}/.local/bin"}
# Flat home root (same as starscode). STARSCODE_HOME overrides whole root.
if [ -n "${STARSCODE_HOME:-}" ]; then
  CONFIG_DIR=${STARSCODE_CONFIG_DIR:-"${STARSCODE_HOME}"}
else
  CONFIG_DIR=${STARSCODE_CONFIG_DIR:-"${HOME}/.starscode"}
fi

case "$(uname -s)" in
  Linux) OS=linux ;;
  Darwin) OS=darwin ;;
  *)
    echo "Unsupported operating system: $(uname -s)" >&2
    exit 1
    ;;
esac

case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *)
    echo "Unsupported architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

fetch() {
  url=$1
  output=$2
  if command -v curl >/dev/null 2>&1; then
    curl --fail --location --silent --show-error "$url" --output "$output"
  elif command -v wget >/dev/null 2>&1; then
    wget -q "$url" -O "$output"
  else
    echo "curl or wget is required." >&2
    exit 1
  fi
}

stable_tag() {
  # Only read direct fields of the /latest object or each release in the list.
  LC_ALL=C awk '
    {
      n = length($0)
      for (i = 1; i <= n; i++) {
        c = substr($0, i, 1)
        if (c == "\"") {
          # Consume a whole JSON string, including escaped quotes and delimiters.
          start = i
          while (++i <= n) {
            c = substr($0, i, 1)
            if (c == "\\") i++
            else if (c == "\"") break
          }
          c = substr($0, start, i - start + 1)
        }
        if (c == "{" || c == "[") {
          if (!depth) release_depth = (c == "[" ? 2 : 1)
          depth++
          if (depth == release_depth && c == "{") tag = draft = prerelease = key = token = ""
          continue
        }
        if (depth == release_depth) {
          if (c == ":") {
            key = substr(token, 2, length(token) - 2)
            token = ""
          } else if (c == "," || c == "}") {
            if (key == "tag_name" && token ~ /^".*"$/) tag = substr(token, 2, length(token) - 2)
            else if (key == "draft") draft = token
            else if (key == "prerelease") prerelease = token
            if (c == "}" && draft == "false" && prerelease == "false" && tag ~ /^v[0-9]+\.[0-9]+\.[0-9]+$/) {
              print tag
              exit
            }
            key = token = ""
          } else if (c !~ /^[[:space:]]$/) token = token c
        }
        if (c == "}" || c == "]") depth--
      }
    }'
}

resolve_tag() {
  if [ "$VERSION" != "latest" ]; then
    printf 'v%s\n' "${VERSION#v}"
    return
  fi
  fetch_body() {
    url=$1
    if command -v curl >/dev/null 2>&1; then
      curl --fail --location --silent --show-error "$url" 2>/dev/null || true
    elif command -v wget >/dev/null 2>&1; then
      wget -q -O - "$url" 2>/dev/null || true
    fi
  }
  body=$(fetch_body "https://api.github.com/repos/${REPOSITORY}/releases/latest")
  tag=$(printf '%s' "$body" | stable_tag)
  if [ -z "$tag" ]; then
    body=$(fetch_body "https://api.github.com/repos/${REPOSITORY}/releases?per_page=20")
    tag=$(printf '%s' "$body" | stable_tag)
  fi
  if [ -z "$tag" ]; then
    echo "Could not resolve a stable release tag for ${REPOSITORY}." >&2
    echo "Set STARSCODE_VERSION=vX.Y.Z (required for Pre-release-only repos)." >&2
    exit 1
  fi
  echo "$tag"
}

append_path_rc() {
  install_dir=$1
  marker="# StarsCode PATH"
  shell_name=$(basename "${SHELL:-}")
  case "$shell_name" in
    zsh) rc="${HOME}/.zshrc" ;;
    bash) rc="${HOME}/.bashrc" ;;
    *) rc="${HOME}/.profile" ;;
  esac
  mkdir -p "$(dirname "$rc")"
  if [ ! -f "$rc" ]; then
    touch "$rc"
  fi
  if ! grep -qF "$marker" "$rc" 2>/dev/null; then
    {
      echo ""
      echo "$marker"
      echo "export PATH=\"${install_dir}:\$PATH\""
    } >>"$rc"
    echo "  PATH: appended to $rc"
  fi
}

seed_config() {
  example_src=$1
  if [ ! -d "$CONFIG_DIR" ]; then
    mkdir -p -m 0750 "$CONFIG_DIR"
  fi
  if [ ! -f "${CONFIG_DIR}/agent.json" ] && [ ! -f "${CONFIG_DIR}/agent.local.json" ]; then
    if [ -f "$example_src" ]; then
      # Drop $schema relative path that is wrong outside the repo.
      if command -v sed >/dev/null 2>&1; then
        sed '/"\$schema"/d' "$example_src" >"${CONFIG_DIR}/agent.json"
      else
        cp "$example_src" "${CONFIG_DIR}/agent.json"
      fi
    else
      cat >"${CONFIG_DIR}/agent.json" <<'EOF'
{
  "model": "deepseek1/deepseek-chat",
  "provider": {
    "deepseek1": {
      "type": "openai-compatible",
      "options": {
        "baseURL": "https://api.deepseek.com/v1",
        "apiKey": "{env:DEEPSEEK1_API_KEY}"
      },
      "models": {
        "deepseek-chat": {
          "name": "DeepSeek Chat"
        }
      }
    }
  }
}
EOF
    fi
    chmod 0600 "${CONFIG_DIR}/agent.json"
    echo "  config: created ${CONFIG_DIR}/agent.json"
  else
    echo "  config: kept existing file under ${CONFIG_DIR}"
  fi
  if [ ! -f "${CONFIG_DIR}/env" ]; then
    cat >"${CONFIG_DIR}/env" <<'EOF'
# Optional KEY=value (loaded by starscode; does not override existing process env).
# Pair with apiKey "{env:DEEPSEEK1_API_KEY}" / "{env:DEEPSEEK2_API_KEY}" in agent.json, or literal / {file:…}.
# chmod 600 recommended. Do not commit secrets.
#
DEEPSEEK1_API_KEY=
DEEPSEEK2_API_KEY=
OPENAI_API_KEY=
ANTHROPIC_API_KEY=
GEMINI_API_KEY=
EOF
    chmod 0600 "${CONFIG_DIR}/env"
    echo "  env: created ${CONFIG_DIR}/env (fill keys as needed)"
  else
    echo "  env: kept existing ${CONFIG_DIR}/env"
  fi
}

TAG=$(resolve_tag)
VER_NUM=${TAG#v}

case "$TAG" in
  v2.0.0|v2.1.0|v2.2.1)
    ASSET="starscode_${VER_NUM}_${OS}_${ARCH}.tar.gz"
    ;;
  *)
    case "$OS/$ARCH" in
      linux/amd64) TARGET=Linux-x64 ;;
      linux/arm64) TARGET=Linux-ARM64 ;;
      darwin/amd64) TARGET=macOS-Intel ;;
      darwin/arm64) TARGET=macOS-AppleSilicon ;;
    esac
    ASSET="StarsCode-CLI-${VER_NUM}-${TARGET}.tar.gz"
    ;;
esac
BASE_URL="https://github.com/${REPOSITORY}/releases/download/${TAG}"

echo "Installing StarsCode ${TAG} (${OS}/${ARCH}) ..."
echo "  binaries → ${INSTALL_DIR}"
echo "  config   → ${CONFIG_DIR}"

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/starscode.XXXXXX" 2>/dev/null || mktemp -d -t starscode)
TMP_BIN=
trap 'rm -rf "$TMP_DIR"; if [ -n "$TMP_BIN" ]; then rm -f "$TMP_BIN"; fi' EXIT
trap 'exit 1' HUP INT TERM

fetch "$BASE_URL/$ASSET" "$TMP_DIR/$ASSET"
fetch "$BASE_URL/checksums.txt" "$TMP_DIR/checksums.txt"

if ! EXPECTED=$(LC_ALL=C awk -v file="$ASSET" '
    length($1) != 64 || $1 !~ /^[0-9a-f]+$/ || $0 != $1 "  " $2 { exit 1 }
    tolower($2) == tolower(file) {
      if ($2 != file || found++) exit 1
      print $1
    }
    END { if (!found) exit 1 }
  ' "$TMP_DIR/checksums.txt"); then
  echo "Invalid checksum list or missing entry for $ASSET." >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL=$(sha256sum "$TMP_DIR/$ASSET" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL=$(shasum -a 256 "$TMP_DIR/$ASSET" | awk '{print $1}')
else
  echo "sha256sum or shasum is required to verify the download." >&2
  exit 1
fi

if [ "$EXPECTED" != "$ACTUAL" ]; then
  echo "Checksum verification failed for $ASSET." >&2
  exit 1
fi

tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR"
mkdir -p "$INSTALL_DIR"
if [ -d "$INSTALL_DIR/starscode" ]; then
  echo "Cannot replace directory $INSTALL_DIR/starscode with the executable." >&2
  exit 1
fi
TMP_BIN=$(mktemp "$INSTALL_DIR/.starscode.XXXXXX")
cp "$TMP_DIR/starscode" "$TMP_BIN"
chmod 0755 "$TMP_BIN"
mv -f "$TMP_BIN" "$INSTALL_DIR/starscode"
TMP_BIN=

EXAMPLE=""
if [ -f "$TMP_DIR/configs/agent.json.example" ]; then
  EXAMPLE="$TMP_DIR/configs/agent.json.example"
fi
seed_config "$EXAMPLE"
append_path_rc "$INSTALL_DIR"

# Current shell session
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) export PATH="${INSTALL_DIR}:$PATH" ;;
esac

echo ""
echo "Installed StarsCode ${TAG}"
echo "  ${INSTALL_DIR}/starscode"
echo ""
echo "API key (pick one; nothing is forced):"
echo "  1) Edit ${CONFIG_DIR}/env  (e.g. DEEPSEEK1_API_KEY=...) — loaded automatically"
echo "  2) Export in the shell:  export DEEPSEEK1_API_KEY=..."
echo "  3) Put a literal apiKey string in ${CONFIG_DIR}/agent.json"
echo "  4) Use {file:relative-or-abs-path} in apiKey"
echo ""
echo "Open a new terminal (or source your shell rc), then:"
echo "  starscode"
echo "  starscode version"
