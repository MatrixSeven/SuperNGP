package master

import (
	"compress/gzip"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
)

const jsonGzipMinSize = 1024

func send(w http.ResponseWriter, r *http.Request, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		log.Printf("master: %s %s encode response: %v", r.Method, r.URL.Path, err)
		status = http.StatusInternalServerError
		body = []byte(`{"error":"服务器内部错误"}`)
	}
	writeJSONResponse(w, r, status, append(body, '\n'))
}

func jsonVaryEncoding(headers http.Header, body []byte) {
	if len(body) >= jsonGzipMinSize {
		headers.Add("Vary", "Accept-Encoding")
	}
}

func writeJSONResponse(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	headers := w.Header()
	headers.Set("Content-Type", "application/json; charset=utf-8")
	jsonVaryEncoding(headers, body)
	compress := len(body) >= jsonGzipMinSize && acceptsJSONGzip(strings.Join(r.Header.Values("Accept-Encoding"), ","))
	if compress {
		headers.Del("Content-Length")
		headers.Set("Content-Encoding", "gzip")
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	if compress {
		writer := gzip.NewWriter(w)
		_, _ = writer.Write(body)
		_ = writer.Close()
		return
	}
	_, _ = w.Write(body)
}

func acceptsJSONGzip(value string) bool {
	wildcard := false
	for item := range strings.SplitSeq(value, ",") {
		coding, params, weighted := strings.Cut(strings.TrimSpace(item), ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding != "gzip" && coding != "*" {
			continue
		}
		allowed := true
		if weighted {
			key, weight, ok := strings.Cut(strings.TrimSpace(params), "=")
			q, err := strconv.ParseFloat(strings.TrimSpace(weight), 64)
			allowed = ok && strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
		}
		if coding == "gzip" {
			return allowed
		}
		wildcard = allowed
	}
	return wildcard
}
