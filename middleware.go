package mak

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/headers"
	metrics_p "github.com/dotvezz/mak-cache/metrics"
	"github.com/dotvezz/mak-cache/requests"
	"github.com/dotvezz/mak-cache/responses"
	"github.com/dotvezz/mak-cache/storage"
	"github.com/dotvezz/mak-cache/storage/files"
	"github.com/dotvezz/mak-cache/storage/hashmap"
	"github.com/dotvezz/mak-cache/storage/otter"
	"github.com/dotvezz/mak-cache/storage/valkey"

	"github.com/prometheus/client_golang/prometheus"

	"golang.org/x/sync/singleflight"
)

var (
	now        = time.Now
	bufferPool = &sync.Pool{New: func() any { return make([]byte, 128*1024) }}
)

const defaultKey = "default" // Spaces to make it hard to parse an accidentally colliding key from Caddyfile

type Middleware struct {
	*slog.Logger
	config.Config
	metrics

	metadataStorage  storage.Provider[*cache.Metadata]
	groupDataStorage storage.Provider[*cache.GroupData]
	entryStorage     storage.Provider[*cache.Entry]

	fwdSingleflightGroup        *singleflight.Group
	revalidateSingleFlightGroup *singleflight.Group
}

type options struct {
	logger    *slog.Logger
	config    config.Config
	configKey string

	adminAPI *AdminAPI

	prometheusRegisterer prometheus.Registerer
}

func addStorage[T storage.Storable](p *storage.Provider[T], store storage.Provider[T]) {
	if *p == nil {
		*p = store
	} else {
		*p = storage.Wrap(store, *p)
	}
}

func WithConfig(c config.Config) func(o *options) {
	return func(o *options) {
		o.config = c
	}
}

func WithConfigKey(key string) func(o *options) {
	return func(o *options) {
		o.configKey = key
	}
}

func WithPrometheusRegistrer(r prometheus.Registerer) func(o *options) {
	return func(o *options) {
		o.prometheusRegisterer = r
	}
}

