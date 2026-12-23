#!/usr/bin/env bash
set -euo pipefail

version=${VERSION:-v0.0.0-dev}
build_dir=${BUILDDIR:-bin}
go_cmd=${GO:-go}
release_dir="$build_dir/$version"
mkdir -p "$release_dir"

targets=(linux/amd64 linux/arm64)
if [[ ${LINUX_ONLY:-0} != 1 ]]; then targets+=(windows/amd64 windows/arm64); fi
for target in "${targets[@]}"; do
  platform=${target%/*}
  architecture=${target#*/}
  extension=
  if [[ $platform == windows ]]; then extension=.exe; fi
  env GOOS="$platform" GOARCH="$architecture" CGO_ENABLED=0 \
    "$go_cmd" build -tags webui -trimpath -ldflags "-X main.version=$version" \
    -o "$release_dir/master-$platform-$architecture$extension" ./cmd/master
  env GOOS="$platform" GOARCH="$architecture" CGO_ENABLED=0 \
    "$go_cmd" build -trimpath -ldflags "-s -w -X main.version=$version" \
    -o "$release_dir/worker-$platform-$architecture$extension" ./cmd/worker
done

# OpenResty packages live in the Master data directory, independently of releases.
nginx_dir=${NGINX_PACKAGE_DIR:-"$build_dir/nginx"}
for file in "$nginx_dir"/nginx-linux-{amd64,arm64}-*; do
  [[ -f "$file" && "$file" != *.sha256 ]] || continue
  [[ ${file##*/} =~ ^nginx-linux-(amd64|arm64)-[0-9]+\.[0-9]+\.[0-9]+$ ]] || continue
  printf '%s  %s\n' "$(cat "$file.sha256")" "$file" | sha256sum -c -
  mkdir -p "$release_dir/nginx"
  cp "$file" "$file.sha256" "$release_dir/nginx/"
done

(
  cd "$release_dir"
  shopt -s nullglob
  printf "%s\n" "$version" > VERSION
  sha256sum master-* worker-* nginx/nginx-linux-* > SHA256SUMS
  sha256sum -c SHA256SUMS
)
