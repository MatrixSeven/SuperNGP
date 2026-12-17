# Run only inside a fresh, private staging directory. No system RPM database
# or package install scripts. The offline packager already checked pinned hashes.
set -euo pipefail
export LC_ALL=C TZ=UTC
umask 022
tmp=$PWD
if [[ ${1:-} != --offline ]]; then
  mkdir keys systemkeys
  rpmkeys --dbpath "$tmp/systemkeys" --import rocky9.asc
  rpmkeys --dbpath "$tmp/keys" --import openresty-el9.asc
  for pkg in *.rpm; do
    db="$tmp/keys"
    [[ $pkg == openresty* ]] || db="$tmp/systemkeys"
    check=$(rpmkeys --dbpath "$db" -Kv "$pkg")
    grep -Eq 'Signature, key ID [[:xdigit:]]+: OK$' <<<"$check" || exit 1
    [[ $(rpm --dbpath "$db" -qp --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}.rpm' "$pkg") == "$pkg" ]]
    rpm2cpio "$pkg" | cpio --quiet -idm --no-absolute-filenames --no-preserve-owner './usr/local/openresty/*' './usr/lib64/*' './usr/lib/ld-linux-*' './lib64/*' './usr/share/licenses/*'
  done
fi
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
