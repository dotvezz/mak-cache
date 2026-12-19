package mak

import (
	"net/http"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/dotvezz/mak-cache/headers"
)

func (m *Middleware) handleAndInvalidate(w http.ResponseWriter, r *http.Request, cacheStatus *headers.CacheStatus, next http.Handler) {
	w.Header().Add("Cache-Status", cacheStatus.String())

	// Record the headers/status, but don't buffer the response.
	rec := caddyhttp.NewResponseRecorder(w, nil, func(int, http.Header) bool { return false })
	next.ServeHTTP(rec, r)

	if rec.Status() >= 200 && rec.Status() < 400 {
		if m.Groups.Enabled() {
			ss := getGroupsToInvalidate(rec.Header())
			for _, s := range ss {
				_ = m.invalidateGroup(r.Context(), getOriginString(r), s)
			}
		}

		if md, found, _ := m.getMetadata(r.Context(), cacheStatus.Key); found && md != nil {
			md.NeedsRevalidation = true
			_ = m.updateMetadata(r.Context(), cacheStatus.Key, md)
		}
	}
}
