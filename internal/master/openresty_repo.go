package master

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// https://openresty.org/package/pubkey2.gpg
// 4B35DCD2EA45C4E0783135BC8094BE9C9F4696A1
//
//go:embed openresty-el9.asc
var openRestyKey []byte

// Rocky Linux 9 release key 21CB256AE16FC54C6E652949702D426D350D275D
//
//go:embed rocky9.asc
var rockyKey []byte

const openRestyRepo = "https://openresty.org/package/centos/9/"

var rpmNames = []string{"openresty", "openresty-openssl3", "openresty-pcre2", "openresty-zlib"}
var rpmFilename = regexp.MustCompile(`^openresty(-openssl3|-pcre2|-zlib)?-([0-9]{1,4}(\.[0-9]{1,4}){1,3})-([0-9]{1,5})\.el9\.(x86_64|aarch64)\.rpm$`)

type repoFile struct {
	Type     string `xml:"type,attr"`
	Location struct {
		Path string `xml:"href,attr"`
	} `xml:"location"`
	SHA string `xml:"checksum"`
}

func versionNumbers(version string) []int {
	var out []int
	for _, part := range strings.Split(version, ".") {
		n, _ := strconv.Atoi(part)
		out = append(out, n)
	}
	return out
}

func readRPMs(index []byte, limit int64) ([]repoFile, error) {
	gz, err := gzip.NewReader(bytes.NewReader(index))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	var metadata struct {
		Packages []repoFile `xml:"package"`
	}
	if err = xml.NewDecoder(io.LimitReader(gz, limit)).Decode(&metadata); err != nil {
		return nil, err
	}
	return metadata.Packages, nil
}

func latestRPMs(index []byte, cpu string) ([]repoFile, string, error) {
	packages, err := readRPMs(index, 8<<20)
	if err != nil {
		return nil, "", err
	}
	files := make([]repoFile, len(rpmNames))
	best := make([][]int, len(files))
	version := ""
	for _, pkg := range packages {
		m := rpmFilename.FindStringSubmatch(pkg.Location.Path)
		if m == nil || m[5] != cpu {
			continue
		}
		i := slices.Index(rpmNames, "openresty"+m[1])
		if i < 0 || (i == 0 && strings.Count(m[2], ".") != 3) {
			continue
		}
		order := versionNumbers(m[2])
		for len(order) < 4 {
			order = append(order, 0)
		}
		release, _ := strconv.Atoi(m[4])
		order = append(order, release)
		if slices.Compare(order, best[i]) > 0 {
			files[i], best[i] = pkg, order
			if i == 0 {
				version = m[2]
			}
		}
	}
	for i, pkg := range files {
		if len(pkg.SHA) != 64 {
			return nil, "", fmt.Errorf("官方仓库缺少 %s 包或 SHA-256", rpmNames[i])
		}
	}
	return files, version, nil
}

func repoGet(ctx context.Context, client *http.Client, url, etag, sha string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("连接软件仓库失败 [%s]", filepath.Base(url))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && etag != "" {
		return nil, etag, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%s 下载失败 HTTP %d", filepath.Base(url), resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		return nil, "", errors.New("官方仓库文件读取失败或超出大小限制")
	}
	if sha != "" && fmt.Sprintf("%x", sha256.Sum256(b)) != sha {
		return nil, "", fmt.Errorf("%s 的 SHA-256 校验失败", filepath.Base(url))
	}
	return b, resp.Header.Get("ETag"), nil
}

