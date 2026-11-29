package mak

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/headers"
	"github.com/dotvezz/mak-cache/responses"
)

func (m *Middleware) fwdUpstream(w http.ResponseWriter, r *http.Request, next http.Handler) (e *cache.Entry, err error) {
	e = new(cache.Entry)

	buf := bytes.NewBuffer(make([]byte, 0, 1024))
	rec := caddyhttp.NewResponseRecorder(w, buf, m.shouldBuffer)

	next.ServeHTTP(rec, r)

	if !rec.Buffered() {
		return nil, errNotBuffered
	}

	e.FromResponse(rec)

	return e, err
}

func (m *Middleware) backgroundRefresh(req *http.Request, meta *cache.Metadata, entry *cache.Entry, cacheStatus *headers.CacheStatus, requestTime time.Time, next http.Handler) {
	// After a request has been handled, it's likely that its context is canceled outside of our control. For example,
	// if a parent/outer handler in the middleware stack has a deferred timeout cancel.
	// Since we're running this in the background, that cancel would be a problem, so we'll just ignore it here.
	newCtx := context.WithoutCancel(req.Context())
	req = req.WithContext(newCtx)

	go func() {
		// Since we removed the cancel above, we want to ensure we have a timeout
		ctx, cancel := context.WithTimeout(req.Context(), m.Refresh.ResolveRefreshTimeout())
		defer cancel()
		req = req.WithContext(ctx)

		noop := responses.NoopWriter{}

		_ = m.revalidate(noop, req, meta, entry, cacheStatus, requestTime, next)
	}()
}

func (m *Middleware) processResponseHeaders(reqH, respH http.Header, md *cache.Metadata, status int) (cacheable bool) {
	// Handle the Cache-Control header, set metadata and cacheability
	var respCC headers.CacheControl
	if !m.Config.Headers.OverrideOriginCacheControl {
		if cc := respH.Values("Cache-Control"); len(cc) > 0 {
			respCC = headers.CacheControl{}
			// Only load the most-recent (last in the slice) Cache-Control header
			err := respCC.FromString(cc[len(cc)-1])
			if err == nil {
				// Only load Cache-Control into the metadata if we were able to successfully parse it
				md.CacheControl = respCC.Directives()
			}

			if respCC.SMaxAge != nil {
				md.Expires = now().Add(*respCC.SMaxAge)
			} else if respCC.MaxAge != nil {
				md.Expires = now().Add(*respCC.MaxAge)
			}

			return respCC.Cacheable(true)
		}

		// Only allow storing authorized requests if explicitly allowed in response Cache-Control
		// RFC 9211 Sec 3.5
		if reqH.Get("Authorization") != "" && !respCC.MustRevalidate && !respCC.Public && respCC.SMaxAge == nil {
			return false
		}
	}

	// Handle Expires header, set metadata, and set not cacheable if invalid
	if exps := respH.Get("Expires"); exps != "" {
		expires := headers.Expires{}
		err := expires.FromString(exps)
		if err == nil {
			md.Expires = time.Time(expires)
		} else {
			return false
		}
	}

	// Set Eviction timeline
	md.Evict = md.Expires
	if respCC.MaxStale != nil {
		md.Evict = md.Evict.Add(*respCC.MaxStale)
	} else {
		md.Evict = md.Evict.Add(m.Config.Timing.MaxStale)
	}

	// Not cacheable if Vary contains "*"
	vary := headers.Vary{}
	vary.FromHeaders(respH.Values("Vary"))
	md.Vary = vary.ValsWithout(m.Headers.IgnoreVary)
	if slices.Contains(md.Vary, "*") {
		return false
	}

	switch status {
	// From RFC 9110 15.1 - Heuristically Cacheable Statuses
	case 200, 203, 204, 206, 300, 301, 308, 404, 405, 410, 414, 501:
		return true
	}

	if t, ok := m.StatusTimings[status]; ok {
		md.Expires = now().Add(t.TTL)
		return true
	}

	return false
}

func (m *Middleware) setEtag(resp http.ResponseWriter, entry *cache.Entry) {
	if etag := resp.Header().Get("ETag"); etag != "" {
		// Get the etag header from upstream
		entry.ETag = etag
	} else {
		if etagHeader := entry.GetHeader("ETag"); len(etagHeader) > 0 {
			entry.ETag = etagHeader[0]
		} else {
			entry.ETag = cache.GenerateEtag(entry, m.ETag)
		}
		resp.Header().Set("ETag", entry.ETag)
	}
}

type fwdResult struct {
	stored bool
	entry  *cache.Entry
}

