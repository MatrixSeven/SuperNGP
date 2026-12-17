package worker

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"super-ngp/internal/protocol"
)

// Reuse the immutable file across revisions; normal revision cleanup owns it.
func (r *Runtime) prepareNetworks(s protocol.Snapshot, dir string) error {
	seen := map[string]bool{}
	for _, site := range s.Sites {
		if !site.Enabled || site.Protection == nil {
			continue
		}
		for _, ref := range site.Protection.Lists {
			if seen[ref.Digest] {
				continue
			}
			if !networkDigest.MatchString(ref.Digest) {
				return fmt.Errorf("invalid IP list digest")
			}
			seen[ref.Digest] = true
			name := ref.Digest + ".geo"
			dst := filepath.Join(dir, name)
			if r.state.Current != "" && os.Link(filepath.Join(r.Dir, "revisions", r.state.Current, name), dst) == nil {
				if cached, err := os.Open(dst); err == nil {
					sum := sha256.New()
					_, err = io.Copy(sum, io.LimitReader(cached, 32<<20))
					cached.Close()
					if err == nil && fmt.Sprintf("%x", sum.Sum(nil)) == ref.Digest {
						continue
					}
				}
				_ = os.Remove(dst)
			}
			if r.fetchNetwork == nil {
				return fmt.Errorf("IP 数据集未下载")
			}
			if err := r.fetchNetwork(ref.Digest, dst); err != nil {
				return fmt.Errorf("下载 IP 数据集失败: %w", err)
			}
		}
	}
	return nil
}

func (a *api) fetchNetwork(ctx context.Context, digest, dst string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", a.id.Master+protocol.NetworkFilePath+digest, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.id.Token)
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, sum), io.LimitReader(res.Body, 32<<20))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sum.Sum(nil)) != digest {
		return fmt.Errorf("IP 数据集校验失败")
	}
	return closeErr
}
