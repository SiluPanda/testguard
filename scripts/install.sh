#!/bin/sh
# Install testguard from GitHub Releases with SHA-256 verification.
# Does not call api.github.com (no 60 req/hr unauthenticated rate limit).
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/SiluPanda/testguard/main/scripts/install.sh | sh
#   VERSION=v0.2.0 INSTALL_DIR=/usr/local/bin sh scripts/install.sh
set -eu

REPO="SiluPanda/testguard"
BIN="testguard"
VERSION="${VERSION:-latest}"

need_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "error: required command '$1' not found" >&2
    exit 1
  fi
}

need_cmd curl
need_cmd tar

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  darwin|linux) ;;
  *)
    echo "error: unsupported OS '$OS' (supported: darwin, linux)" >&2
    exit 1
    ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *)
    echo "error: unsupported architecture '$ARCH' (supported: amd64, arm64)" >&2
    exit 1
    ;;
esac

# Pick a writable directory already on PATH when INSTALL_DIR is not set explicitly.
if [ -z "${INSTALL_DIR:-}" ]; then
  if [ -d "/opt/homebrew/bin" ] && [ -w "/opt/homebrew/bin" ] && echo ":$PATH:" | grep -q ":/opt/homebrew/bin:"; then
    INSTALL_DIR="/opt/homebrew/bin"
  elif [ -d "/usr/local/bin" ] && [ -w "/usr/local/bin" ] && echo ":$PATH:" | grep -q ":/usr/local/bin:"; then
    INSTALL_DIR="/usr/local/bin"
  else
    INSTALL_DIR="$HOME/.local/bin"
  fi
fi

if [ "$VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  case "$VERSION" in
    v*) TAG="$VERSION" ;;
    *) TAG="v$VERSION" ;;
  esac
  BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"
fi

TMPDIR_WORK="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_WORK"' EXIT

echo "Fetching release checksums (${VERSION})..."
curl -fsSL "${BASE_URL}/checksums.txt" -o "${TMPDIR_WORK}/checksums.txt"

ARCHIVE="$(awk -v pat="_${OS}_${ARCH}\\.tar\\.gz$" '{ sub(/^\*/, "", $2); if ($2 ~ pat) { print $2; exit } }' "${TMPDIR_WORK}/checksums.txt")"
if [ -z "$ARCHIVE" ]; then
  echo "error: no release archive matching ${OS}/${ARCH} found in checksums.txt" >&2
  exit 1
fi

EXPECTED="$(awk -v f="$ARCHIVE" '{ sub(/^\*/, "", $2); if ($2 == f) { print $1; exit } }' "${TMPDIR_WORK}/checksums.txt")"
if [ -z "$EXPECTED" ]; then
  echo "error: checksum entry for ${ARCHIVE} not found in checksums.txt" >&2
  exit 1
fi

echo "Downloading ${ARCHIVE}..."
curl -fsSL "${BASE_URL}/${ARCHIVE}" -o "${TMPDIR_WORK}/${ARCHIVE}"

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMPDIR_WORK}/${ARCHIVE}" | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMPDIR_WORK}/${ARCHIVE}" | awk '{print $1}')"
else
  echo "error: neither sha256sum nor shasum found; refusing unverified install" >&2
  exit 1
fi

if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "error: SHA-256 mismatch for ${ARCHIVE}" >&2
  echo "  expected: ${EXPECTED}" >&2
  echo "  actual:   ${ACTUAL}" >&2
  exit 1
fi

mkdir -p "$INSTALL_DIR"
tar -xzf "${TMPDIR_WORK}/${ARCHIVE}" -C "${TMPDIR_WORK}"
install -m 0755 "${TMPDIR_WORK}/${BIN}" "${INSTALL_DIR}/${BIN}"

echo "Installed ${BIN} to ${INSTALL_DIR}/${BIN}"
case ":$PATH:" in
  *":${INSTALL_DIR}:"*)
    "${INSTALL_DIR}/${BIN}" version
    echo "Try it now: ${BIN} demo"
    ;;
  *)
    "${INSTALL_DIR}/${BIN}" version
    SHELL_RC="~/.zshrc"
    case "${SHELL:-}" in
      *bash*) SHELL_RC="~/.bashrc" ;;
    esac
    echo ""
    echo "Add ${INSTALL_DIR} to your PATH to run '${BIN}' directly:"
    echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
    echo "  echo 'export PATH=\"${INSTALL_DIR}:\$PATH\"' >> ${SHELL_RC}"
    ;;
esac
