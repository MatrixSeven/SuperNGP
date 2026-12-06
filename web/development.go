//go:build !webui

package web

import "net/http"

func Handler() http.Handler {
	return http.FileServer(http.Dir("web/dist"))
}
