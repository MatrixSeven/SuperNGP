package master

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	rpm "github.com/sassoftware/go-rpmutils"
	"github.com/sassoftware/go-rpmutils/cpio"
)

// Select only the files the Worker needs. RPM links are resolved within the
// signed file list, never on the Master's filesystem.
func bundlePath(name string) string {
	const root = "/usr/local/openresty/"
	switch name {
	case root + "nginx/sbin/nginx", root + "COPYRIGHT":
		return path.Base(name)
	case "/usr/lib64/ld-linux-x86-64.so.2", "/usr/lib/ld-linux-aarch64.so.1", "/usr/lib64/ld-linux-aarch64.so.1":
		return "runtime/ld.so"
	case "/usr/lib64/libc.so.6", "/usr/lib64/libm.so.6", "/usr/lib64/libcrypt.so.2", "/lib64/libgcc_s.so.1":
		return "runtime/" + path.Base(name)
	case root + "luajit/lib/libluajit-5.1.so.2", root + "pcre2/lib/libpcre2-8.so.0",
		root + "openssl3/lib/libcrypto.so.3", root + "openssl3/lib/libssl.so.3", root + "zlib/lib/libz.so.1":
		return "lib/" + path.Base(name)
	}
	if strings.HasPrefix(name, root+"lualib/") {
		return strings.TrimPrefix(name, root)
	}
	if strings.HasPrefix(name, "/usr/share/licenses/") {
		return strings.TrimPrefix(name, "/usr/share/")
	}
	return ""
}

func appendRPM(z *zip.Writer, filename string, data, key []byte) error {
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(key))
	if err != nil {
		return err
	}
	hdr, sigs, err := rpm.Verify(bytes.NewReader(data), keys)
	if err != nil {
		return err
	}
	if len(sigs) == 0 || sigs[0].Signer == nil || !hdr.HasTag(rpm.PAYLOADDIGEST) {
		return errors.New("RPM 缺少可信签名或载荷摘要")
	}
	id, err := hdr.GetNEVRA()
	if err != nil {
		return err
	}
	if fmt.Sprintf("%s-%s-%s.%s.rpm", id.Name, id.Version, id.Release, id.Arch) != filename {
		return errors.New("RPM 包名、版本或架构不匹配")
	}
	files, err := hdr.GetFiles()
	if err != nil {
		return err
	}
	selected := map[string]string{}
	for _, f := range files {
		dst := bundlePath(f.Name())
		if dst == "" {
			continue
		}
		src := f.Name()
		if link := f.Linkname(); link != "" {
			src = path.Join(path.Dir(src), link)
		}
		selected[src] = dst
	}
	pkg, err := rpm.ReadRpm(bytes.NewReader(data))
	if err != nil {
		return err
	}
	payload, err := pkg.PayloadReaderExtended()
	if err != nil {
		return err
	}
	for {
		f, err := payload.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		dst := selected[f.Name()]
		if dst == "" || f.Mode()&^07777 != cpio.S_ISREG || payload.IsLink() {
			continue
		}
		w, err := z.Create(dst)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, payload); err != nil {
			return err
		}
	}
}

func writeBundle(out io.Writer, add func(*zip.Writer) error) (string, error) {
	h := sha256.New()
	z := zip.NewWriter(io.MultiWriter(out, h))
	if err := add(z); err != nil {
		return "", err
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
