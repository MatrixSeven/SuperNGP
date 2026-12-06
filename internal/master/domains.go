package master

import (
	"context"
	"database/sql"

	"net/http"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/certificates"
)

type domainAccount struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Provider       string                   `json:"provider"`
	Credentials    map[string]string        `json:"credentials,omitempty"`
	HasCredentials bool                     `json:"hasCredentials"`
	Records        []certificates.DNSRecord `json:"records,omitempty"`
	RefreshedAt    time.Time                `json:"refreshedAt"`
}

func (d domainAccount) view() domainAccount {
	d.HasCredentials = len(d.Credentials) > 0
	d.Credentials = nil
	return d
}
func credentialsOK(provider string, c map[string]string) bool {
	switch provider {
	case "alidns":
		return c["accessKeyId"] != "" && c["accessKeySecret"] != ""
	case "tencentcloud":
		return c["secretId"] != "" && c["secretKey"] != ""
	}
	return false
}
func (s *Server) dnsRoutes() {
	s.route("GET /api/domains", true, func(http.ResponseWriter, *http.Request) (any, error) {
		ds, e := list[domainAccount](s.db, "domain")
		for i := range ds {
			ds[i] = ds[i].view()
		}
		return ds, e
	})
	s.route("POST /api/domains", true, s.saveDomain)
	s.route("PUT /api/domains/{id}", true, s.saveDomain)
	s.route("GET /api/domains/{id}/records", true, s.domainRecords)
	s.route("POST /api/domains/{id}/records", true, s.mutateDNS)
	s.route("DELETE /api/domains/{id}/records/{recordId}", true, s.mutateDNS)
}
func (s *Server) saveDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input domainAccount
	if e := read(r, &input); e != nil {
		return nil, e
	}
	input.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(input.Name), "."))
	if !domainOK(input.Name, false) {
		return nil, problem(400, "解析区名称无效")
	}
	s.dnsMu.Lock()
	defer s.dnsMu.Unlock()
	err := transaction(s.db, func(tx *sql.Tx) error {
		if key := r.PathValue("id"); key != "" {
			old, e := load[domainAccount](tx, "domain", key)
			if e != nil {
				return e
			}
			input.ID = key
			if old.Provider == input.Provider && old.Name == input.Name {
				input.Records, input.RefreshedAt = old.Records, old.RefreshedAt
				if len(input.Credentials) == 0 {
					input.Credentials = old.Credentials
				}
			} else {
				input.Records = nil
				input.RefreshedAt = time.Time{}
			}
		} else {
			input.ID = id()
			input.Records = nil
			input.RefreshedAt = time.Time{}
		}
		if !credentialsOK(input.Provider, input.Credentials) {
			return problem(400, "解析服务商凭据不完整")
		}
		return put(tx, "domain", input.ID, input)
	})
	return input.view(), err
}
func (s *Server) domainRecords(_ http.ResponseWriter, r *http.Request) (any, error) {
	refresh := r.URL.Query().Get("refresh") == "1"
	if refresh {
		s.dnsMu.Lock()
		defer s.dnsMu.Unlock()
	}
	d, e := load[domainAccount](s.db, "domain", r.PathValue("id"))
	if e != nil {
		return nil, e
	}
	if refresh {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		records, e := certificates.ListDNS(ctx, d.Provider, d.Credentials, d.Name)
		if e != nil {
			return nil, problem(502, "DNS 查询失败：%s", scrubSecrets(e.Error(), d.Credentials))
		}
		d.Records, d.RefreshedAt = records, time.Now().UTC()
		if e = put(s.db, "domain", d.ID, d); e != nil {
			return nil, e
		}
	}
	if d.Records == nil {
		d.Records = []certificates.DNSRecord{}
	}
	return d.Records, nil
}
func (s *Server) mutateDNS(_ http.ResponseWriter, r *http.Request) (any, error) {
	s.dnsMu.Lock()
	defer s.dnsMu.Unlock()
	d, e := load[domainAccount](s.db, "domain", r.PathValue("id"))
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if r.Method == "DELETE" {
		recordID := r.PathValue("recordId")
		records, err := certificates.ListDNS(ctx, d.Provider, d.Credentials, d.Name)
		if err != nil {
			return nil, problem(502, "DNS 查询失败：%s", scrubSecrets(err.Error(), d.Credentials))
		}
		i := slices.IndexFunc(records, func(x certificates.DNSRecord) bool { return x.ID == recordID })
		if i < 0 {
			return nil, sql.ErrNoRows
		}
		if !businessType(records[i].Type) {
			return nil, problem(400, "只可修改业务 A、AAAA 和 CNAME 记录")
		}
		if e = certificates.DeleteDNS(ctx, d.Provider, d.Credentials, records[i]); e != nil {
			return nil, problem(502, "DNS 删除失败：%s", scrubSecrets(e.Error(), d.Credentials))
		}
		d.Records = slices.Delete(records, i, i+1)
		d.RefreshedAt = time.Now().UTC()
		return ok(), put(s.db, "domain", d.ID, d)
	}
	var record certificates.DNSRecord
	if e = read(r, &record); e != nil {
		return nil, e
	}
	record.Zone = d.Name
	record.Type = strings.ToUpper(record.Type)
	if !businessType(record.Type) {
		return nil, problem(400, "业务记录支持 A、AAAA 和 CNAME")
	}
	// Existing challenge TXT records can never be replaced through the business API.
	if record.ID != "" {
		all, err := certificates.ListDNS(ctx, d.Provider, d.Credentials, d.Name)
		if err != nil {
			return nil, problem(502, "DNS 查询失败：%s", scrubSecrets(err.Error(), d.Credentials))
		}
		i := slices.IndexFunc(all, func(x certificates.DNSRecord) bool { return x.ID == record.ID })
		if i < 0 {
			return nil, sql.ErrNoRows
		}
		if !businessType(all[i].Type) {
			return nil, problem(400, "不允许改写验证或系统记录")
		}
	}
	rec, e := certificates.ApplyDNS(ctx, d.Provider, d.Credentials, record)
	if e != nil {
		return nil, problem(502, "DNS 写入失败：%s", scrubSecrets(e.Error(), d.Credentials))
	}
	d.Records = slices.DeleteFunc(d.Records, func(x certificates.DNSRecord) bool { return x.ID == rec.ID })
	d.Records = append(d.Records, rec)
	if e = put(s.db, "domain", d.ID, d); e != nil {
		return nil, e
	}
	all, err := certificates.ListDNS(ctx, d.Provider, d.Credentials, d.Name)
	if err != nil {
		return nil, problem(502, "记录 %s 已写入，回读失败：%s", rec.ID, scrubSecrets(err.Error(), d.Credentials))
	}
	i := slices.IndexFunc(all, func(x certificates.DNSRecord) bool { return x.ID == rec.ID })
	if i < 0 {
		return nil, problem(502, "记录 %s 已写入，服务商尚未返回此记录", rec.ID)
	}
	d.Records, d.RefreshedAt = all, time.Now().UTC()
	if err = put(s.db, "domain", d.ID, d); err != nil {
		return nil, err
	}
	if all[i].Type != rec.Type || !strings.EqualFold(strings.TrimSuffix(all[i].Value, "."), strings.TrimSuffix(rec.Value, ".")) {
		return nil, problem(502, "服务商返回的值与目标记录不一致")
	}
	return all[i], nil
}
func businessType(kind string) bool { return kind == "A" || kind == "AAAA" || kind == "CNAME" }
