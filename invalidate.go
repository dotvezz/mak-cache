package mak

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/dotvezz/mak-cache/headers"
)

const methodPurge = "PURGE"

var purgeForbidden = PurgeResponse{
	HTTP:   http.StatusForbidden,
	Status: http.StatusText(http.StatusForbidden),
}

func (m *Middleware) handleAndInvalidate(w http.ResponseWriter, r *http.Request, cacheStatus *headers.CacheStatus, next http.Handler) {
	if r.Method == methodPurge {
		m.handlePurge(w, r, cacheStatus.Key)
		return
	}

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

		if md, found := m.getMetadata(r.Context(), cacheStatus.Key); found && md != nil {
			md.NeedsRevalidation = true
			_ = m.updateMetadata(r.Context(), cacheStatus.Key, md)
		}
	}
}

type PurgeResponse struct {
	HTTP   int    `json:"HTTP"`
	Status string `json:"status"`
	Key    string `json:"key"`
}

func respondToPurge(w http.ResponseWriter, resp PurgeResponse) {
	w.Header().Add("Content-Type", "application/json")
	w.WriteHeader(resp.HTTP)
	_ = json.NewEncoder(w).Encode(resp)
}

func (m *Middleware) handlePurge(w http.ResponseWriter, r *http.Request, k string) {
	resp := purgeForbidden
	resp.Key = k

	if !m.Purge.Enable {
		respondToPurge(w, resp)
		return
	}

	var ok bool
	var err error
	for _, allow := range m.Purge.AllowFuncs {
		ok, err = allow(r)
		if err != nil {
			m.Logger.Error("error evaluating purge allow function", slog.String("error", err.Error()))
			continue
		}
		if ok {
			break
		}
	}

	if !ok && len(m.Purge.AllowFuncs) > 0 {
		respondToPurge(w, resp)
		return
	}

	if md, found := m.getMetadata(r.Context(), k); found && md != nil {
		md.NeedsRevalidation = true
		_ = m.updateMetadata(r.Context(), k, md)
		resp.Status = "purged"
		resp.HTTP = http.StatusOK
	} else {
		resp.Status = http.StatusText(http.StatusNotFound)
		resp.HTTP = http.StatusNotFound
	}

	respondToPurge(w, resp)
}
