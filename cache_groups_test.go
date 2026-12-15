package mak

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dustin/go-humanize"
)

func newCacheGroupsTestMiddleware(t *testing.T, opts ...func(*config.Config)) func(next http.Handler) http.Handler {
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
			TTL: 60 * time.Second,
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

	mw, err := New(WithConfig(cfg))
	if err != nil {
		t.Fatalf("failed to create middleware: %v", err)
	}
	return mw
}

func doCacheGroupRequest(t *testing.T, handle http.HandlerFunc, method, target string, hdrs http.Header) (*http.Response, string) {
	t.Helper()

	req := httptest.NewRequest(method, target, nil)
	for k, vals := range hdrs {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	rec := httptest.NewRecorder()
	handle(rec, req)

	resp := rec.Result()
	var bodyBytes []byte
	if resp.Body != nil {
		bodyBytes, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	return resp, string(bodyBytes)
}

func lastCacheStatus(resp *http.Response) string {
	vals := resp.Header.Values("Cache-Status")
	if len(vals) == 0 {
		return ""
	}
	return vals[len(vals)-1]
}

func assertCacheHit(t *testing.T, label string, resp *http.Response) {
	t.Helper()
	cs := lastCacheStatus(resp)
	if !strings.Contains(cs, "; hit") {
		t.Errorf("%s: expected cache hit in Cache-Status, got %q", label, cs)
	}
	if strings.Contains(cs, "fwd=") {
		t.Errorf("%s: expected no fwd= in Cache-Status on hit, got %q", label, cs)
	}
}

func assertCacheForwarded(t *testing.T, label string, resp *http.Response) {
	t.Helper()
	cs := lastCacheStatus(resp)
	if strings.Contains(cs, "; hit") {
		t.Errorf("%s: expected forwarded response (not unvalidated cache hit), got Cache-Status %q", label, cs)
	}
	if !strings.Contains(cs, "fwd=") {
		t.Errorf("%s: expected fwd= in Cache-Status, got %q", label, cs)
	}
}

func TestCacheGroups_KeygenWithGroups(t *testing.T) {
	cfg := &config.Config{}
	req := httptest.NewRequest(http.MethodGet, "http://example.com/items/1", nil)

	baseKey := cache.NewKeygen(req, cfg).String()

	rev0Key := cache.NewKeygen(req, cfg).WithGroups([]*cache.GroupData{
		{Name: "items", Origin: "http://example.com", Revision: 0},
	}).String()

	rev0KeyDup := cache.NewKeygen(req, cfg).WithGroups([]*cache.GroupData{
		{Name: "items", Origin: "http://example.com", Revision: 0},
	}).String()

	rev1Key := cache.NewKeygen(req, cfg).WithGroups([]*cache.GroupData{
		{Name: "items", Origin: "http://example.com", Revision: 1},
	}).String()

	otherGroupKey := cache.NewKeygen(req, cfg).WithGroups([]*cache.GroupData{
		{Name: "other", Origin: "http://example.com", Revision: 0},
	}).String()

	if baseKey == rev0Key {
		t.Errorf("expected key with groups (%s) to differ from key without groups (%s)", rev0Key, baseKey)
	}
	if rev0Key != rev0KeyDup {
		t.Errorf("expected identical group state to produce identical keys: %s != %s", rev0Key, rev0KeyDup)
	}
	if rev0Key == rev1Key {
		t.Errorf("expected bumping group revision to change cache key, both were %s", rev0Key)
	}
	if rev0Key == otherGroupKey {
		t.Errorf("expected different group names to produce different keys, both were %s", rev0Key)
	}
}

// RFC 9875 Section 2: Responses carrying a Cache-Groups header field are stored and served from cache normally.
func TestCacheGroups_StoreAndHit(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := originCalls.Add(1)
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"articles", "homepage"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "article-v%d", n)
	})

	handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

	resp1, body1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/articles/1", nil)
	if resp1.StatusCode != http.StatusOK || body1 != "article-v1" {
		t.Fatalf("first GET: got status %d body %q, want 200 %q", resp1.StatusCode, body1, "article-v1")
	}
	assertCacheForwarded(t, "first GET", resp1)
	if got := resp1.Header.Get("Cache-Groups"); got != `"articles", "homepage"` {
		t.Errorf("first GET Cache-Groups header: got %q, want %q", got, `"articles", "homepage"`)
	}

	resp2, body2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/articles/1", nil)
	if resp2.StatusCode != http.StatusOK || body2 != "article-v1" {
		t.Fatalf("second GET: got status %d body %q, want 200 %q", resp2.StatusCode, body2, "article-v1")
	}
	assertCacheHit(t, "second GET", resp2)
	if got := resp2.Header.Get("Cache-Groups"); got != `"articles", "homepage"` {
		t.Errorf("second GET Cache-Groups header: got %q, want %q", got, `"articles", "homepage"`)
	}
	if originCalls.Load() != 1 {
		t.Errorf("origin calls: got %d, want 1", originCalls.Load())
	}
}

