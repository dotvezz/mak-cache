package mak

import (
	"net/http"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/headers"
)

func (m *Middleware) handleAndInvalidate(w http.ResponseWriter, r *http.Request, cacheStatus *headers.CacheStatus, next http.Handler) {
	w.Header().Add("Cache-Status", cacheStatus.String())

	// Record the headers/status, but don't buffer the response.
	rec := caddyhttp.NewResponseRecorder(w, nil, func(int, http.Header) bool { return false })
	next.ServeHTTP(rec, r)

	if rec.Status() >= 200 && rec.Status() < 400 {
		var e *cache.Entry
		var found bool

		e, found, _ = m.getEntry(r.Context(), cacheStatus.Key)
		if found && e != nil {
			e.NeedsRevalidation = true
			_ = m.updateEntry(r.Context(), cacheStatus.Key, e)
		}

		if m.Groups.Enabled() {
			ss := getGroupsToInvalidate(rec.Header())
			for _, s := range ss {
				_ = m.invalidateGroup(r.Context(), getOriginString(r), s)
			}
		}

		var md *cache.Metadata
		if md, found, _ = m.getMetadata(r.Context(), cacheStatus.Key); found && md != nil {
			for i := range md.Variants {
				e, found, _ = m.getEntry(r.Context(), md.Variants[i])
				if found && e != nil {
					e.NeedsRevalidation = true
					_ = m.updateEntry(r.Context(), md.Variants[i], e)
				}
			}
		}
	}
}
