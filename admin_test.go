package mak

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
	"github.com/dustin/go-humanize"
)

func newAdminTestMiddleware(t *testing.T, opts ...func(*config.Config)) (*AdminAPI, time.Time) {
	t.Helper()
	_, api, mockTime := newAdminTestSetup(t, http.NotFoundHandler(), opts...)
	return api, mockTime
}

func newAdminTestSetup(t *testing.T, origin http.Handler, opts ...func(*config.Config)) (http.HandlerFunc, *AdminAPI, time.Time) {
	t.Helper()

	mockTime := must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z"))
	now = func() time.Time {
		return mockTime
	}
	t.Cleanup(func() {
		now = time.Now
	})

	cfg := config.Config{
		Timing: config.TimingConfig{
			TTL:      60 * time.Second,
			MaxStale: 10 * time.Second,
		},
		Refresh: config.RefreshConfig{
			Disable: true,
		},
		Storage: []config.StorageConfig{
			{
				Otter: &config.OtterConfig{
					MemoryLimit: must(humanize.ParseBytes("100MB")),
				},
			},
		},
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	var api AdminAPI
	mw, err := New(
		WithConfig(cfg),
		WithAdminAPI(&api),
	)
	if err != nil {
		t.Fatalf("failed to create middleware: %v", err)
	}

	return mw(origin).ServeHTTP, &api, mockTime
}

func TestAdminAPI_GetResource_NotFound(t *testing.T) {
	api, _ := newAdminTestMiddleware(t)

	req := httptest.NewRequest(http.MethodGet, "http://example.com/missing", nil)
	md, found := api.GetResource(context.Background(), req)
	if found {
		t.Errorf("GetResource() found = true, want false (md = %+v)", md)
	}
	if md != nil {
		t.Errorf("GetResource() md = %+v, want nil", md)
	}
}

func TestAdminAPI_GetResource_CachedAndUncached(t *testing.T) {
	storageVariants := []struct {
		name string
		opt  func(*config.Config)
	}{
		{
			name: "shared_entry_storage",
			opt:  func(*config.Config) {},
		},
		{
			name: "dedicated_metadata_storage",
			opt: func(cfg *config.Config) {
				cfg.MetadataStorage = []config.StorageConfig{
					{
						Otter: &config.OtterConfig{
							MemoryLimit: must(humanize.ParseBytes("50MB")),
						},
					},
				}
			},
		},
	}

	for _, sv := range storageVariants {
		t.Run(sv.name, func(t *testing.T) {
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "max-age=60")
				w.Header().Set("ETag", `"v1-etag"`)
				w.Header().Set("Cache-Groups", `"articles", "featured"`)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("hello"))
			})

			handle, api, mockTime := newAdminTestSetup(t, origin, sv.opt)

			resp, body := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/articles/42?b=2&a=1", nil)
			if resp.StatusCode != http.StatusOK || body != "hello" {
				t.Fatalf("initial GET: status = %d, body = %q", resp.StatusCode, body)
			}

			// Sorted query parameters should resolve to the same cache key.
			lookupReq := httptest.NewRequest(http.MethodGet, "http://example.com/articles/42?a=1&b=2", nil)
			md, found := api.GetResource(context.Background(), lookupReq)
			if !found {
				t.Fatalf("GetResource() found = false, want true for cached resource")
			}
			if md == nil {
				t.Fatalf("GetResource() md = nil, want non-nil metadata")
			}
			if !md.Date.Equal(mockTime) {
				t.Errorf("md.Date = %v, want %v", md.Date, mockTime)
			}
			wantExpires := mockTime.Add(60 * time.Second)
			if !md.Expires.Equal(wantExpires) {
				t.Errorf("md.Expires = %v, want %v", md.Expires, wantExpires)
			}
			wantGroups := []string{"articles", "featured"}
			if !slices.Equal(md.CacheGroups, wantGroups) {
				t.Errorf("md.CacheGroups = %v, want %v", md.CacheGroups, wantGroups)
			}
			if md.NeedsRevalidation {
				t.Errorf("md.NeedsRevalidation = true, want false")
			}

			// Uncached sibling resource must not be found.
			otherReq := httptest.NewRequest(http.MethodGet, "http://example.com/articles/99", nil)
			if otherMD, otherFound := api.GetResource(context.Background(), otherReq); otherFound {
				t.Errorf("GetResource() for uncached URL: found = true (md = %+v), want false", otherMD)
			}
		})
	}
}

