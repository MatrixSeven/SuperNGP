#!/usr/bin/env bash
# Build into the local containerd image store. Publish only tested images.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-}
action=${2:-build}
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ || ${#version} -gt 100 ]]; then
  echo 'Usage: scripts/docker.sh vX.Y.Z[-rc.1] [build|test|push]' >&2
  exit 2
fi
tag=${version#v}
images=("${DOCKERHUB_NAMESPACE:-matrixseven}/superngp" "${DOCKERHUB_NAMESPACE:-matrixseven}/superngp-worker")

build() {
  # Nothing from the development checkout or a previous release enters the context.
  stage=$(mktemp -d)
  trap 'rm -rf "$stage"' EXIT
  mkdir -p "$stage/nginx"
  for arch in amd64 arm64; do
    name=nginx-linux-$arch-${NGINX_VERSION:-1.30.9}
    src=${NGINX_PACKAGE_DIR:-bin/nginx}/$name
    if [[ ! -f $src ]]; then
      OUTPUT_DIR=$(dirname "$src") bash scripts/package-nginx.sh "$arch"
    fi
    cp "$src" "$src.sha256" "$stage/nginx/"
  done
  make web
  BUILDDIR=$stage NGINX_PACKAGE_DIR=$stage/nginx VERSION=$version LINUX_ONLY=1 bash scripts/package.sh
  dir=$stage/$version
  # The Master serves only the Worker and Nginx files from its bin directory.
  sed -i '/  master-linux-/d' "$dir/SHA256SUMS"
  cp LICENSE deploy/docker/master-entrypoint.sh "$dir/"
  mkdir "$dir/static"
  for arch in amd64 arm64; do
    cp "$dir/nginx/nginx-linux-$arch-${NGINX_VERSION:-1.30.9}" "$dir/static/nginx-$arch"
  done
  targets=(master worker)
  for i in 0 1; do
    docker buildx build --platform linux/amd64,linux/arm64 --load \
      --target "${targets[i]}" --label "org.opencontainers.image.version=$version" \
      --tag "${images[i]}:$tag" --file deploy/docker/Dockerfile "$dir"
  done
}

smoke() {
  for arch in amd64 arm64; do
    run=(docker run --pull=never --rm --platform "linux/$arch")
    "${run[@]}" --entrypoint bash "${images[0]}:$tag" -ec '
      test "$(master --version)" = "$1"
      for tool in bash rpm rpmkeys rpm2cpio cpio zip; do command -v "$tool"; done
      cd bin
      test "$(cat VERSION)" = "$1"
      for a in amd64 arm64; do test -x "worker-linux-$a"; done
      sha256sum -c SHA256SUMS
      /usr/local/bin/master-entrypoint.sh >/tmp/master.log 2>&1 &
      pid=$!
      for i in $(seq 1 60); do
        kill -0 "$pid"
        if (exec 3<>/dev/tcp/127.0.0.1/8080 &&
            printf "GET /healthz HTTP/1.0\r\n\r\n" >&3 &&
            grep -q "^HTTP/1.0 200" <&3) 2>/dev/null; then
          kill "$pid"
          exit 0
        fi
        sleep .5
      done
      echo "Master startup failed" >&2
      exit 1
    ' sh "$version"
    "${run[@]}" --entrypoint sh "${images[1]}:$tag" -ec '
      test "$(worker version)" = "$1"
      nginx -V 2>&1 | grep -q -- --with-stream
      mkdir -p /tmp/check/logs
      echo "events {} http {} stream {}" >/tmp/check/nginx.conf
      nginx -p /tmp/check/ -c nginx.conf -t
    ' sh "$version"
  done
}

case "$action" in
  build) build ;;
  test) smoke ;;
  push)
    smoke
    for image in "${images[@]}"; do docker push "$image:$tag"; done
    if [[ $tag != *-* ]]; then
      for image in "${images[@]}"; do
        docker tag "$image:$tag" "$image:latest"
        docker push "$image:latest"
      done
    fi ;;
  *) echo 'Expected build, test or push' >&2; exit 2 ;;
esac
