#!/usr/bin/env bash
# Publish two single-platform tags. Each image can run either role.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-}
action=${2:-build}
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ || ${#version} -gt 100 ]]; then
  echo 'Usage: scripts/docker.sh vX.Y.Z[-rc.1] [build|test|push]' >&2
  exit 2
fi
tag=${version#v}
image="${DOCKERHUB_NAMESPACE:-matrixseven}/superngp"
nginx=${NGINX_VERSION:-1.30.9}
arches=(amd64 arm64)

build() {
  stage=$(mktemp -d)
  trap 'rm -rf "$stage"' EXIT
  mkdir "$stage/nginx"
  for arch in "${arches[@]}"; do
    src="${NGINX_PACKAGE_DIR:-bin/nginx}/nginx-linux-$arch-$nginx"
    if [[ ! -f $src ]]; then
      OUTPUT_DIR=$(dirname "$src") bash scripts/package-nginx.sh "$arch"
    fi
    cp "$src" "$src.sha256" "$stage/nginx/"
  done
  make web
  local linux_only=1
  if [[ -n ${RELEASE_DIR:-} ]]; then linux_only=0; fi
  BUILDDIR=$stage VERSION=$version LINUX_ONLY=$linux_only bash scripts/package.sh
  dir=$stage/$version
  if [[ -n ${RELEASE_DIR:-} ]]; then
    bash scripts/release-archives.sh "$dir" "$RELEASE_DIR"
  fi
  for arch in "${arches[@]}"; do
    ctx=$stage/$arch
    mkdir -p "$ctx/bin/nginx"
    cp LICENSE deploy/docker/entrypoint.sh "$ctx/"
    cp "$dir/master-linux-$arch" "$ctx/master"
    cp "$dir/VERSION" "$dir/worker-linux-$arch" "$ctx/bin/"
    cp "$dir/nginx/nginx-linux-$arch-$nginx"{,.sha256} "$ctx/bin/nginx/"
    grep -E "  (worker-linux-$arch$|nginx/nginx-linux-$arch-)" "$dir/SHA256SUMS" >"$ctx/bin/SHA256SUMS"
    docker buildx build --platform "linux/$arch" --provenance=false --load \
      --build-arg "NGINX_VERSION=$nginx" --label "org.opencontainers.image.version=$version" \
      --tag "$image:$tag-$arch" --file deploy/docker/Dockerfile "$ctx"
  done
}

smoke() {
  for arch in "${arches[@]}"; do
    ref=$image:$tag-$arch
    echo "Checking $ref"
    test "$(docker image inspect "$ref" --format '{{.Os}}/{{.Architecture}}')" = "linux/$arch"
    run=(docker run --pull=never --rm --network none --platform "linux/$arch")
    output=$("${run[@]}" "$ref" worker 2>&1 || true)
    grep -q 'set NGP_MASTER for first enrollment' <<<"$output"
    "${run[@]}" --entrypoint sh "$ref" -ec '
      test "$(master --version)" = "$1"
      test "$(worker version)" = "$1"
      cd bin
      test "$(cat VERSION)" = "$1"
      test "$(ls worker-linux-*)" = "worker-linux-$2"
      test "$(ls nginx/* | grep -v "[.]sha256$")" = "nginx/nginx-linux-$2-$3"
      sha256sum -c SHA256SUMS
      nginx -V 2>&1 | grep -q -- --with-stream
      mkdir -p /tmp/check/logs
      echo "events {} http {} stream {}" >/tmp/check/nginx.conf
      nginx -p /tmp/check/ -c nginx.conf -t
      /usr/local/bin/entrypoint.sh master >/tmp/master.log 2>&1 &
      pid=$!
      for i in $(seq 1 60); do
        kill -0 "$pid"
        if wget -q -T 2 -O /dev/null http://127.0.0.1:8080/healthz 2>/dev/null; then
          kill "$pid"
          exit 0
        fi
        sleep .5
      done
      echo "Master startup failed" >&2
      exit 1
    ' sh "$version" "$arch" "$nginx"
  done
}

case "$action" in
  build) build ;;
  test) smoke ;;
  push)
    smoke
    for arch in "${arches[@]}"; do docker push "$image:$tag-$arch"; done
    if [[ $tag != *-* ]]; then
      for arch in "${arches[@]}"; do
        docker tag "$image:$tag-$arch" "$image:latest-$arch"
        docker push "$image:latest-$arch"
      done
    fi ;;
  *) echo 'Expected build, test or push' >&2; exit 2 ;;
esac