func TestAdminAPI_GetResource_RespectsCustomKeyConfig(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("tenant-data"))
	})

	handle, api, _ := newAdminTestSetup(t, origin, func(cfg *config.Config) {
		cfg.Key.Components = []string{"method", "host", "path", "query", "header.X-Tenant"}
		cfg.Key.StripQueryParams = []string{"utm_source"}
	})

	hdrs := http.Header{"X-Tenant": []string{"acme"}}
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/data?id=1&utm_source=email", hdrs)

	matchReq := httptest.NewRequest(http.MethodGet, "http://example.com/data?id=1", nil)
	matchReq.Header.Set("X-Tenant", "acme")
	if _, found := api.GetResource(context.Background(), matchReq); !found {
		t.Errorf("GetResource() with stripped param and matching header: found = false, want true")
	}

	mismatchHeaderReq := httptest.NewRequest(http.MethodGet, "http://example.com/data?id=1", nil)
	mismatchHeaderReq.Header.Set("X-Tenant", "other")
	if _, found := api.GetResource(context.Background(), mismatchHeaderReq); found {
		t.Errorf("GetResource() with different X-Tenant header: found = true, want false")
	}

	mismatchMethodReq := httptest.NewRequest(http.MethodHead, "http://example.com/data?id=1", nil)
	mismatchMethodReq.Header.Set("X-Tenant", "acme")
	if _, found := api.GetResource(context.Background(), mismatchMethodReq); found {
		t.Errorf("GetResource() with different method: found = true, want false")
	}
}

func TestAdminAPI_InvalidateResource_NotFound(t *testing.T) {
	api, _ := newAdminTestMiddleware(t)

	req := httptest.NewRequest(http.MethodGet, "http://example.com/not-cached", nil)
	err := api.InvalidateResource(context.Background(), req)
	if !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("InvalidateResource() error = %v, want %v", err, storage.ErrNotFound)
	}
}

func TestAdminAPI_InvalidateResource_MarksInvalidAndTriggersRevalidation(t *testing.T) {
	var item1Version atomic.Int32
	item1Version.Store(1)
	var item1Calls, item2Calls atomic.Int32

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		switch r.URL.Path {
		case "/items/1":
			item1Calls.Add(1)
			v := item1Version.Load()
			w.Header().Set("ETag", fmt.Sprintf(`"item1-v%d"`, v))
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "item1-v%d", v)
		case "/items/2":
			n := item2Calls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "item2-v%d", n)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	handle, api, _ := newAdminTestSetup(t, origin)

	// 1. Prime both resources and verify cache hits.
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/1", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/2", nil)

	hitResp, hitBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/1", nil)
	assertCacheHit(t, "pre-invalidation /items/1", hitResp)
	if hitBody != "item1-v1" {
		t.Fatalf("pre-invalidation body = %q, want %q", hitBody, "item1-v1")
	}

	// 2. Invalidate /items/1 via AdminAPI.
	item1Version.Store(2)
	targetReq := httptest.NewRequest(http.MethodGet, "http://example.com/items/1", nil)
	if err := api.InvalidateResource(context.Background(), targetReq); err != nil {
		t.Fatalf("InvalidateResource() unexpected error: %v", err)
	}

	md, found := api.GetResource(context.Background(), targetReq)
	if !found {
		t.Fatalf("GetResource() after InvalidateResource: found = false, want true")
	}
	if !md.NeedsRevalidation {
		t.Errorf("GetResource() after InvalidateResource: NeedsRevalidation = false, want true")
	}

	// 3. Next GET to /items/1 must revalidate with origin and return v2.
	afterResp, afterBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/1", nil)
	if strings.Contains(lastCacheStatus(afterResp), "; hit") {
		t.Errorf("post-invalidation GET served unvalidated cache hit: Cache-Status = %q", lastCacheStatus(afterResp))
	}
	if afterBody != "item1-v2" {
		t.Errorf("post-invalidation /items/1 body = %q, want %q", afterBody, "item1-v2")
	}
	if item1Calls.Load() != 2 {
		t.Errorf("/items/1 origin calls = %d, want 2", item1Calls.Load())
	}

	// 4. Subsequent GET to /items/1 should be served from cache again without hitting origin.
	rehitResp, rehitBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/1", nil)
	assertCacheHit(t, "subsequent GET after revalidation /items/1", rehitResp)
	if rehitBody != "item1-v2" {
		t.Errorf("subsequent GET /items/1 body = %q, want %q", rehitBody, "item1-v2")
	}
	if item1Calls.Load() != 2 {
		t.Errorf("/items/1 origin calls after re-caching = %d, want 2", item1Calls.Load())
	}

	// 5. Unrelated resource /items/2 must still be a cache hit.
	item2Resp, item2Body := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/items/2", nil)
	assertCacheHit(t, "unrelated /items/2", item2Resp)
	if item2Body != "item2-v1" || item2Calls.Load() != 1 {
		t.Errorf("/items/2 body = %q (calls = %d), want %q (calls = 1)", item2Body, item2Calls.Load(), "item2-v1")
	}
}

