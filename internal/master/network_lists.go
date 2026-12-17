package master

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"

	"github.com/oschwald/maxminddb-golang/v2"
)

const maxNetworks = 500000

// Ordered inputs only. Merge sibling prefixes as we go so a city MMDB never
// needs to be expanded to a list of individual city networks in memory.
type networks []netip.Prefix

func (n networks) add(p netip.Prefix) networks {
	for len(n) > 0 {
		last := n[len(n)-1]
		if last.Contains(p.Addr()) {
			return n
		}
		if last.Bits() != p.Bits() || p.Bits() <= 0 {
			break
		}
		parent := netip.PrefixFrom(p.Addr(), p.Bits()-1).Masked()
		if !parent.Contains(last.Addr()) {
			break
		}
		n = n[:len(n)-1]
		p = parent
	}
	return append(n, p)
}

func (n networks) file() ([]byte, string, error) { return n.geoFile(false) }

func (n networks) geoFile(blockUnknown bool) ([]byte, string, error) {
	if len(n) == 0 || len(n) > maxNetworks {
		return nil, "", errors.New("未匹配到网段或合并后超过 50 万条，请检查数据来源和地区")
	}
	data := make([]byte, 0, len(n)*24)
	value := " 1;\n"
	if blockUnknown {
		// The shared geo block already defines default 0. Cover both families
		// with /1s and use more specific prefixes for the allowed networks.
		data = append(data, "0.0.0.0/1 1;\n128.0.0.0/1 1;\n::/1 1;\n8000::/1 1;\n"...)
		value = " 0;\n"
	}
	for _, p := range n {
		if p.Bits() == 0 {
			return nil, "", errors.New("不能封禁全部地址")
		}
		data = p.AppendTo(data)
		data = append(data, value...)
	}
	return data, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func parseFeed(r io.Reader) (networks, error) {
	var entries networks
	lr := &io.LimitedReader{R: r, N: 32<<20 + 1}
	scan := bufio.NewScanner(lr)
	for line := 1; scan.Scan(); line++ {
		raw, _, _ := strings.Cut(scan.Text(), "#")
		raw, _, _ = strings.Cut(raw, ";")
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			addr, e := netip.ParseAddr(raw)
			if e != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("第 %d 行不是 IP 或 CIDR", line)
			}
			p = netip.PrefixFrom(addr, addr.BitLen())
		}
		if p.Bits() == 0 || p.Addr().Is4In6() || p.Masked() != p {
			return nil, fmt.Errorf("第 %d 行网段无效", line)
		}
		if len(entries) >= 1000000 {
			return nil, errors.New("订阅源超过 100 万行")
		}
		entries = append(entries, p)
	}
	if scan.Err() != nil || lr.N == 0 {
		return nil, errors.New("订阅读取失败或超过 32 MiB")
	}
	slices.SortFunc(entries, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return a.Bits() - b.Bits()
	})
	out := entries[:0]
	for _, p := range entries {
		out = out.add(p)
	}
	return out, nil
}

// A selector is a country code or country/first subdivision, e.g. CN/Guangdong.
// DB-IP City Lite supplies subdivision names but not always ISO codes.
func regionNetworks(ctx context.Context, db *maxminddb.Reader, regions []string) (networks, error) {
	return selectRegions(ctx, db, regions, false)
}
func selectRegions(ctx context.Context, db *maxminddb.Reader, regions []string, inverse bool) (networks, error) {
	wanted := map[string]bool{}
	subdivisions := false
	for _, s := range regions {
		wanted[strings.ToUpper(strings.TrimSpace(s))] = false
		subdivisions = subdivisions || strings.Contains(s, "/")
	}
	cache := map[uintptr]bool{}
	var out networks
	var row struct {
		Country struct {
			Code string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
		Sub []struct {
			Code  string            `maxminddb:"iso_code"`
			Names map[string]string `maxminddb:"names"`
		} `maxminddb:"subdivisions"`
	}
	for item := range db.Networks() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := item.Err(); err != nil {
			return nil, err
		}
		match, ok := cache[item.Offset()]
		if !ok {
			row.Country.Code = ""
			row.Sub = nil
			var err error
			if subdivisions {
				err = item.Decode(&row)
			} else {
				err = item.DecodePath(&row.Country.Code, "country", "iso_code")
			}
			if err != nil {
				return nil, err
			}
			code := row.Country.Code
			check := func(key string) {
				if _, exists := wanted[key]; exists && code != "" {
					wanted[key] = true
					match = true
				}
			}
			check(code)
			if len(row.Sub) > 0 {
				sub := row.Sub[0]
				for _, v := range []string{sub.Code, sub.Names["en"], sub.Names["zh-CN"]} {
					if v != "" {
						check(code + "/" + strings.ToUpper(v))
					}
				}
			}
			if inverse {
				match = code != "" && !match
			}
			if len(cache) < 500000 {
				cache[item.Offset()] = match
			}
		}
		if match {
			out = out.add(item.Prefix())
			if len(out) > maxNetworks {
				return nil, errors.New("地区网段超过 50 万条，请缩小范围")
			}
		}
	}
	for key, found := range wanted {
		if !found {
			return nil, fmt.Errorf("数据库中未找到地区 %q，请核对代码或一级行政区名称", key)
		}
	}
	return out, nil
}