func (m *Middleware) singleFlightFwd(r, rc *http.Request, w http.ResponseWriter, next http.Handler, requestTime time.Time, key string) func() (any, error) {
	return func() (any, error) {
		var res fwdResult
		newCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), m.Forward.ResolveForwardTimeout())
		defer cancel()
		r2 := r.WithContext(newCtx)
		entry, err := m.fwdUpstream(w, r2, next)

		if err != nil {
			return res, err
		}

		md := cache.Metadata{
			Date:    requestTime,
			Expires: requestTime.Add(m.Timing.TTL), // Default, may be overridden in m.processResponseHeaders
		}

		cacheable := m.processResponseHeaders(rc.Header, w.Header(), &md, entry.Status)

		// Setting metadata after processResponseHeaders because of side-effects in there.
		// TODO: Clean that up
		entry.Metadata = md

		if cacheable {
			if !m.ETag.Disable {
				m.setEtag(w, entry)
			}

			keyWithVary := cache.GenerateKey(rc, m.Key, md.Vary)
			md.Linked = append(md.Linked, keyWithVary)
			res.stored = m.setEntry(newCtx, keyWithVary, entry) == nil
			err = nil
		}
		res.entry = entry

		// Set metadata regardless of entry storeability/cacheability
		_ = m.setMetadata(newCtx, key, &md)

		return res, err
	}
}

func (m *Middleware) forward(
	w http.ResponseWriter,
	r *http.Request,
	cacheStatus *headers.CacheStatus,
	reqCacheControl headers.CacheControl,
	requestTime time.Time,
	next http.Handler,
	entry *cache.Entry,
) error {
	// Even if we're handling a conditional request, if we're forwarding then we want to attempt to cache the full
	// response instead of just passing the possible 304 down.
	r.Header.Del("If-None-Match")
	r.Header.Del("If-Modified-Since")

	// We're holding on to a clone of the request because we may need to reuse it, for example if the origin
	// response has a Vary header and we need to regenerate a key.
	// Because we're living in a middleware, and upstream handlers may mutate the request, the original value of r
	// is not safe for reuse.
	rc := r.Clone(r.Context())
	oneShot := responses.NewOneShot(w)

	var err error
	var respE *cache.Entry

	doCh := m.fwdSingleflight.DoChan(cacheStatus.Key, m.singleFlightFwd(r, rc, oneShot, next, requestTime, cacheStatus.Key))

	select {
	case <-r.Context().Done():
		oneShot.WriteHeader(http.StatusGatewayTimeout)
		return nil
	case res := <-doCh:
		err = res.Err

		cacheStatus.Stored = res.Val.(fwdResult).stored
		respE = res.Val.(fwdResult).entry

		if cacheStatus.Stored && respE != nil {
			cacheStatus.TTL = respE.Expires.Sub(requestTime)
		}
		cacheStatus.Collapsed = res.Shared
	}

	if respE != nil && respE.Vary != nil {
		// If the response has a Vary header, we need to generate a new key with that incorporated
		// For now, we're retrying the request with the new key.
		// TODO: Avoid retrying the request if we already have a compatible response
		r = rc.Clone(r.Context())
		cacheStatus.Key = cache.GenerateKey(r, m.Key, respE.Vary)
		doCh = m.fwdSingleflight.DoChan(cacheStatus.Key, m.singleFlightFwd(r, rc, oneShot, next, requestTime, cacheStatus.Key))

		select {
		case <-r.Context().Done():
			oneShot.WriteHeader(http.StatusGatewayTimeout)
			return nil
		case res := <-doCh:
			err = res.Err

			cacheStatus.Stored = res.Val.(fwdResult).stored
			respE = res.Val.(fwdResult).entry

			if cacheStatus.Stored && respE != nil {
				cacheStatus.TTL = respE.Expires.Sub(requestTime)
			}
			cacheStatus.Collapsed = res.Shared
		}
	}

	if entry != nil && respE != nil && isStaleEligibleErrorStatus(respE.Status) {
		respCC := headers.CacheControl{}
		// We're not really concerned with the errors here.
		_ = respCC.FromDirectives(entry.CacheControl)

		// When we're getting an error from upstream, and it's eligible under stale-if-error config or directives,
		// replace the new entry with the cached/stale one
		switch {
		case respCC.StaleIfError != nil && entry.Expires.Add(*respCC.StaleIfError).After(requestTime),
			!m.Config.Headers.OverrideClientCacheControl && reqCacheControl.StaleIfError != nil && entry.Expires.Add(*reqCacheControl.StaleIfError).After(requestTime),
			m.Config.Headers.OverrideClientCacheControl && entry.Expires.Add(m.Config.Timing.StaleIfError).After(requestTime):
			respE = entry
			oneShot.Reset()
		}
	}

	if err != nil {
		oneShot.Header().Set("Cache-Status", cacheStatus.String())
		_ = oneShot.Fire()
		if !errors.Is(err, errNotBuffered) {
			cacheStatus.FwdStatus = oneShot.Status()
			return err
		}
		return nil
	}

	oneShot.WriteHeader(respE.Status)

	_, err = oneShot.Write(respE.Body)
	cacheStatus.FwdStatus = respE.Status
	w.Header().Set("Cache-Status", cacheStatus.String())
	if err != nil {
		m.Error("forward",
			slog.String("description", "error writing response body"),
			slog.String("err", err.Error()),
		)
	}

	err = oneShot.Fire()
	return err
}

func isStaleEligibleErrorStatus(status int) bool {
	switch status {
	// From RFC 5861 Section 4:
	// "an error is any situation that would result in a 500, 502, 503, or 504 HTTP response status code"
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
