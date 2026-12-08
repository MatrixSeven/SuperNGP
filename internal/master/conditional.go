package master

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Only use conditional responses for authenticated UI read models. Session
// validation happens before the handler, including for a matching validator.
func (s *Server) conditionalRoute(pattern string, fn handler) {
	s.route(pattern, true, func(w http.ResponseWriter, r *http.Request) (any, error) {
		data, err := fn(w, r)
		if err != nil || data == nil {
			return data, err
		}
		return conditionalJSON(w, r, data)
	})
}

func conditionalJSON(w http.ResponseWriter, r *http.Request, data any) (any, error) {
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(body))
	w.Header().Set("ETag", "W/"+tag)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Accept-Encoding")
	for _, header := range r.Header.Values("If-None-Match") {
		for part := range strings.SplitSeq(header, ",") {
			validator := strings.TrimPrefix(strings.TrimSpace(part), "W/")
			if validator == "*" || validator == tag {
				w.WriteHeader(http.StatusNotModified)
				return nil, nil
			}
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if len(body) >= 1024 && acceptsGzip(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(w)
		_, _ = compressed.Write(body)
		_ = compressed.Close()
		return nil, nil
	}
	_, _ = w.Write(body)
	return nil, nil
}