// New creates a new middleware instance with the provided options.
func New(optFuncs ...func(o *options)) (middleware func(next http.Handler) http.Handler, err error) {
	o := options{
		configKey: defaultKey,
		config:    config.Config{},
		logger:    slog.Default(),
	}
	for _, f := range optFuncs {
		f(&o)
	}

	h := &Middleware{
		Logger: o.logger,
		Config: o.config,

		fwdSingleflightGroup:        new(singleflight.Group),
		revalidateSingleFlightGroup: new(singleflight.Group),
	}

	if p, ok := storage.SharedStorageProviders[o.configKey]; ok && p != nil {
		// Try to see if there's a registered shared provider for the current config key. This would be if
		// the config is defined in the global/server block of a Caddy file
		h.entryStorage = p
	} else {
		for _, cfg := range h.Config.Storage {
			var store storage.Provider[*cache.Entry]
			switch {
			case cfg.Otter != nil:
				store, err = otter.NewProvider[*cache.Entry](*cfg.Otter)
			case cfg.Valkey != nil:
				store, err = valkey.NewProvider[cache.Entry, *cache.Entry](*cfg.Valkey)
			case cfg.Files != nil:
				store, err = files.NewProvider[cache.Entry, *cache.Entry](*cfg.Files)
			}
			if err != nil {
				return nil, err
			}
			addStorage(&h.entryStorage, store)
		}

		if _, ok = storage.SharedStorageProviders[o.configKey]; ok {
			storage.SharedStorageProviders[o.configKey] = h.entryStorage
		}
	}

	if p, ok := storage.SharedMetadataProviders[o.configKey]; ok && p != nil {
		// Try to see if there's a registered shared provider for the current config key. This would be if
		// the config is defined in the global/server block of a Caddy file
		h.metadataStorage = p
	} else {
		for _, cfg := range h.Config.MetadataStorage {
			var store storage.Provider[*cache.Metadata]
			switch {
			case cfg.Otter != nil:
				store, err = otter.NewProvider[*cache.Metadata](*cfg.Otter)
			case cfg.Valkey != nil:
				store, err = valkey.NewProvider[cache.Metadata, *cache.Metadata](*cfg.Valkey)
			case cfg.Files != nil:
				store, err = files.NewProvider[cache.Metadata, *cache.Metadata](*cfg.Files)
			}
			if err != nil {
				return nil, err
			}
			addStorage(&h.metadataStorage, store)
		}

		if _, ok = storage.SharedMetadataProviders[o.configKey]; ok {
			storage.SharedMetadataProviders[o.configKey] = h.metadataStorage
		}
	}

	if p, ok := storage.SharedGroupDataProviders[o.configKey]; ok && p != nil {
		// Try to see if there's a registered shared provider for the current config key. This would be if
		// the config is defined in the global/server block of a Caddy file
		h.groupDataStorage = p
	} else {
		for _, cfg := range h.Config.GroupDataStorage {
			var store storage.Provider[*cache.GroupData]
			switch {
			case cfg.Otter != nil:
				store, err = otter.NewProvider[*cache.GroupData](*cfg.Otter)
			case cfg.Valkey != nil:
				store, err = valkey.NewProvider[cache.GroupData, *cache.GroupData](*cfg.Valkey)
			}
			if err != nil {
				return nil, err
			}
			addStorage(&h.groupDataStorage, store)
		}

		if len(h.Config.GroupDataStorage) == 0 {
			addStorage(&h.groupDataStorage, hashmap.NewProvider[*cache.GroupData]())
		}

		if _, ok = storage.SharedGroupDataProviders[o.configKey]; ok {
			storage.SharedGroupDataProviders[o.configKey] = h.groupDataStorage
		}
	}

	if o.prometheusRegisterer != nil && h.Prometheus.Prefix != "" {
		err = h.ProvisionMetrics(h.Prometheus.Prefix, o.prometheusRegisterer)
		if err != nil {
			return nil, fmt.Errorf("failed to provision metrics: %w", err)
		}

		if entryMetrics, ok := h.entryStorage.(metrics_p.Provisioner); ok {
			err = entryMetrics.ProvisionMetrics(h.Prometheus.Prefix, o.prometheusRegisterer)
			if err != nil {
				return nil, fmt.Errorf("failed to provision metrics: %w", err)
			}
		}

		if metadataMetrics, ok := h.metadataStorage.(metrics_p.Provisioner); ok {
			err = metadataMetrics.ProvisionMetrics(h.Prometheus.Prefix, o.prometheusRegisterer)
			if err != nil {
				return nil, fmt.Errorf("failed to provision metrics: %w", err)
			}
		}
	}

	if o.adminAPI != nil {
		o.adminAPI.getMetadata = h.getMetadata
		o.adminAPI.updateMetadata = h.updateMetadata
		o.adminAPI.getGroupData = h.getGroupData
		o.adminAPI.invalidateGroup = h.invalidateGroup
		o.adminAPI.groupsEnabled = h.Config.Groups.Enabled()
		o.adminAPI.cfg = &h.Config
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			h.ServeHTTP(writer, request, next)
		})
	}, nil
}

func requestRequiresRevalidation(reqCC headers.CacheControl, entry *cache.Entry, requestTime time.Time) bool {
	if reqCC.NoCache {
		return true
	}

	ttl := entry.Expires.Sub(requestTime)
	if reqCC.MinFresh != nil && *reqCC.MinFresh > ttl {
		return true
	}

	if reqCC.MaxStale != nil && -ttl > *reqCC.MaxStale {
		return true
	}

	age := requestTime.Sub(entry.Date)
	if reqCC.MaxAge != nil && age > *reqCC.MaxAge {
		return true
	}

	return false
}

func isStale(entry *cache.Entry, requestTime time.Time) bool {
	if entry.Expires.Before(requestTime) {
		return true
	}

	return false
}

func (m *Middleware) canBackgroundRefresh(respCC headers.CacheControl, entry *cache.Entry, requestTime time.Time) bool {
	maxStale := m.Timing.MaxStale

	if !m.Headers.OverrideOriginCacheControl && respCC.StaleWhileRevalidate != nil {
		maxStale = *respCC.StaleWhileRevalidate
	}

	return !m.Refresh.Disable && entry.Expires.Add(maxStale).After(requestTime)
}

func bypass(w http.ResponseWriter, r *http.Request, next http.Handler, cacheStatus *headers.CacheStatus) {
	cacheStatus.FwdBypass = true
	h := w.Header()
	if _, ok := h["Cache-Status"]; ok {
		h["Cache-Status"] = []string{cacheStatus.String()}
	} else {
		h["Cache-Status"] = append(h["Cache-Status"], cacheStatus.String())
	}
	next.ServeHTTP(w, r)
	return
}

