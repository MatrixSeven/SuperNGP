#!/usr/bin/env bash
# Package the same verified binaries used by the Docker build.
set -euo pipefail
src=$(realpath "${1:?expected package directory}")
mkdir -p "${2:?expected output directory}"
out=$(realpath "$2")
version=$(cat "$src/VERSION")
license=$(realpath LICENSE)
cd "$src"
sha256sum -c SHA256SUMS
for arch in amd64 arm64; do
  # VERSION enables automatic registration of bundled Linux Workers.
  linux=$(mktemp -d)
  mkdir "$linux/nginx"
  cp "$license" VERSION "master-linux-$arch" "worker-linux-$arch" "$linux/"
  cp nginx/nginx-linux-"$arch"-* "$linux/nginx/"
  grep -E "  ((master|worker)-linux-$arch$|nginx/nginx-linux-$arch-)" SHA256SUMS >"$linux/SHA256SUMS"
  (cd "$linux" && sha256sum -c SHA256SUMS)
  tar -czf "$out/superngp-$version-linux-$arch.tar.gz" -C "$linux" .
  rm -r "$linux"
  zip -qj "$out/superngp-$version-windows-$arch.zip" "$license" \
    "master-windows-$arch.exe" "worker-windows-$arch.exe"
done
cd "$out"
sha256sum superngp-"$version"-linux-*.tar.gz superngp-"$version"-windows-*.zip > SHA256SUMS