// RFC 9875 Section 3: Cache-Group-Invalidation on responses to unsafe methods invalidates all stored
// responses sharing any of the listed groups on that origin, without affecting unrelated groups.
func TestCacheGroups_InvalidationViaResponseHeader_UnsafeMethods(t *testing.T) {
	cases := []struct {
		method         string
		responseStatus int
	}{
		{http.MethodPost, http.StatusOK},
		{http.MethodPost, http.StatusCreated},
		{http.MethodPut, http.StatusOK},
		{http.MethodPatch, http.StatusNoContent},
		{http.MethodDelete, http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s_%d", tc.method, tc.responseStatus), func(t *testing.T) {
			var version atomic.Int32
			version.Store(1)

			var prod1Calls, prod2Calls, aboutCalls atomic.Int32

			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/admin/products" {
					version.Add(1)
					w.Header().Set("Cache-Group-Invalidation", `"products"`)
					w.WriteHeader(tc.responseStatus)
					return
				}

				w.Header().Set("Cache-Control", "max-age=60")
				switch r.URL.Path {
				case "/products/1":
					prod1Calls.Add(1)
					w.Header().Set("Cache-Groups", `"products"`)
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprintf(w, "p1-v%d", version.Load())
				case "/products/2":
					prod2Calls.Add(1)
					w.Header().Set("Cache-Groups", `"products", "featured"`)
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprintf(w, "p2-v%d", version.Load())
				case "/about":
					aboutCalls.Add(1)
					w.Header().Set("Cache-Groups", `"static-pages"`)
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprintf(w, "about-v%d", version.Load())
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})

			handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

			// 1. Prime all three resources.
			_, b1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/1", nil)
			_, b2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/2", nil)
			_, bAbout := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/about", nil)
			if b1 != "p1-v1" || b2 != "p2-v1" || bAbout != "about-v1" {
				t.Fatalf("unexpected initial bodies: %q, %q, %q", b1, b2, bAbout)
			}

			// 2. Confirm all three are cached hits.
			hit1, _ := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/1", nil)
			hit2, _ := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/2", nil)
			hitAbout, _ := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/about", nil)
			assertCacheHit(t, "pre-invalidation /products/1", hit1)
			assertCacheHit(t, "pre-invalidation /products/2", hit2)
			assertCacheHit(t, "pre-invalidation /about", hitAbout)

			// 3. Trigger group invalidation via unsafe request to a different URI.
			invResp, _ := doCacheGroupRequest(t, handle, tc.method, "http://example.com/admin/products", nil)
			if invResp.StatusCode != tc.responseStatus {
				t.Fatalf("unsafe %s status: got %d, want %d", tc.method, invResp.StatusCode, tc.responseStatus)
			}

			// 4. Both /products/1 and /products/2 belong to "products" and must be invalidated.
			after1, afterBody1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/1", nil)
			assertCacheForwarded(t, "post-invalidation /products/1", after1)
			if afterBody1 != "p1-v2" {
				t.Errorf("/products/1 body after invalidation: got %q, want %q", afterBody1, "p1-v2")
			}

			after2, afterBody2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/products/2", nil)
			assertCacheForwarded(t, "post-invalidation /products/2", after2)
			if afterBody2 != "p2-v2" {
				t.Errorf("/products/2 body after invalidation: got %q, want %q", afterBody2, "p2-v2")
			}

			// 5. /about is in "static-pages" and must remain a cache hit.
			afterAbout, afterBodyAbout := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/about", nil)
			assertCacheHit(t, "post-invalidation /about", afterAbout)
			if afterBodyAbout != "about-v1" {
				t.Errorf("/about body after unrelated invalidation: got %q, want %q", afterBodyAbout, "about-v1")
			}
			if aboutCalls.Load() != 1 {
				t.Errorf("/about origin calls: got %d, want 1", aboutCalls.Load())
			}
		})
	}
}

