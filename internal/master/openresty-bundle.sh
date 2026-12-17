# Run only inside a fresh, private staging directory. No system RPM database
# or package install scripts. The offline packager already checked pinned hashes.
set -euo pipefail
export LC_ALL=C TZ=UTC
tmp=$PWD
if [[ ${1:-} != --offline ]]; then
  mkdir keys
  rpmkeys --dbpath "$tmp/keys" --import openresty-el9.asc
  for pkg in *.rpm; do
    check=$(rpmkeys --dbpath "$tmp/keys" -Kv "$pkg")
    grep -Eq 'Signature, key ID [[:xdigit:]]+: OK$' <<<"$check" || exit 1
    [[ $(rpm --dbpath "$tmp/keys" -qp --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}.rpm' "$pkg") == "$pkg" ]]
    rpm2cpio "$pkg" | cpio --quiet -idm --no-absolute-filenames --no-preserve-owner './usr/local/openresty/*'
  done
fi
mkdir -p bundle/lib
cd usr/local/openresty
cp -p nginx/sbin/nginx COPYRIGHT "$tmp/bundle/"
cp -rL --preserve=timestamps lualib "$tmp/bundle/"
cp -Lp luajit/lib/libluajit-5.1.so.2 pcre2/lib/libpcre2-8.so.0 openssl3/lib/lib{crypto,ssl}.so.3 zlib/lib/libz.so.1 "$tmp/bundle/lib/"
cd "$tmp/bundle"
find . -type f -printf '%P\n' | sort | zip -Xq bundle.zip -@
sha256sum bundle.zip | cut -d' ' -f1 >bundle.zip.sha256