func repoIndex(ctx context.Context, client *http.Client, base, etag string, limit int64) ([]byte, string, error) {
	data, tag, err := repoGet(ctx, client, base+"repodata/repomd.xml", etag, "", 1<<20)
	if err != nil || data == nil {
		return nil, tag, err
	}
	var index struct {
		Files []repoFile `xml:"data"`
	}
	if err = xml.Unmarshal(data, &index); err != nil {
		return nil, "", err
	}
	for _, file := range index.Files {
		if file.Type == "primary" && len(file.SHA) == 64 && file.Location.Path == "repodata/"+file.SHA+"-primary.xml.gz" {
			b, _, err := repoGet(ctx, client, base+file.Location.Path, "", file.SHA, limit)
			return b, tag, err
		}
	}
	return nil, "", errors.New("软件仓库索引格式不匹配")
}

// Only fetch BaseOS metadata when building a new OpenResty archive.
var runtimeRPM = regexp.MustCompile(`^Packages/[gl]/(glibc|libgcc|libxcrypt)-([0-9.]+)-([0-9]+)\.el9(?:_([0-9]+))?(?:\.([0-9]+))?\.(x86_64|aarch64)\.rpm$`)

func runtimeRPMs(index []byte, cpu string) ([]repoFile, error) {
	packages, err := readRPMs(index, 256<<20)
	if err != nil {
		return nil, err
	}
	names := []string{"glibc", "libgcc", "libxcrypt"}
	files := make([]repoFile, len(names))
	best := make([][]int, len(names))
	for _, pkg := range packages {
		m := runtimeRPM.FindStringSubmatch(pkg.Location.Path)
		if m == nil || m[6] != cpu {
			continue
		}
		i := slices.Index(names, m[1])
		order := versionNumbers(strings.Join(m[2:6], "."))
		if slices.Compare(order, best[i]) > 0 {
			files[i], best[i] = pkg, order
		}
	}
	for i, pkg := range files {
		if len(pkg.SHA) != 64 {
			return nil, fmt.Errorf("Rocky Linux 9 仓库缺少 %s 或 SHA-256", names[i])
		}
	}
	return files, nil
}

func downloadRPMs(ctx context.Context, client *http.Client, base string, files []repoFile, key []byte, z *zip.Writer) error {
	for _, pkg := range files {
		b, _, err := repoGet(ctx, client, base+pkg.Location.Path, "", pkg.SHA, maxNginxPackageBytes)
		if err != nil {
			return err
		}
		name := filepath.Base(pkg.Location.Path)
		if err = appendRPM(z, name, b, key); err != nil {
			return fmt.Errorf("%s 验签或打包失败: %w", name, err)
		}
	}
	return nil
}

func cacheOpenResty(ctx context.Context, client *http.Client, base, dir, name, arch string, files []repoFile) error {
	tmp, err := os.MkdirTemp(dir, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cpu := filepath.Base(base)
	osBase := "https://mirrors.cloud.tencent.com/rocky/9/BaseOS/" + cpu + "/os/"
	// Rocky 9 BaseOS for aarch64 exceeds 16 MiB compressed.
	index, _, err := repoIndex(ctx, client, osBase, "", 32<<20)
	if err != nil {
		return err
	}
	deps, err := runtimeRPMs(index, cpu)
	if err != nil {
		return err
	}
	src := filepath.Join(tmp, "bundle.zip")
	out, err := os.Create(src)
	if err != nil {
		return err
	}
	sum, err := writeBundle(out, func(z *zip.Writer) error {
		if err := downloadRPMs(ctx, client, base, files, openRestyKey, z); err != nil {
			return err
		}
		return downloadRPMs(ctx, client, osBase, deps, rockyKey, z)
	})
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.WriteFile(src+".sha256", []byte(sum+"\n"), 0600); err != nil {
		return err
	}
	if err = validateOpenResty(src, arch); err != nil {
		return err
	}
	dest := filepath.Join(dir, name)
	if err = os.Rename(src+".sha256", dest+".sha256"); err != nil {
		return err
	}
	return os.Rename(src, dest)
}

func validateOpenResty(path, arch string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() > maxNginxPackageBytes {
		return errors.New("OpenResty 安装包过大")
	}
	return checkNginxBinary(f, info.Size(), arch, true)
}