// RFC 9875 Sections 2 & 3 + RFC 9110 Section 5.3: Both Cache-Groups and Cache-Group-Invalidation are
// Structured Field Lists of Strings and may span multiple header field lines or list multiple groups.
func TestCacheGroups_MultipleGroupsAndMultiHeaderLines(t *testing.T) {
	var version atomic.Int32
	version.Store(1)

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/purge" {
			version.Add(1)
			w.Header().Add("Cache-Group-Invalidation", `"group-a"`)
			w.Header().Add("Cache-Group-Invalidation", `"group-c"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		w.Header().Set("Cache-Control", "max-age=60")
		switch r.URL.Path {
		case "/item-a":
			w.Header().Add("Cache-Groups", `"group-a"`)
			w.Header().Add("Cache-Groups", `"group-shared"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "a-v%d", version.Load())
		case "/item-b":
			w.Header().Set("Cache-Groups", `"group-b"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "b-v%d", version.Load())
		case "/item-c":
			w.Header().Set("Cache-Groups", `"group-x", "group-c"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "c-v%d", version.Load())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-a", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-b", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-c", nil)

	// Invalidate "group-a" and "group-c" via multiple Cache-Group-Invalidation header lines.
	doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/purge", nil)

	respA, bodyA := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-a", nil)
	assertCacheForwarded(t, "/item-a after multi-header invalidation", respA)
	if bodyA != "a-v2" {
		t.Errorf("/item-a body: got %q, want %q", bodyA, "a-v2")
	}

	respB, bodyB := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-b", nil)
	assertCacheHit(t, "/item-b unaffected", respB)
	if bodyB != "b-v1" {
		t.Errorf("/item-b body: got %q, want %q", bodyB, "b-v1")
	}

	respC, bodyC := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item-c", nil)
	assertCacheForwarded(t, "/item-c after multi-header invalidation", respC)
	if bodyC != "c-v2" {
		t.Errorf("/item-c body: got %q, want %q", bodyC, "c-v2")
	}
}

