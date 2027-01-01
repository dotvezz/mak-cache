package mak

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/headers"
	"github.com/dotvezz/mak-cache/responses"
)

type revalidateRes struct {
	notModified, collapsed, stored bool
	entry                          *cache.Entry
	ttl                            time.Duration
	fwdStatus                      int
}

func (m *Middleware) revalidateSingleFlight(r, rc *http.Request, next http.Handler, requestTime time.Time, metadata *cache.Metadata, entry *cache.Entry, key string) (result revalidateRes) {
	doCh := m.revalidateSingleFlightGroup.DoChan(key, m.revalidateSingleFlightCallback(r, rc, next, key, requestTime, metadata, entry))

	select {
	case <-r.Context().Done():
		return
	case res := <-doCh:
		callbackRes := res.Val.(revalidateCallbackRes)
		result.notModified = callbackRes.notModified
		result.stored = callbackRes.stored
		result.collapsed = res.Shared
		result.fwdStatus = callbackRes.fwdStatus
		result.entry = callbackRes.entry

		if result.stored && result.entry != nil {
			result.ttl = result.entry.Expires.Sub(requestTime)
		}
	}

	return result
}

type revalidateCallbackRes struct {
	notModified, stored bool
	entry               *cache.Entry
	fwdStatus           int
}

func (m *Middleware) revalidateSingleFlightCallback(r, rClone *http.Request, next http.Handler, key string, requestTime time.Time, meta *cache.Metadata, entry *cache.Entry) func() (any, error) {
	return func() (_ any, err error) {
		ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defer cancel()

		ifNoneMatch := headers.IfNoneMatch{}
		ifNoneMatch.FromHeaders(r.Header["If-None-Match"])
		if ifNoneMatch.Empty() && entry.ETag != "" {
			ifNoneMatch.FromHeaders([]string{entry.ETag})
		}

		r2 := r.WithContext(ctx)
		if r2.Header == nil {
			r2.Header = make(http.Header)
		}
		if !ifNoneMatch.Empty() {
			r2.Header.Set("If-None-Match", ifNoneMatch.String())
		}
		rec := responses.NewRecorder()
		res := revalidateCallbackRes{}

		next.ServeHTTP(rec, r2)
		if rec.Status() == http.StatusNotModified {
			res.notModified = true
			cacheable := m.processResponse(r.Header, rClone.Header, meta, entry.Status)
			if !cacheable {
				return res, nil
			}

			meta.Date = requestTime
			meta.NeedsRevalidation = false
			err = m.updateMetadata(r.Context(), key, meta)
			if err != nil {
				m.Logger.Error("failed to update metadata", slog.String("key", key), slog.String("error", err.Error()))
			}

			entry.Date = requestTime
			entry.Expires = requestTime.Add(m.Timing.TTL)
			entry.Metadata = *meta
			err = m.updateEntry(r.Context(), key, entry)
			if err != nil {
				m.Logger.Error("failed to update entry", slog.String("key", key), slog.String("error", err.Error()))
			}
			res.stored = err == nil
			res.entry = entry
			return res, nil
		}

		entry.FromResponse(rec)

		meta.Date = requestTime
		cacheable := m.processResponse(r.Header, rClone.Header, meta, entry.Status)

		entry.Metadata = *meta
		if cacheable {
			if !m.ETag.Disable {
				m.setEtag(rec, entry)
			}

			// When storing/updating the entry, we always want its key to incorporate vary headers.
			keygen := cache.NewKeygen(rClone, &m.Config).WithVary(meta.Vary)

			if m.Groups.Enabled() {
				gds, gss := m.getEntryGroupData(r2, entry)
				meta.CacheGroups = gss
				keygen.WithGroups(gds)
			}
			err = m.updateEntry(r.Context(), keygen.String(), entry)
			if err != nil {
				m.Logger.Error("failed to update entry", slog.String("key", keygen.String()), slog.String("error", err.Error()))
			}
			res.stored = err == nil
		}

		meta.NeedsRevalidation = false

		err = m.setMetadata(r.Context(), cache.NewKeygen(rClone, &m.Config).String(), meta)
		if err != nil {
			m.Logger.Error("failed to update metadata", slog.String("key", key), slog.String("error", err.Error()))
		}

		res.entry = entry
		return res, nil
	}
}

func (m *Middleware) revalidate(w http.ResponseWriter, r *http.Request, meta *cache.Metadata, entry *cache.Entry, cacheStatus *headers.CacheStatus, requestTime time.Time, next http.Handler) (err error) {
	// We're holding on to a clone of the original request because we may need to reuse it, for example if the origin
	// response has a Vary header.
	// Because we're living in middleware, and upstream handlers may mutate the request, the original value of r
	// is not safe for reuse.
	rClone := r.Clone(r.Context())

	res := m.revalidateSingleFlight(r, rClone, next, requestTime, meta, entry, cacheStatus.Key)

	cacheStatus.Collapsed = res.collapsed
	cacheStatus.Stored = res.stored
	cacheStatus.TTL = res.ttl
	cacheStatus.FwdStatus = res.fwdStatus

	return m.replyWithEntry(w, cacheStatus, requestTime, res.entry)
}
