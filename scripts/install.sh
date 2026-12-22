#!/bin/sh
# Install musechat from GitHub releases of Furtsy/musechat.
#
#   VERSION=v0.2.1 INSTALL_DIR=$HOME/bin sh install.sh
#
# Verifies the archive SHA-256 against the release checksums.txt. Never uses sudo.
set -eu

main() {
  REPO="Furtsy/musechat"
  BIN="musechat"
  INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"
  VERSION="${VERSION:-latest}"

  err() { printf 'musechat install: error: %s\n' "$*" >&2; exit 1; }
  info() { printf 'musechat install: %s\n' "$*"; }

  need() { command -v "$1" >/dev/null 2>&1 || err "required tool not found: $1"; }

  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) err "unsupported OS: $(uname -s) (Windows: use scripts/install.ps1)" ;;
  esac

  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) err "unsupported architecture: $(uname -m)" ;;
  esac

  # Rosetta reports x86_64 on Apple silicon; install the native build.
  if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    arch=arm64
  fi

  if command -v curl >/dev/null 2>&1; then
    fetch() { curl -fsSL --retry 3 -o "$2" "$1"; }
  elif command -v wget >/dev/null 2>&1; then
    fetch() { wget -q -O "$2" "$1"; }
  else
    err "need curl or wget"
  fi

  if command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
  elif command -v shasum >/dev/null 2>&1; then
    sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
  else
    err "need sha256sum or shasum to verify the download"
  fi
  need tar
  need uname
  need awk

  if [ "$VERSION" = "latest" ]; then
    base="https://github.com/$REPO/releases/latest/download"
    # Archive names embed the version, so resolve it from checksums.txt below.
  else
    case "$VERSION" in v*) tag="$VERSION" ;; *) tag="v$VERSION" ;; esac
    base="https://github.com/$REPO/releases/download/$tag"
  fi

  tmp="$(mktemp -d 2>/dev/null || mktemp -d -t musechat)"
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  info "downloading checksums.txt"
  fetch "$base/checksums.txt" "$tmp/checksums.txt" || err "could not download $base/checksums.txt (check the network or set VERSION=v0.2.1); see docs/install.md"

  suffix="_${os}_${arch}.tar.gz"
  archive="$(awk -v s="$suffix" '{ n = length($2); if (substr($2, n - length(s) + 1) == s && index($2, "musechat_") == 1) print $2 }' "$tmp/checksums.txt" | head -n 1)"
  [ -n "$archive" ] || err "no $os/$arch archive listed in checksums.txt"
  want="$(awk -v a="$archive" '$2 == a { print $1 }' "$tmp/checksums.txt")"
  [ -n "$want" ] || err "no checksum for $archive"

  info "downloading $archive"
  fetch "$base/$archive" "$tmp/$archive" || err "could not download $base/$archive; see docs/install.md"

  got="$(sha256 "$tmp/$archive")"
  if [ "$got" != "$want" ]; then
    err "checksum mismatch for $archive (expected $want, got $got); nothing installed"
  fi
  info "checksum OK"

  tar -xzf "$tmp/$archive" -C "$tmp" "$BIN" || err "could not extract $BIN from $archive"
  [ -f "$tmp/$BIN" ] || err "$BIN not found in archive"

  mkdir -p "$INSTALL_DIR" || err "cannot create $INSTALL_DIR (set INSTALL_DIR to a writable directory)"
  cp "$tmp/$BIN" "$INSTALL_DIR/$BIN.new" || err "cannot write to $INSTALL_DIR"
  chmod 755 "$INSTALL_DIR/$BIN.new"
  mv -f "$INSTALL_DIR/$BIN.new" "$INSTALL_DIR/$BIN"
  info "installed $INSTALL_DIR/$BIN"

  case ":$PATH:" in
    *":$INSTALL_DIR:"*) ;;
    *) info "warning: $INSTALL_DIR is not on your PATH. Add this to your shell profile:"
       info "  export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
  esac

  "$INSTALL_DIR/$BIN" --version || true
}

main "$@"