// RFC 9875 Section 3: Group invalidation does not cascade transitively to secondary groups attached
// to invalidated responses.
func TestCacheGroups_InvalidationDoesNotCascade(t *testing.T) {
	var version atomic.Int32
	version.Store(1)

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/update-alpha" {
			version.Add(1)
			w.Header().Set("Cache-Group-Invalidation", `"alpha"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		w.Header().Set("Cache-Control", "max-age=60")
		switch r.URL.Path {
		case "/doc-1":
			// Belongs to both "alpha" and "shared".
			w.Header().Set("Cache-Groups", `"alpha", "shared"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "doc1-v%d", version.Load())
		case "/doc-2":
			// Only belongs to "shared", NOT "alpha".
			w.Header().Set("Cache-Groups", `"shared"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "doc2-v%d", version.Load())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/doc-1", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/doc-2", nil)

	// Invalidate only "alpha".
	doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/update-alpha", nil)

	resp1, body1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/doc-1", nil)
	assertCacheForwarded(t, "/doc-1 in invalidated group alpha", resp1)
	if body1 != "doc1-v2" {
		t.Errorf("/doc-1 body: got %q, want %q", body1, "doc1-v2")
	}

	resp2, body2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/doc-2", nil)
	assertCacheHit(t, "/doc-2 in secondary group shared (must not cascade)", resp2)
	if body2 != "doc2-v1" {
		t.Errorf("/doc-2 body: got %q, want %q", body2, "doc2-v1")
	}
}

// RFC 9875 Section 3: Cache-Group-Invalidation MUST be ignored on responses to safe requests (e.g. GET, HEAD).
func TestCacheGroups_InvalidationIgnoredOnSafeMethods(t *testing.T) {
	safeMethods := []string{http.MethodGet, http.MethodHead}

	for _, safeMethod := range safeMethods {
		t.Run(safeMethod, func(t *testing.T) {
			var itemCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/cached-item":
					n := itemCalls.Add(1)
					w.Header().Set("Cache-Control", "max-age=60")
					w.Header().Set("Cache-Groups", `"protected-group"`)
					w.WriteHeader(http.StatusOK)
					_, _ = fmt.Fprintf(w, "item-v%d", n)
				case "/sneaky-safe-endpoint":
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("Cache-Group-Invalidation", `"protected-group"`)
					w.WriteHeader(http.StatusOK)
					if r.Method != http.MethodHead {
						_, _ = w.Write([]byte("safe-response"))
					}
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})

			handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

			// Prime /cached-item.
			doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/cached-item", nil)

			// Issue a safe request whose response carries Cache-Group-Invalidation.
			doCacheGroupRequest(t, handle, safeMethod, "http://example.com/sneaky-safe-endpoint", nil)

			// /cached-item MUST remain cached.
			resp, body := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/cached-item", nil)
			assertCacheHit(t, "after safe "+safeMethod+" with Cache-Group-Invalidation", resp)
			if body != "item-v1" {
				t.Errorf("body: got %q, want %q", body, "item-v1")
			}
			if itemCalls.Load() != 1 {
				t.Errorf("origin calls to /cached-item: got %d, want 1", itemCalls.Load())
			}
		})
	}
}

// RFC 9111 Section 4.4 / RFC 9875 Section 3: Error responses (4xx/5xx) to unsafe requests do not trigger invalidation.
func TestCacheGroups_InvalidationIgnoredOnErrorStatus(t *testing.T) {
	errorStatuses := []int{http.StatusBadRequest, http.StatusInternalServerError}

	for _, errStatus := range errorStatuses {
		t.Run(fmt.Sprintf("status_%d", errStatus), func(t *testing.T) {
			var itemCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/failing-mutation" {
					w.Header().Set("Cache-Group-Invalidation", `"orders"`)
					w.WriteHeader(errStatus)
					return
				}

				n := itemCalls.Add(1)
				w.Header().Set("Cache-Control", "max-age=60")
				w.Header().Set("Cache-Groups", `"orders"`)
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, "orders-v%d", n)
			})

			handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

			doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/orders", nil)
			doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/failing-mutation", nil)

			resp, body := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/orders", nil)
			assertCacheHit(t, fmt.Sprintf("after %d POST response", errStatus), resp)
			if body != "orders-v1" {
				t.Errorf("body: got %q, want %q", body, "orders-v1")
			}
			if itemCalls.Load() != 1 {
				t.Errorf("origin calls: got %d, want 1", itemCalls.Load())
			}
		})
	}
}

// RFC 9875 Section 2.1 & Section 3: Cache groups and Cache-Group-Invalidation are strictly scoped
// to the same URI origin (scheme, host, port).
func TestCacheGroups_SameOriginScoping(t *testing.T) {
	t.Run("different_host", func(t *testing.T) {
		var version atomic.Int32
		version.Store(1)

		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				version.Add(1)
				w.Header().Set("Cache-Group-Invalidation", `"feed"`)
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"feed"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "%s-v%d", r.Host, version.Load())
		})

		handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

		doCacheGroupRequest(t, handle, http.MethodGet, "http://tenant-a.example.com/feed", nil)
		doCacheGroupRequest(t, handle, http.MethodGet, "http://tenant-b.example.com/feed", nil)

		// Invalidate "feed" on tenant-a only.
		doCacheGroupRequest(t, handle, http.MethodPost, "http://tenant-a.example.com/publish", nil)

		respA, bodyA := doCacheGroupRequest(t, handle, http.MethodGet, "http://tenant-a.example.com/feed", nil)
		assertCacheForwarded(t, "same-origin tenant-a", respA)
		if bodyA != "tenant-a.example.com-v2" {
			t.Errorf("tenant-a body: got %q, want %q", bodyA, "tenant-a.example.com-v2")
		}

		respB, bodyB := doCacheGroupRequest(t, handle, http.MethodGet, "http://tenant-b.example.com/feed", nil)
		assertCacheHit(t, "cross-origin tenant-b", respB)
		if bodyB != "tenant-b.example.com-v1" {
			t.Errorf("tenant-b body: got %q, want %q", bodyB, "tenant-b.example.com-v1")
		}
	})

	t.Run("different_scheme_and_port", func(t *testing.T) {
		var version atomic.Int32
		version.Store(1)

		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				version.Add(1)
				w.Header().Set("Cache-Group-Invalidation", `"feed"`)
				w.WriteHeader(http.StatusOK)
				return
			}
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"feed"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "%s://%s-v%d", r.URL.Scheme, r.URL.Host, version.Load())
		})

		handle := newCacheGroupsTestMiddleware(t, func(cfg *config.Config) {
			cfg.Key.Components = []string{"scheme", "host", "port", "path", "query"}
		})(origin).ServeHTTP

		doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com:8080/feed", nil)
		doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com:8081/feed", nil)
		doCacheGroupRequest(t, handle, http.MethodGet, "https://example.com:8080/feed", nil)

		// Invalidate "feed" on http://example.com:8080 only.
		doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com:8080/publish", nil)

		resp8080, body8080 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com:8080/feed", nil)
		assertCacheForwarded(t, "same origin http://example.com:8080", resp8080)
		if body8080 != "http://example.com:8080-v2" {
			t.Errorf("http:8080 body: got %q, want %q", body8080, "http://example.com:8080-v2")
		}

		resp8081, body8081 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com:8081/feed", nil)
		assertCacheHit(t, "different port http://example.com:8081", resp8081)
		if body8081 != "http://example.com:8081-v1" {
			t.Errorf("http:8081 body: got %q, want %q", body8081, "http://example.com:8081-v1")
		}

		respHTTPS, bodyHTTPS := doCacheGroupRequest(t, handle, http.MethodGet, "https://example.com:8080/feed", nil)
		assertCacheHit(t, "different scheme https://example.com:8080", respHTTPS)
		if bodyHTTPS != "https://example.com:8080-v1" {
			t.Errorf("https:8080 body: got %q, want %q", bodyHTTPS, "https://example.com:8080-v1")
		}
	})
}

// RFC 9875 Section 2.1: Group strings are compared character-by-character (case-sensitively).
func TestCacheGroups_CaseSensitiveMatching(t *testing.T) {
	var version atomic.Int32
	version.Store(1)

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			version.Add(1)
			w.Header().Set("Cache-Group-Invalidation", `"Catalog"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		w.Header().Set("Cache-Control", "max-age=60")
		switch r.URL.Path {
		case "/upper":
			w.Header().Set("Cache-Groups", `"Catalog"`)
		case "/lower":
			w.Header().Set("Cache-Groups", `"catalog"`)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "%s-v%d", r.URL.Path, version.Load())
	})

	handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/upper", nil)
	doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/lower", nil)

	doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/invalidate", nil)

	respUpper, bodyUpper := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/upper", nil)
	assertCacheForwarded(t, `/upper ("Catalog")`, respUpper)
	if bodyUpper != "/upper-v2" {
		t.Errorf("/upper body: got %q, want %q", bodyUpper, "/upper-v2")
	}

	respLower, bodyLower := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/lower", nil)
	assertCacheHit(t, `/lower ("catalog")`, respLower)
	if bodyLower != "/lower-v1" {
		t.Errorf("/lower body: got %q, want %q", bodyLower, "/lower-v1")
	}
}

