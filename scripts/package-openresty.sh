#!/usr/bin/env bash
# Repackage official EL9 RPMs. No recompilation or installation on the host.
# SHA-256 values checked with rpmkeys and OpenResty's EL9 public key
# 4B35DCD2EA45C4E0783135BC8094BE9C9F4696A1 (package/pubkey2.gpg).
set -euo pipefail
case "${1:-$(uname -m)}" in
  amd64|x86_64) arch=amd64; cpu=x86_64 ;;
  arm64|aarch64) arch=arm64; cpu=aarch64 ;;
  *) exit 1 ;;
esac
version=1.31.9.1
mkdir -p "${OUTPUT_DIR:-bin/nginx}"
target="$(realpath "${OUTPUT_DIR:-bin/nginx}")/nginx-linux-$arch-openresty-$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
fetch() {
  local digest=$2
  if [[ $arch == arm64 ]]; then digest=$3; fi
  if [[ -n ${RPM_DIR:-} ]]; then cp "$RPM_DIR/$1.rpm" pkg.rpm
  else curl -fsSL --max-time 60 --retry 2 "https://openresty.org/package/centos/9/$cpu/$1-1.el9.$cpu.rpm" -o pkg.rpm; fi
  echo "$digest  pkg.rpm" | sha256sum -c -
  bsdtar -xf pkg.rpm
}
fetch openresty-$version b0505507966d507e704441a97f6ea1988b72553f8a405af6255ee229d2c94a44 dca47a010029c69c8ae84a765143de05dacc58ce138d0dca367354920bcfe3be
fetch openresty-openssl3-3.5.10 872ca675f44e90357d81023f3888452c2b8732995940b7d7cb8c997d21516960 14084beb2d5d1bf9cbaaeaec92117b16e4155809be3fb403309c6494e355f71f
fetch openresty-pcre2-10.49 8453ef9f5dc6bdd5b9b0d1856db859dc5527189b185f0c3fb8113812d5033831 dfde9fc63cf060d5b04ec62cffe4f15e52c411465a472c6800fbc34c0cf26fcb
fetch openresty-zlib-1.3.2 05ca0f7e28d64f10208a5a8aa3b89282a8d7383d07f7eec841bfc3ccaad95d82 2521caf1b94d5dcdf4c2d98041384a1b087b7ad88915b44891576002b5070d48
mkdir -p bundle/lib
cd usr/local/openresty
cp -p nginx/sbin/nginx COPYRIGHT "$tmp/bundle/"
cp -rL --preserve=timestamps lualib "$tmp/bundle/"
cp -Lp luajit/lib/libluajit-5.1.so.2 pcre2/lib/libpcre2-8.so.0 openssl3/lib/lib{crypto,ssl}.so.3 zlib/lib/libz.so.1 "$tmp/bundle/lib/"
cd "$tmp/bundle"
find . -type f -printf '%P\n' | LC_ALL=C sort | TZ=UTC zip -Xq bundle.zip -@
sha256sum bundle.zip | cut -d' ' -f1 >"$target.sha256"
mv bundle.zip "$target"
echo "$target"