func (m *Middleware) ServeHTTP(w http.ResponseWriter, r *http.Request, next http.Handler) {
	cacheStatus := new(headers.CacheStatus)
	var err error
	requestTime := now()
	if m.metrics.requests != nil {
		m.metrics.requests.Inc()
		w = responses.NewTTFBWriter(w, requestTime, m.metrics.ttfbSeconds.Observe)
		defer func() {
			m.metrics.transferSeconds.Observe(now().Sub(requestTime).Seconds())
			if cacheStatus.Hit {
				m.metrics.hits.Inc()
			}
			if cacheStatus.Collapsed {
				m.metrics.collapses.Inc()
			}
			if cacheStatus.TTL < 0 {
				m.metrics.stale.Inc()
			}
			if err != nil {
				m.metrics.errors.Inc()
			}
		}()
	}

	headers.CanonicalizeRequest(r.Header)

	reqCC := headers.CacheControl{}
	{
		cc := r.Header.Values("Cache-Control")
		if len(cc) > 0 {
			err := reqCC.FromString(cc[len(cc)-1])
			if err != nil {
				m.Info("Request Cache-Control",
					slog.String("error", err.Error()),
					slog.String("Cache-Control", cc[len(cc)-1]),
				)
				// If there was some error parsing Cache-Control, we'll just ignore/strip it and continue
				reqCC = headers.CacheControl{}
				r.Header.Del("Cache-Control")
			}
		}
	}

	if !m.Config.Headers.OverrideClientCacheControl && !reqCC.Cacheable(false) {
		bypass(w, r, next, cacheStatus)
		return
	}

	keygen := cache.NewKeygen(r, &m.Config)
	cacheStatus.Key = keygen.String()

	var meta *cache.Metadata
	var found bool

	meta, found = m.getMetadata(context.WithoutCancel(r.Context()), cacheStatus.Key)

	if !requests.IsSafeMethod(r.Method) {
		cacheStatus.FwdMethod = true
		// Found metadata, but forwarded because of an unsafe method, so we need to invalidate
		// RFC 9211 Sec 4.4
		m.handleAndInvalidate(w, r, cacheStatus, next)
		return
	} else if !found {
		cacheStatus.FwdURIMiss = true
		err = m.forward(w, r, cacheStatus, reqCC, requestTime, next, nil, nil)
		if err != nil {
			m.Error("ServeHTTP", slog.String("error", err.Error()))
		}
		return
	}

	respCC := headers.CacheControl{}
	err = respCC.FromDirectives(meta.CacheControl)
	if err != nil {
		m.Info("Cache-Control", slog.String("error", err.Error()))
	}

	if slices.Contains(meta.Vary, "*") || !respCC.Cacheable(true) {
		bypass(w, r, next, cacheStatus)
		return
	}

	if m.Groups.Enabled() {
		gds := m.getGroupDataFromStrings(r, meta.CacheGroups)
		keygen.WithGroups(gds)
	}

	if len(meta.Vary) > 0 {
		keygen.WithVary(meta.Vary)
	}

	cacheStatus.Key = keygen.String()

	var entry *cache.Entry
	defer func() {
		if entry != nil {
			entry.Close()
		}
	}()
	entry, found = m.getEntry(r.Context(), cacheStatus.Key)

	if !found {
		if len(meta.Vary) > 0 {
			// Found metadata for the original request, but not an entry that matches the regenerated key with the Vary
			// headers, therefore FwdVaryMiss
			cacheStatus.FwdVaryMiss = true
		}
		err = m.forward(w, r, cacheStatus, reqCC, requestTime, next, nil, meta)
		if err != nil {
			m.Error("ServeHTTP", slog.String("error", err.Error()))
		}
		return
	}

	if !m.Headers.OverrideClientCacheControl && requestRequiresRevalidation(reqCC, entry, requestTime) {
		cacheStatus.FwdRequest = true
		err = m.revalidate(w, r, meta, entry, cacheStatus, requestTime, next)
		if err != nil {
			m.Error("ServeHTTP", slog.String("error", err.Error()))
		}
		return
	}

	if meta.NeedsRevalidation {
		err = m.revalidate(w, r, meta, entry, cacheStatus, requestTime, next)
		if err != nil {
			m.Error("ServeHTTP", slog.String("error", err.Error()))
		}
		return
	}

	if isStale(entry, requestTime) {
		if m.canBackgroundRefresh(respCC, entry, requestTime) {
			m.backgroundRefresh(r, meta, entry, cacheStatus, requestTime, next)
		} else {
			cacheStatus.FwdStale = true
			err = m.forward(w, r, cacheStatus, reqCC, requestTime, next, entry, meta)
			if err != nil {
				m.Error("ServeHTTP", slog.String("error", err.Error()))
			}
			return
		}
	}

	{
		ifNoneMatch := headers.IfNoneMatch{}
		ifNoneMatch.FromHeaders(r.Header["If-None-Match"])

		if !ifNoneMatch.Empty() {
			if ifNoneMatch.Contains(entry.ETag) {
				err = m.notModified(w, cacheStatus, requestTime, entry)
				if err != nil {
					m.Error("ServeHTTP", slog.String("error", err.Error()))
				}
				return
			}
			err = m.revalidate(w, r, meta, entry, cacheStatus, requestTime, next)
			if err != nil {
				m.Error("ServeHTTP", slog.String("error", err.Error()))
			}
			return
		}
	}

	if !m.Headers.OverrideOriginCacheControl && respCC.NoCache {
		err = m.revalidate(w, r, meta, entry, cacheStatus, requestTime, next)
		if err != nil {
			m.Error("ServeHTTP", slog.String("error", err.Error()))
		}
		return
	}

	cacheStatus.Hit = true
	err = m.replyWithEntry(w, cacheStatus, requestTime, entry)
	if err != nil {
		m.Error("ServeHTTP", slog.String("error", err.Error()))
	}
}