// RFC 9875 Sections 2 & 3: Both headers are Structured Field Lists of Strings (RFC 8941 / RFC 9651),
// supporting commas inside quoted strings and requiring unrecognised parameters to be ignored.
func TestCacheGroups_StructuredFieldSyntax(t *testing.T) {
	t.Run("comma_inside_quoted_string", func(t *testing.T) {
		var version atomic.Int32
		version.Store(1)

		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/invalidate-a":
				version.Add(1)
				w.Header().Set("Cache-Group-Invalidation", `"a"`)
				w.WriteHeader(http.StatusOK)
				return
			case "/invalidate-a-comma-b":
				version.Add(1)
				w.Header().Set("Cache-Group-Invalidation", `"a,b"`)
				w.WriteHeader(http.StatusOK)
				return
			}

			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"a,b"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "val-v%d", version.Load())
		})

		handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

		doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/comma-item", nil)

		// Invalidating "a" must NOT match the single group string "a,b".
		doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/invalidate-a", nil)
		respAfterA, bodyAfterA := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/comma-item", nil)
		assertCacheHit(t, `after invalidating "a" when group is "a,b"`, respAfterA)
		if bodyAfterA != "val-v1" {
			t.Errorf("body after invalidating \"a\": got %q, want %q", bodyAfterA, "val-v1")
		}

		// Invalidating "a,b" MUST invalidate the stored response.
		doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/invalidate-a-comma-b", nil)
		respAfterAB, bodyAfterAB := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/comma-item", nil)
		assertCacheForwarded(t, `after invalidating "a,b"`, respAfterAB)
		if bodyAfterAB != "val-v3" {
			t.Errorf("body after invalidating \"a,b\": got %q, want %q", bodyAfterAB, "val-v3")
		}
	})

	t.Run("unrecognised_parameters_ignored", func(t *testing.T) {
		var version atomic.Int32
		version.Store(1)

		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				version.Add(1)
				w.Header().Set("Cache-Group-Invalidation", `"promo";reason="expired", "other";flag`)
				w.WriteHeader(http.StatusOK)
				return
			}

			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"promo";tier=1`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "promo-v%d", version.Load())
		})

		handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

		doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/promo", nil)
		doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/expire-promo", nil)

		resp, body := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/promo", nil)
		assertCacheForwarded(t, "after invalidation with SF parameters", resp)
		if body != "promo-v2" {
			t.Errorf("body: got %q, want %q", body, "promo-v2")
		}
	})
}

// Multiple sequential invalidation cycles continue to re-cache under the group and invalidate cleanly.
func TestCacheGroups_RepeatedInvalidations(t *testing.T) {
	var version atomic.Int32
	version.Store(1)

	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			version.Add(1)
			w.Header().Set("Cache-Group-Invalidation", `"live-score"`)
			w.WriteHeader(http.StatusOK)
			return
		}

		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"live-score"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "score-v%d", version.Load())
	})

	handle := newCacheGroupsTestMiddleware(t)(origin).ServeHTTP

	for cycle := 1; cycle <= 3; cycle++ {
		wantBody := fmt.Sprintf("score-v%d", cycle)

		missResp, missBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/score", nil)
		assertCacheForwarded(t, fmt.Sprintf("cycle %d miss", cycle), missResp)
		if missBody != wantBody {
			t.Errorf("cycle %d miss body: got %q, want %q", cycle, missBody, wantBody)
		}

		hitResp, hitBody := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/score", nil)
		assertCacheHit(t, fmt.Sprintf("cycle %d hit", cycle), hitResp)
		if hitBody != wantBody {
			t.Errorf("cycle %d hit body: got %q, want %q", cycle, hitBody, wantBody)
		}

		if cycle < 3 {
			doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/score/update", nil)
		}
	}
}

// When config.Groups.Disable is true, Cache-Groups and Cache-Group-Invalidation handling is disabled.
func TestCacheGroups_DisabledConfig(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("Cache-Group-Invalidation", `"disabled-group"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		n := originCalls.Add(1)
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"disabled-group"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "body-v%d", n)
	})

	handle := newCacheGroupsTestMiddleware(t, func(cfg *config.Config) {
		cfg.Groups.Disable = true
	})(origin).ServeHTTP

	resp1, body1 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item", nil)
	assertCacheForwarded(t, "initial miss with groups disabled", resp1)
	if body1 != "body-v1" {
		t.Fatalf("initial body: got %q, want %q", body1, "body-v1")
	}

	doCacheGroupRequest(t, handle, http.MethodPost, "http://example.com/purge", nil)

	resp2, body2 := doCacheGroupRequest(t, handle, http.MethodGet, "http://example.com/item", nil)
	assertCacheHit(t, "hit after Cache-Group-Invalidation when groups disabled", resp2)
	if body2 != "body-v1" {
		t.Errorf("second GET body: got %q, want %q", body2, "body-v1")
	}
	if originCalls.Load() != 1 {
		t.Errorf("origin calls: got %d, want 1", originCalls.Load())
	}
}
