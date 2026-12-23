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
export LC_ALL=C TZ=UTC
cd "$tmp"
fetch() {
  local digest=$2
  if [[ $arch == arm64 ]]; then digest=$3; fi
  local url="https://openresty.org/package/centos/9/$cpu/$1-1.el9.$cpu.rpm"
  if [[ $1 != openresty* ]]; then url="https://dl.rockylinux.org/pub/rocky/9/BaseOS/$cpu/os/Packages/${1:0:1}/$1.$cpu.rpm"; fi
  if [[ -n ${RPM_DIR:-} ]]; then cp "$RPM_DIR/$1.rpm" pkg.rpm
  else curl -fsSL --max-time 60 --retry 2 "$url" -o pkg.rpm; fi
  echo "$digest  pkg.rpm" | sha256sum -c -
  bsdtar -xf pkg.rpm
}
fetch openresty-$version b0505507966d507e704441a97f6ea1988b72553f8a405af6255ee229d2c94a44 dca47a010029c69c8ae84a765143de05dacc58ce138d0dca367354920bcfe3be
fetch openresty-openssl3-3.5.10 872ca675f44e90357d81023f3888452c2b8732995940b7d7cb8c997d21516960 14084beb2d5d1bf9cbaaeaec92117b16e4155809be3fb403309c6494e355f71f
fetch openresty-pcre2-10.49 8453ef9f5dc6bdd5b9b0d1856db859dc5527189b185f0c3fb8113812d5033831 dfde9fc63cf060d5b04ec62cffe4f15e52c411465a472c6800fbc34c0cf26fcb
fetch openresty-zlib-1.3.2 05ca0f7e28d64f10208a5a8aa3b89282a8d7383d07f7eec841bfc3ccaad95d82 2521caf1b94d5dcdf4c2d98041384a1b087b7ad88915b44891576002b5070d48
# Rocky Linux 9 BaseOS runtime, verified with release key 350D275D.
fetch glibc-2.34-290.el9_9.3 b21db45e70c3458ff9fc65b6fa4909f2e22cbfacfad91636bd77ee6ae4e6b870 a6c27537019f59bb96d21f3a43e3a9bafc20c8cf869fe1f19a6e04a9e4833932
fetch libgcc-11.5.0-17.el9_9 45be6164d2340beb2075458d985c3f24c6722a00df5417fce9af998e0f8411c6 163086b4a3937664b841beebcb859bcdc3d73fadf9599000dcf531fa89abc60d
fetch libxcrypt-4.4.18-3.el9 e3c178ed2e04ac25699d5af612fad51694a23f5d544b72cab2f65d35b8db5f28 ec12e0266ce1f96af43495c95f95fbb6d972af576f19473ea231985f8cd4d2d6
mkdir -p bundle/lib bundle/runtime
shopt -s nullglob
cp -Lp usr/{lib,lib64}/ld-linux-*.so.* bundle/runtime/ld.so
cp -Lp usr/lib64/{libc.so.6,libm.so.6,libcrypt.so.2} lib64/libgcc_s.so.1 bundle/runtime/
cp -r --preserve=timestamps usr/share/licenses bundle/
cd usr/local/openresty
cp -p nginx/sbin/nginx COPYRIGHT "$tmp/bundle/"
cp -rL --preserve=timestamps lualib "$tmp/bundle/"
cp -Lp luajit/lib/libluajit-5.1.so.2 pcre2/lib/libpcre2-8.so.0 openssl3/lib/lib{crypto,ssl}.so.3 zlib/lib/libz.so.1 "$tmp/bundle/lib/"
cd "$tmp/bundle"
find . -type f -printf '%P\n' | sort | zip -Xq bundle.zip -@
sha256sum bundle.zip | cut -d' ' -f1 >bundle.zip.sha256
cd "$tmp"
mv bundle/bundle.zip.sha256 "$target.sha256"
mv bundle/bundle.zip "$target"
echo "$target"