func TestAdminAPI_GetGroupData(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		if r.TLS != nil {
			w.Header().Set("Cache-Groups", `"secure-group"`)
		} else {
			w.Header().Set("Cache-Groups", `"products", "Catalog"`)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	handle, api, _ := newAdminTestSetup(t, origin)
	ctx := context.Background()

	// Not found before any group is initialized.
	if gd, found := api.GetGroupData(ctx, false, "example.com", "products"); found || gd != nil {
		t.Fatalf("GetGroupData() before caching: found = %v, gd = %+v; want false, nil", found, gd)
	}

	// Prime HTTP and HTTPS requests.
	doCacheGroupRequest(t, handle, http.MethodGet, "http://Example.COM/p1", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "https://secure.example.com/s1", nil)

	gd, found := api.GetGroupData(ctx, false, "example.com", "products")
	if !found || gd == nil {
		t.Fatalf("GetGroupData(false, example.com, products): found = %v, gd = %+v; want true, non-nil", found, gd)
	}
	if gd.Name != "products" {
		t.Errorf("gd.Name = %q, want %q", gd.Name, "products")
	}
	if gd.Revision != 0 {
		t.Errorf("gd.Revision = %d, want 0", gd.Revision)
	}

	// Host lookup is case-insensitive.
	if gdUpper, ok := api.GetGroupData(ctx, false, "EXAMPLE.COM", "products"); !ok || gdUpper == nil {
		t.Errorf("GetGroupData() with uppercase host: found = %v, want true", ok)
	}

	// Group name lookup is case-sensitive (RFC 9875).
	if _, ok := api.GetGroupData(ctx, false, "example.com", "catalog"); ok {
		t.Errorf("GetGroupData() with wrong group case 'catalog': found = true, want false")
	}
	if _, ok := api.GetGroupData(ctx, false, "example.com", "Catalog"); !ok {
		t.Errorf("GetGroupData() with exact group case 'Catalog': found = false, want true")
	}

	// Scheme (tls) and host scoping.
	if _, ok := api.GetGroupData(ctx, true, "example.com", "products"); ok {
		t.Errorf("GetGroupData() with tls=true for http group: found = true, want false")
	}
	if _, ok := api.GetGroupData(ctx, false, "other.example.com", "products"); ok {
		t.Errorf("GetGroupData() with different host: found = true, want false")
	}
	if _, ok := api.GetGroupData(ctx, true, "secure.example.com", "secure-group"); !ok {
		t.Errorf("GetGroupData() with tls=true for https group: found = false, want true")
	}
	if _, ok := api.GetGroupData(ctx, false, "secure.example.com", "secure-group"); ok {
		t.Errorf("GetGroupData() with tls=false for https group: found = true, want false")
	}
}

func TestAdminAPI_InvalidateGroup(t *testing.T) {
	var version atomic.Int32
	version.Store(1)

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		switch r.URL.Path {
		case "/products/1":
			w.Header().Set("Cache-Groups", `"products"`)
		case "/products/2":
			w.Header().Set("Cache-Groups", `"products", "featured"`)
		case "/about":
			w.Header().Set("Cache-Groups", `"pages"`)
		}
		w.WriteHeader(http.StatusOK)
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		_, _ = fmt.Fprintf(w, "%s:%s-v%d", scheme, r.URL.Path, version.Load())
	})

	handle, api, _ := newAdminTestSetup(t, origin, func(cfg *config.Config) {
		cfg.Key.Components = []string{"scheme", "host", "port", "path", "query"}
	})
	ctx := context.Background()

	// Missing group returns storage.ErrNotFound.
	if err := api.InvalidateGroup(ctx, false, "example.com", "products"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("InvalidateGroup() for missing group: err = %v, want %v", err, storage.ErrNotFound)
	}

	// Prime resources across groups and schemes.
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/1", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/2", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/about", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "https://example.com/products/1", nil)

	// Bump origin version and invalidate "products" on plaintext http://example.com.
	version.Store(2)
	if err := api.InvalidateGroup(ctx, false, "EXAMPLE.COM", "products"); err != nil {
		t.Fatalf("InvalidateGroup() unexpected error: %v", err)
	}

	gd, found := api.GetGroupData(ctx, false, "example.com", "products")
	if !found || gd == nil {
		t.Fatalf("GetGroupData() after InvalidateGroup: found = %v, want true", found)
	}
	if gd.Revision != 1 {
		t.Errorf("gd.Revision after first invalidation = %d, want 1", gd.Revision)
	}

	// Both HTTP resources in "products" must be invalidated and fetch v2.
	r1, b1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/1", nil)
	assertCacheForwarded(t, "http /products/1 after group invalidation", r1)
	if b1 != "http:/products/1-v2" {
		t.Errorf("http /products/1 body = %q, want %q", b1, "http:/products/1-v2")
	}

	r2, b2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/2", nil)
	assertCacheForwarded(t, "http /products/2 after group invalidation", r2)
	if b2 != "http:/products/2-v2" {
		t.Errorf("http /products/2 body = %q, want %q", b2, "http:/products/2-v2")
	}

	// Unrelated group ("pages") and different scheme (https) must remain cached at v1.
	rAbout, bAbout := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/about", nil)
	assertCacheHit(t, "http /about unaffected", rAbout)
	if bAbout != "http:/about-v1" {
		t.Errorf("http /about body = %q, want %q", bAbout, "http:/about-v1")
	}

	rHTTPS, bHTTPS := doCacheGroupRequest(t, handle, http.MethodGet, "https://example.com/products/1", nil)
	assertCacheHit(t, "https /products/1 unaffected", rHTTPS)
	if bHTTPS != "https:/products/1-v1" {
		t.Errorf("https /products/1 body = %q, want %q", bHTTPS, "https:/products/1-v1")
	}

	// Second invalidation increments revision again.
	if err := api.InvalidateGroup(ctx, false, "example.com", "products"); err != nil {
		t.Fatalf("second InvalidateGroup() unexpected error: %v", err)
	}
	gd2, _ := api.GetGroupData(ctx, false, "example.com", "products")
	if gd2.Revision != 2 {
		t.Errorf("gd.Revision after second invalidation = %d, want 2", gd2.Revision)
	}
}

