package master

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"super-ngp/internal/protocol"
)

const domainNotesKind = "domain-notes"

func loadDomainNotes(db queryer, siteID string) (map[string]string, error) {
	notes, err := load[map[string]string](db, domainNotesKind, siteID)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]string{}, nil
	}
	return notes, err
}

func storeDomainNotes(db queryer, siteID string, notes map[string]string) error {
	if len(notes) > 0 {
		return put(db, domainNotesKind, siteID, notes)
	}
	_, err := db.Exec("DELETE FROM objects WHERE kind=? AND id=?", domainNotesKind, siteID)
	return err
}

func pruneDomainNotes(db queryer, site protocol.Site) error {
	notes, err := loadDomainNotes(db, site.ID)
	if err != nil {
		return err
	}
	count := len(notes)
	maps.DeleteFunc(notes, func(host, _ string) bool { return !slices.Contains(site.Domains, host) })
	if len(notes) == count {
		return nil
	}
	return storeDomainNotes(db, site.ID, notes)
}

func (s *Server) getDomainNotes(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	if _, err := load[protocol.Site](s.db, "site", id); err != nil {
		return nil, err
	}
	return loadDomainNotes(s.db, id)
}

func (s *Server) saveDomainNote(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		Domain string  `json:"domain"`
		Note   *string `json:"note"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if input.Note == nil {
		return nil, problem(400, "请填写备注")
	}
	note := strings.TrimSpace(*input.Note)
	if utf8.RuneCountInString(note) > 240 {
		return nil, problem(400, "备注不能超过 240 个字符")
	}
	domain := protocol.CanonicalHost(input.Domain)
	err := transaction(s.db, func(tx *sql.Tx) error {
		site, err := load[protocol.Site](tx, "site", r.PathValue("id"))
		if err != nil {
			return err
		}
		if !slices.Contains(site.Domains, domain) {
			return problem(404, "该域名不在此服务中")
		}
		notes, err := loadDomainNotes(tx, site.ID)
		if err != nil {
			return err
		}
		if note == "" {
			delete(notes, domain)
		} else {
			notes[domain] = note
		}
		return storeDomainNotes(tx, site.ID, notes)
	})
	return ok(), err
}
