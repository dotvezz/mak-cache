package mak

import (
	"context"
	"net/http"
	"time"

	"github.com/dotvezz/mak-cache/cache"
)

type fwdResult struct {
	stored, collapsed bool
	entry             *cache.Entry
	ttl               time.Duration
}

func (m *Middleware) forwardSingleFlight(r, rc *http.Request, w http.ResponseWriter, next http.Handler, requestTime time.Time, metadata *cache.Metadata, key string) (result fwdResult) {
	doCh := m.fwdSingleflightGroup.DoChan(key, m.forwardSingleFlightCallback(r, rc, w, next, metadata, key))

	select {
	case <-r.Context().Done():
		w.WriteHeader(http.StatusGatewayTimeout)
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

func (m *Middleware) forwardSingleFlightCallback(r, rc *http.Request, w http.ResponseWriter, next http.Handler, md *cache.Metadata, key string) func() (any, error) {
	return func() (any, error) {
		var res fwdCallbackResult
		newCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), m.Forward.ResolveForwardTimeout())
		defer cancel()
		r2 := r.WithContext(newCtx)
		entry, err := m.fwdUpstream(w, r2, next)

		if err != nil {
			return res, err
		}

		cacheable := m.processResponseHeaders(rc.Header, w.Header(), md, entry.Status)

		// Setting metadata after processResponseHeaders because of side-effects in there.
		entry.Metadata = *md

		if cacheable {
			if !m.ETag.Disable {
				m.setEtag(w, entry)
			}

			keyWithVary := cache.GenerateKey(r, m.Key, md.Vary)
			md.Lock()
			md.Variants = append(md.Variants, keyWithVary)
			md.Unlock()
			res.stored = m.setEntry(newCtx, keyWithVary, entry) == nil
			err = nil
		}
		res.entry = entry

		// Set metadata regardless of entry storeability/cacheability
		_ = m.setMetadata(newCtx, key, md)

		return res, err
	}
}
