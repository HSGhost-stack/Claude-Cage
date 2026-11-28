#!/usr/bin/env bash
# Fetches the ripgrep the built-in project search runs, for macOS and Linux
# builds, into _output/search-core/ with its license files. Cage finds it
# beside its own executable, or in ../search-core/ for a plain 'make cage'
# build; never on PATH. Windows builds take it from
# packaging/windows/dependencies.json (scripts/build-windows.ps1).
set -euo pipefail
cd "$(dirname "$0")/.."
version=14.1.1
os="${CAGE_SEARCH_OS:-$(uname -s)}"
arch="${CAGE_CORE_ARCH:-$(uname -m)}"
case "$os-$arch" in
  Darwin-arm64|darwin-arm64) target=aarch64-apple-darwin; checksum=24ad76777745fbff131c8fbc466742b011f925bfa4fffa2ded6def23b5b937be ;;
  Darwin-x86_64|Darwin-amd64|darwin-x86_64|darwin-amd64) target=x86_64-apple-darwin; checksum=fc87e78f7cb3fea12d69072e7ef3b21509754717b746368fd40d88963630e2b3 ;;
  Linux-x86_64|Linux-amd64|linux-x86_64|linux-amd64) target=x86_64-unknown-linux-musl; checksum=4cf9f2741e6c465ffdb7c26f38056a59e2a2544b51f7cc128ef28337eeae4d8e ;;
  *) echo "Unsupported platform for the bundled ripgrep: $os $arch" >&2; exit 1 ;;
esac
asset="ripgrep-$version-$target.tar.gz"
directory=_output/search-core
mkdir -p "$directory"
archive="$directory/$asset"
node scripts/fetch-build-artifact.mjs "https://github.com/BurntSushi/ripgrep/releases/download/$version/$asset" "$checksum" "$archive"
root="ripgrep-$version-$target"
for file in rg COPYING LICENSE-MIT UNLICENSE; do
  tar -xOf "$archive" "$root/$file" > "$directory/$file.part"
  mv "$directory/$file.part" "$directory/$file"
done
chmod 755 "$directory/rg"
cat > "$directory/NOTICE" <<EOF
ripgrep $version, distributed as a separate, unmodified executable by Cage.
Upstream: https://github.com/BurntSushi/ripgrep/tree/$version
License: MIT OR Unlicense. See COPYING, LICENSE-MIT and UNLICENSE.
Archive: $asset
SHA-256: $checksum
EOF
"$directory/rg" --version
