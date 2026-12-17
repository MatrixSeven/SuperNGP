package master

import (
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
	"os/exec"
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

//go:embed openresty-bundle.sh
var openRestyBundle string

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

func latestRPMs(index []byte, cpu string) ([]repoFile, string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(index))
	if err != nil {
		return nil, "", err
	}
	defer gz.Close()
	var metadata struct {
		Packages []repoFile `xml:"package"`
	}
	if err = xml.NewDecoder(io.LimitReader(gz, 8<<20)).Decode(&metadata); err != nil {
		return nil, "", err
	}
	files := make([]repoFile, len(rpmNames))
	best := make([][]int, len(files))
	version := ""
	for _, pkg := range metadata.Packages {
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
		return nil, "", fmt.Errorf("连接 OpenResty 官方仓库失败 [%s]", filepath.Base(url))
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

func repoIndex(ctx context.Context, client *http.Client, base, etag string) ([]byte, string, error) {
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
			b, _, err := repoGet(ctx, client, base+file.Location.Path, "", file.SHA, 2<<20)
			return b, tag, err
		}
	}
	return nil, "", errors.New("OpenResty 官方仓库索引格式不匹配")
}

func cacheOpenResty(ctx context.Context, client *http.Client, base, dir, name, arch string, files []repoFile) error {
	tmp, err := os.MkdirTemp(dir, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = os.WriteFile(filepath.Join(tmp, "openresty-el9.asc"), openRestyKey, 0600); err != nil {
		return err
	}
	for _, tool := range []string{"bash", "rpm", "rpmkeys", "rpm2cpio", "cpio", "zip"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("Master 缺少 %s，无法验签和打包", tool)
		}
	}
	for _, pkg := range files {
		b, _, err := repoGet(ctx, client, base+pkg.Location.Path, "", pkg.SHA, maxNginxPackageBytes)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(tmp, pkg.Location.Path), b, 0600); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "bash", "-c", openRestyBundle)
	cmd.Dir = tmp
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("OpenResty RPM 验签或打包失败 (%v) %.240s", err, bytes.TrimSpace(out))
	}
	src := filepath.Join(tmp, "bundle", "bundle.zip")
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