func (m *Middleware) notModified(w http.ResponseWriter, cacheStatus *headers.CacheStatus, requestTime time.Time, e *cache.Entry) error {
	m.entryHeaders(w, cacheStatus, requestTime, e)
	w.WriteHeader(http.StatusNotModified)
	return nil
}

func (m *Middleware) entryHeaders(w http.ResponseWriter, cacheStatus *headers.CacheStatus, requestTime time.Time, e *cache.Entry) {
	hs := w.Header()
	for i := range e.Headers {
		if _, ok := hs[e.Headers[i][0]]; !ok {
			hs[e.Headers[i][0]] = []string{e.Headers[i][1]}
		} else {
			hs[e.Headers[i][0]] = append(hs[e.Headers[i][0]], e.Headers[i][1])
		}
	}

	cacheStatus.TTL = e.Expires.Sub(now())
	if m.Timing.TTLSplay > 0 {
		cacheStatus.TTL = e.Expires.Sub(now()) + time.Duration(rand.IntN(int(m.Timing.TTLSplay)))
	}

	if _, ok := hs["Cache-Status"]; !ok {
		hs["Cache-Status"] = []string{cacheStatus.String()}
	} else {
		hs["Cache-Status"] = append(hs["Cache-Status"], cacheStatus.String())
	}

	expires := headers.Expires(requestTime.Add(cacheStatus.TTL))
	if _, ok := hs["Expires"]; !ok {
		hs["Expires"] = []string{expires.String()}
	} else {
		hs["Expires"] = append(hs["Expires"], expires.String())
	}

	age := headers.Age(requestTime.Sub(e.Date))
	if _, ok := hs["Age"]; !ok {
		hs["Age"] = []string{age.String()}
	} else {
		hs["Age"] = append(hs["Age"], age.String())
	}

	if e.ETag != "" {
		if _, ok := hs["ETag"]; !ok {
			hs["ETag"] = []string{e.ETag}
		}
	}
}

func (m *Middleware) replyWithEntry(w http.ResponseWriter, cacheStatus *headers.CacheStatus, requestTime time.Time, e *cache.Entry) (err error) {
	m.entryHeaders(w, cacheStatus, requestTime, e)
	w.WriteHeader(e.Status)
	if e.ReadCloser == nil {
		_, err = w.Write(e.Body)
	} else {
		buf := bufferPool.Get().([]byte)
		_, err = io.CopyBuffer(w, e.ReadCloser, buf)
		bufferPool.Put(buf)
	}
	return err
}
