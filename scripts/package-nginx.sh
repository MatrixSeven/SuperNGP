#!/usr/bin/env bash
# Build with Docker on Linux. X86-64 hosts also support ./scripts/package-nginx.sh arm64.
# For a new release set NGINX_VERSION and NGINX_SHA256 after checking the
# upstream tarball's PGP signature (https://nginx.org/en/pgp_keys.html).
set -euo pipefail

case "${1:-$(uname -m)}" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo 'Expected amd64 or arm64' >&2; exit 1 ;;
esac

version=${NGINX_VERSION:-1.30.9}
digest=${NGINX_SHA256:-}
if [[ $version == 1.30.9 ]]; then
  # Verified with Roman Arutyunyan's 43387825DDB1BB97EC36BA5D007C8D7C15D87369.
  digest=ac9d2bdee6da1f98e12eedf25775048dab2ca2253a4979f54f0402eaaf414039
fi
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ || ! $digest =~ ^[a-fA-F0-9]{64}$ ]]; then
  echo 'Provide a release number and verified source SHA-256' >&2
  exit 1
fi
out=${OUTPUT_DIR:-bin/nginx}
mkdir -p "$out"
tmp=$(mktemp -d "$out/.build.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
curl --fail --silent --show-error --connect-timeout 15 --max-time 120 --retry 2 \
  "https://nginx.org/download/nginx-$version.tar.gz" -o "$tmp/src.tar.gz"
echo "$digest  $tmp/src.tar.gz" | sha256sum -c -

# Keep the compiler, dependencies and any emulation inside the ephemeral container.
image=alpine:3.22@sha256:14358309a308569c32bdc37e2e0e9694be33a9d99e68afb0f5ff33cc1f695dce
docker run --rm -i -v "$(realpath "$tmp/src.tar.gz"):/src.tar.gz:ro" \
  "$image" sh -es -- "$arch" >"$tmp/nginx" <<'BUILD'
exec 3>&1 1>&2
mkdir /build && cd /build
tar xzf /src.tar.gz --strip-components=1

libs='linux-headers openssl-dev openssl-libs-static pcre2-dev pcre2-static zlib-dev zlib-static'
runner=
cc=
case "$(apk --print-arch)/$1" in
  x86_64/amd64|aarch64/arm64)
    apk add --no-cache build-base $libs ;;
  x86_64/arm64)
    apk add --no-cache make clang20 lld qemu-aarch64
    mkdir -p /cross/etc/apk
    cp -RL /usr/share/apk/keys/aarch64 /cross/etc/apk/keys
    cp /etc/apk/repositories /cross/etc/apk/
    apk add --no-cache --keys-dir /cross/etc/apk/keys --initdb --no-scripts \
      --root /cross --arch aarch64 gcc musl-dev $libs
    cat >/usr/local/bin/aarch64-cc <<'CC'
#!/bin/sh
exec clang --target=aarch64-alpine-linux-musl --sysroot=/cross -fuse-ld=lld \
  -static -Wno-unused-command-line-argument -Wno-error=sign-compare "$@"
CC
    chmod +x /usr/local/bin/aarch64-cc
    # Run configure's actual target probes without changing host binfmt settings.
    sed -i 's/^    NGX_MACHINE=.*uname -m.*/    NGX_MACHINE=aarch64/' configure
    sed -i -e 's@/bin/sh -c \$NGX_AUTOTEST@qemu-aarch64 $NGX_AUTOTEST@g' \
      -e 's@`\$NGX_AUTOTEST@`qemu-aarch64 $NGX_AUTOTEST@g' auto/feature auto/types/sizeof
    sed -i 's/if \$NGX_AUTOTEST/if qemu-aarch64 $NGX_AUTOTEST/' auto/endianness
    runner=qemu-aarch64
    cc=--with-cc=aarch64-cc ;;
  *) echo 'Build on the requested architecture or on x86-64' >&2; exit 1 ;;
esac

# With no explicit user directive, use nobody's actual primary group.
# Debian calls it nogroup, RHEL calls it nobody. Leave explicit user settings alone.
sed -i '/if (ccf->user == (uid_t) NGX_CONF_UNSET_UINT && geteuid() == 0) {/,/^    }/ {
    /struct group   \*grp;/d
    /grp = getgrnam(NGX_GROUP);/,/ccf->group = grp->gr_gid;/c\        ccf->group = pwd->pw_gid;
}' src/core/nginx.c
grep -Fq 'ccf->group = pwd->pw_gid;' src/core/nginx.c

./configure $cc --prefix=/var/lib/super-ngp/nginx --conf-path=nginx.conf --error-log-path=stderr --user=nobody \
  --with-cc-opt='-O2 -fstack-protector-strong' --with-ld-opt='-static -s' \
  --with-http_ssl_module --with-http_v2_module --with-http_v3_module --with-http_realip_module --with-http_stub_status_module \
  --with-http_gzip_static_module --with-http_gunzip_module --with-http_auth_request_module --with-http_slice_module \
  --with-http_addition_module --with-http_dav_module --with-http_flv_module --with-http_mp4_module --with-http_random_index_module \
  --with-http_secure_link_module --with-http_sub_module --with-threads --with-file-aio --with-pcre-jit \
  --with-stream --with-stream_ssl_module --with-stream_ssl_preread_module --with-stream_realip_module
make -s -j8
mkdir logs
cat >test.conf <<'CONF'
events {}
http { server { listen 127.0.0.1:19080; gzip on; location / { return 200 "OK"; } } }
stream { server { listen 127.0.0.1:19081; listen 127.0.0.1:19081 udp reuseport; proxy_pass 127.0.0.1:19082; } }
CONF
$runner objs/nginx -V
$runner objs/nginx -p "$PWD" -c test.conf -t
cat objs/nginx >&3
BUILD

target="$out/nginx-linux-$arch-$version"
chmod 755 "$tmp/nginx"
sha256sum "$tmp/nginx" | cut -d' ' -f1 >"$tmp/digest"
mv "$tmp/nginx" "$target"
mv "$tmp/digest" "$target.sha256"
echo "$target"
