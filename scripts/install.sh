#!/usr/bin/env sh
set -eu

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
esac

INSTALL_DIR="${DEVCOCKPIT_INSTALL_DIR:-/usr/local/bin}"
BASE_URL="${DEVCOCKPIT_DOWNLOAD_BASE:-https://github.com/devcockpit/devcockpit/releases/latest/download}"

echo "Installing devcockpit for ${OS}/${ARCH} into ${INSTALL_DIR}..."
mkdir -p "$INSTALL_DIR"
curl -fsSL "${BASE_URL}/devcockpit-${OS}-${ARCH}" -o "${INSTALL_DIR}/devcockpit"
chmod +x "${INSTALL_DIR}/devcockpit"

if [ "$OS" = "darwin" ]; then
  curl -fsSL "${BASE_URL}/devcockpit-helper-macos-${ARCH}" -o "${INSTALL_DIR}/devcockpit-helper-macos"
  chmod +x "${INSTALL_DIR}/devcockpit-helper-macos"
fi

echo "Done! Run 'devcockpit init' and then open a fresh terminal."
