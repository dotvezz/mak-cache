package mak

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/responses"
)

type fwdResult struct {
	stored, collapsed bool
	entry             *cache.Entry
	ttl               time.Duration
}

func (m *Middleware) forwardSingleFlight(r, rc *http.Request, next http.Handler, requestTime time.Time, metadata *cache.Metadata, key string) (result fwdResult) {
	doCh := m.fwdSingleflightGroup.DoChan(key, m.forwardSingleFlightCallback(r, rc, next, metadata, key))

	select {
	case <-r.Context().Done():
		return
	case res := <-doCh:
		result.stored = res.Val.(fwdCallbackResult).stored
		result.entry = res.Val.(fwdCallbackResult).entry
		result.collapsed = res.Shared

		if result.stored && result.entry != nil {
			result.ttl = result.entry.Expires.Sub(requestTime)
		}
	}

	return
}

type fwdCallbackResult struct {
	stored bool
	entry  *cache.Entry
}

func (m *Middleware) forwardSingleFlightCallback(r, rc *http.Request, next http.Handler, md *cache.Metadata, key string) func() (any, error) {
	return func() (any, error) {
		newCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), m.Forward.ResolveForwardTimeout())
		defer cancel()

		r2 := r.WithContext(newCtx)
		rec := responses.NewRecorder()

		var res fwdCallbackResult
		entry := m.fwdUpstream(rec, r2, next)

		md.Lock()
		cacheable := m.processResponse(rc.Header, rec.Header(), md, entry.Status)

		// Setting metadata after processResponse because of side-effects in there.
		entry.Metadata = *md

		if cacheable {
			if !m.ETag.Disable {
				m.setEtag(rec, entry)
			}

			// When storing/updating the entry, we always want its key to incorporate vary headers.
			keygen := cache.NewKeygen(rc, &m.Config).WithVary(md.Vary)

			if m.Groups.Enabled() {
				gds, gss := m.getEntryGroupData(r2, entry)
				md.CacheGroups = gss
				keygen.WithGroups(gds)
			}

			err := m.updateEntry(r.Context(), keygen.String(), entry)
			if err != nil {
				m.Logger.Error("failed to update entry", slog.String("key", keygen.String()), slog.String("error", err.Error()))
			}
			res.stored = err == nil
		}
		res.entry = entry
		md.Unlock()

		// Set metadata regardless of entry storeability/cacheability
		_ = m.setMetadata(newCtx, key, md)

		return res, nil
	}
}
