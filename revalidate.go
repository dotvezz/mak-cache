package mak

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/headers"
	"github.com/dotvezz/mak-cache/responses"
)

func (m *Middleware) revalidate(w http.ResponseWriter, r *http.Request, meta *cache.Metadata, entry *cache.Entry, cacheStatus *headers.CacheStatus, requestTime time.Time, next http.Handler) (err error) {
	// We're holding on to a clone of the original request because we may need to reuse it, for example if the origin
	// response has a Vary header.
	// Because we're living in a Caddy handler, and upstream handlers may mutate the request, the original value of r
	// is not safe for reuse.
	rClone := r.Clone(r.Context())

	var notModified any

	doCh := m.revalidateSingleFlightGroup.DoChan(cacheStatus.Key, func() (any, error) {
		ifNoneMatch := headers.IfNoneMatch{}
		ifNoneMatch.FromHeaders(r.Header["If-None-Match"])

		oneShot := responses.NewRecorder()

		ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defer cancel()
		r = r.WithContext(ctx)

		next.ServeHTTP(oneShot, r)

		if cacheStatus.FwdStatus = oneShot.Status(); cacheStatus.FwdStatus == http.StatusNotModified {
			cacheable := m.processResponse(r.Header, rClone.Header, meta, cacheStatus.FwdStatus)
			if !cacheable {
				return false, nil
			}

			meta.Date = requestTime
			err = m.updateMetadata(r.Context(), cacheStatus.Key, meta)

			entry.Date = requestTime
			entry.Expires = requestTime.Add(m.Timing.TTL)
			entry.Metadata = *meta
			err = m.updateEntry(r.Context(), cacheStatus.Key, entry)
			return true, err
		}

		entry.FromResponse(oneShot)

		if err != nil {
			if errors.Is(err, errNotBuffered) {
				return false, err
			}
			return false, nil
		}

		meta.Date = requestTime
		cacheable := m.processResponse(r.Header, rClone.Header, meta, cacheStatus.FwdStatus)

		entry.Metadata = *meta
		if cacheable && err == nil {
			if !m.ETag.Disable {
				m.setEtag(w, entry)
			}

			keyWithVary := cache.GenerateKey(rClone, m.Key, meta.Vary)
			err = m.updateEntry(r.Context(), keyWithVary, entry)
			cacheStatus.Stored = err == nil
		}

		err = m.setMetadata(r.Context(), cacheStatus.Key, meta)

		return false, nil
	})

	select {
	case <-r.Context().Done():
		return
	case res := <-doCh:
		notModified, err, cacheStatus.Collapsed = res.Val, res.Err, res.Shared
	}

	if err != nil {
		return err
	}

	notModifiedb := notModified.(bool)
	if notModifiedb {
		return nil
	}

	return m.replyWithEntry(w, cacheStatus, requestTime, entry)
}
