#!/usr/bin/env bash
set -euo pipefail

# Boa universal installer for macOS and Linux
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/ZyadWKhedr/Boa/main/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/ZyadWKhedr/Boa/main/install.sh | bash -s -- v0.3.3

REPO="ZyadWKhedr/Boa"
BINARY_NAME="boa"
ALIAS_NAME="bo"
VERSION="${1:-${BOA_VERSION:-}}"

# Detect OS and Architecture
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$ARCH" in
    x86_64|amd64)
        ARCH="amd64"
        ;;
    arm64|aarch64)
        ARCH="arm64"
        ;;
    *)
        echo "Unsupported architecture: $ARCH" >&2
        exit 1
        ;;
esac

case "$OS" in
    darwin|linux)
        ;;
    *)
        echo "Unsupported operating system: $OS" >&2
        echo "For Windows, run in PowerShell:" >&2
        echo "  irm https://raw.githubusercontent.com/ZyadWKhedr/Boa/main/install.ps1 | iex" >&2
        exit 1
        ;;
esac

INSTALL_DIR="${BOA_INSTALL_DIR:-${HOME}/.local/bin}"
if [ "$(id -u)" -eq 0 ] && [ -z "${BOA_INSTALL_DIR:-}" ]; then
    INSTALL_DIR="/usr/local/bin"
fi

mkdir -p "$INSTALL_DIR"

ASSET_NAME="boa-${OS}-${ARCH}"
if [ -n "$VERSION" ]; then
    # Ensure leading 'v' if user passed e.g. 0.3.3
    case "$VERSION" in
        v*) ;;
        *) VERSION="v${VERSION}" ;;
    esac
    BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
    echo "Installing Boa ${VERSION} for ${OS}-${ARCH} into ${INSTALL_DIR}..."
else
    BASE_URL="https://github.com/${REPO}/releases/latest/download"
    echo "Installing latest Boa for ${OS}-${ARCH} into ${INSTALL_DIR}..."
fi

DOWNLOAD_URL="${BASE_URL}/${ASSET_NAME}"
CHECKSUMS_URL="${BASE_URL}/checksums.txt"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
TMP_FILE="${TMP_DIR}/${ASSET_NAME}"
TMP_SUMS="${TMP_DIR}/checksums.txt"

verify_checksum() {
    local file="$1"
    local sums_file="$2"
    local expected actual

    expected="$(grep -E "[[:space:]]${ASSET_NAME}$" "$sums_file" | awk '{print $1}' | head -n1 || true)"
    if [ -z "$expected" ]; then
        return 0
    fi

    if command -v sha256sum >/dev/null 2>&1; then
        actual="$(sha256sum "$file" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
        actual="$(shasum -a 256 "$file" | awk '{print $1}')"
    else
        return 0
    fi

    if [ "$expected" != "$actual" ]; then
        echo "Checksum verification failed for ${ASSET_NAME}!" >&2
        echo "  Expected: $expected" >&2
        echo "  Actual:   $actual" >&2
        exit 1
    fi
    echo "Checksum verified."
}

if curl -fsSL "$DOWNLOAD_URL" -o "$TMP_FILE"; then
    if curl -fsSL "$CHECKSUMS_URL" -o "$TMP_SUMS" 2>/dev/null; then
        verify_checksum "$TMP_FILE" "$TMP_SUMS"
    fi
    chmod +x "$TMP_FILE"
    rm -f "${INSTALL_DIR}/${BINARY_NAME}"
    mv "$TMP_FILE" "${INSTALL_DIR}/${BINARY_NAME}"
else
    echo "Error: Could not download pre-built binary from ${DOWNLOAD_URL}." >&2
    echo "Please check your internet connection or verify the release exists at:" >&2
    echo "  https://github.com/${REPO}/releases" >&2
    exit 1
fi

# Ad-hoc sign on macOS to prevent AMFI SIGKILL
if [ "$OS" = "darwin" ] && command -v codesign >/dev/null 2>&1; then
    codesign -s - -f "${INSTALL_DIR}/${BINARY_NAME}" 2>/dev/null || true
fi

# Create symlinks
rm -f "${INSTALL_DIR}/${ALIAS_NAME}"
ln -sf "${BINARY_NAME}" "${INSTALL_DIR}/${ALIAS_NAME}"

echo ""
echo "Successfully installed Boa (${BINARY_NAME}, ${ALIAS_NAME}) into ${INSTALL_DIR}!"
echo ""
echo "To get started, run:"
echo "  bo"
echo ""
if [[ ":$PATH:" != *":$INSTALL_DIR:"* ]]; then
    echo "Note: ${INSTALL_DIR} is not in your PATH. Add this to ~/.zshrc or ~/.bashrc:"
    echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
fi
