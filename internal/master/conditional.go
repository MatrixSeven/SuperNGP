package master

import (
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
	for _, header := range r.Header.Values("If-None-Match") {
		for part := range strings.SplitSeq(header, ",") {
			validator := strings.TrimPrefix(strings.TrimSpace(part), "W/")
			if validator == "*" || validator == tag {
				jsonVaryEncoding(w.Header(), body)
				w.WriteHeader(http.StatusNotModified)
				return nil, nil
			}
		}
	}
	writeJSONResponse(w, r, http.StatusOK, body)
	return nil, nil
}