func TestAdminAPI_GroupsDisabled(t *testing.T) {
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"disabled-group"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("body"))
	})

	handle, api, _ := newAdminTestSetup(t, origin, func(cfg *config.Config) {
		cfg.Groups.Disable = true
	})
	ctx := context.Background()

	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item", nil)

	if gd, found := api.GetGroupData(ctx, false, "example.com", "disabled-group"); found || gd != nil {
		t.Errorf("GetGroupData() when groups disabled: found = %v, gd = %+v; want false, nil", found, gd)
	}
	if err := api.InvalidateGroup(ctx, false, "example.com", "disabled-group"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("InvalidateGroup() when groups disabled: err = %v, want %v", err, storage.ErrNotFound)
	}
}

// TestAdminAPI_ResourceMethods_WithManualCfg tests GetResource and InvalidateResource behavior
// directly when AdminAPI.cfg is populated, isolating method behavior from New()'s option wiring.
func TestAdminAPI_ResourceMethods_WithManualCfg(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	var originCalls atomic.Int32

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		v := version.Load()
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("ETag", fmt.Sprintf(`"etag-v%d"`, v))
		w.Header().Set("Cache-Groups", `"items"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "body-v%d", v)
	})

	var capturedCfg config.Config
	handle, api, _ := newAdminTestSetup(t, origin, func(cfg *config.Config) {
		capturedCfg = *cfg
	})
	if api.cfg == nil {
		api.cfg = &capturedCfg
	}

	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/resource", nil)

	targetReq := httptest.NewRequest(http.MethodGet, "http://example.com/resource", nil)
	md, found := api.GetResource(context.Background(), targetReq)
	if !found || md == nil {
		t.Fatalf("GetResource() found = %v, md = %+v; want true, non-nil", found, md)
	}

	version.Store(2)
	if err := api.InvalidateResource(context.Background(), targetReq); err != nil {
		t.Fatalf("InvalidateResource() unexpected error: %v", err)
	}

	// First GET after invalidation must revalidate with origin and return v2.
	_, afterBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/resource", nil)
	if afterBody != "body-v2" {
		t.Errorf("first GET after InvalidateResource: body = %q, want %q", afterBody, "body-v2")
	}

	// Second GET after revalidation must be a cache hit (NeedsRevalidation cleared).
	secondResp, secondBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/resource", nil)
	assertCacheHit(t, "second GET after revalidation", secondResp)
	if secondBody != "body-v2" {
		t.Errorf("second GET body = %q, want %q", secondBody, "body-v2")
	}
	if originCalls.Load() != 2 {
		t.Errorf("originCalls = %d, want 2 (expected cache hit after revalidation)", originCalls.Load())
	}
}
