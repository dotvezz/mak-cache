package mak

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/config"
	"github.com/dustin/go-humanize"
)

func newPurgeTestSetup(t *testing.T, purgeCfg config.PurgeConfig, origin http.Handler) http.HandlerFunc {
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
		Purge: purgeCfg,
		Storage: []config.StorageConfig{
			{
				Otter: &config.OtterConfig{
					MemoryLimit: must(humanize.ParseBytes("100MB")),
				},
			},
		},
	}

	mw, err := New(WithConfig(cfg))
	if err != nil {
		t.Fatalf("failed to create middleware: %v", err)
	}

	return mw(origin).ServeHTTP
}

func decodePurgeResponse(t *testing.T, rec *httptest.ResponseRecorder) PurgeResponse {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json")
	}
	var resp PurgeResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode PurgeResponse JSON: %v", err)
	}
	return resp
}

func TestPurge_Disabled(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("cached body"))
	})

	handler := newPurgeTestSetup(t, config.PurgeConfig{
		Enable:     false,
		AllowFuncs: []func(*http.Request) (bool, error){func(*http.Request) (bool, error) { return true, nil }},
	}, origin)

	// Populate cache
	getRec := httptest.NewRecorder()
	handler(getRec, httptest.NewRequest(http.MethodGet, "http://example.com/item", nil))
	if getRec.Code != http.StatusOK || originCalls.Load() != 1 {
		t.Fatalf("initial GET: code=%d originCalls=%d, want 200 and 1", getRec.Code, originCalls.Load())
	}

	// Attempt PURGE while disabled
	purgeRec := httptest.NewRecorder()
	handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/item", nil))

	if purgeRec.Code != http.StatusForbidden {
		t.Errorf("PURGE status = %d, want %d", purgeRec.Code, http.StatusForbidden)
	}
	resp := decodePurgeResponse(t, purgeRec)
	if resp.HTTP != http.StatusForbidden {
		t.Errorf("resp.HTTP = %d, want %d", resp.HTTP, http.StatusForbidden)
	}
	if resp.Status != http.StatusText(http.StatusForbidden) {
		t.Errorf("resp.Status = %q, want %q", resp.Status, http.StatusText(http.StatusForbidden))
	}
	if resp.Key == "" {
		t.Error("resp.Key is empty, want non-empty cache key")
	}
	if originCalls.Load() != 1 {
		t.Errorf("originCalls after PURGE = %d, want 1", originCalls.Load())
	}

	// Cached entry should still be served without revalidation
	getRec2 := httptest.NewRecorder()
	handler(getRec2, httptest.NewRequest(http.MethodGet, "http://example.com/item", nil))
	if originCalls.Load() != 1 {
		t.Errorf("originCalls after second GET = %d, want 1 (should remain cached)", originCalls.Load())
	}
}

func TestPurge_EnabledWithEmptyOrNilAllowFuncs(t *testing.T) {
	tests := []struct {
		name       string
		allowFuncs []func(*http.Request) (bool, error)
	}{
		{name: "nil AllowFuncs", allowFuncs: nil},
		{name: "empty AllowFuncs", allowFuncs: []func(*http.Request) (bool, error){}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var originCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originCalls.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("cached body"))
			})

			handler := newPurgeTestSetup(t, config.PurgeConfig{
				Enable:     true,
				AllowFuncs: tc.allowFuncs,
			}, origin)

			// Populate cache
			getRec := httptest.NewRecorder()
			handler(getRec, httptest.NewRequest(http.MethodGet, "http://example.com/default-allow", nil))
			if getRec.Code != http.StatusOK || originCalls.Load() != 1 {
				t.Fatalf("initial GET: code=%d originCalls=%d, want 200 and 1", getRec.Code, originCalls.Load())
			}

			// PURGE should be allowed by default when AllowFuncs is nil or empty
			purgeRec := httptest.NewRecorder()
			handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/default-allow", nil))

			if purgeRec.Code != http.StatusOK {
				t.Errorf("PURGE status = %d, want %d", purgeRec.Code, http.StatusOK)
			}
			resp := decodePurgeResponse(t, purgeRec)
			if resp.HTTP != http.StatusOK {
				t.Errorf("resp.HTTP = %d, want %d", resp.HTTP, http.StatusOK)
			}
			if resp.Status != "purged" {
				t.Errorf("resp.Status = %q, want %q", resp.Status, "purged")
			}
			if resp.Key == "" {
				t.Error("resp.Key is empty, want non-empty cache key")
			}
			if originCalls.Load() != 1 {
				t.Errorf("originCalls after PURGE = %d, want 1", originCalls.Load())
			}

			// Subsequent GET should revalidate against origin
			getRec2 := httptest.NewRecorder()
			handler(getRec2, httptest.NewRequest(http.MethodGet, "http://example.com/default-allow", nil))
			if originCalls.Load() != 2 {
				t.Errorf("originCalls after GET post-PURGE = %d, want 2 (expected revalidation)", originCalls.Load())
			}
		})
	}
}

func TestPurge_AllowedMarksNeedsRevalidation(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("body"))
	})

	var secondCalled atomic.Bool
	handler := newPurgeTestSetup(t, config.PurgeConfig{
		Enable: true,
		AllowFuncs: []func(*http.Request) (bool, error){
			func(r *http.Request) (bool, error) { return true, nil },
			func(r *http.Request) (bool, error) {
				secondCalled.Store(true)
				return false, nil
			},
		},
	}, origin)

	// Populate cache
	getRec := httptest.NewRecorder()
	handler(getRec, httptest.NewRequest(http.MethodGet, "http://example.com/allowed", nil))
	if getRec.Code != http.StatusOK || originCalls.Load() != 1 {
		t.Fatalf("initial GET: code=%d originCalls=%d, want 200 and 1", getRec.Code, originCalls.Load())
	}

	// PURGE cached item
	purgeRec := httptest.NewRecorder()
	handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/allowed", nil))

	if purgeRec.Code != http.StatusOK {
		t.Errorf("PURGE status = %d, want %d", purgeRec.Code, http.StatusOK)
	}
	resp := decodePurgeResponse(t, purgeRec)
	if resp.HTTP != http.StatusOK {
		t.Errorf("resp.HTTP = %d, want %d", resp.HTTP, http.StatusOK)
	}
	if resp.Status != "purged" {
		t.Errorf("resp.Status = %q, want %q", resp.Status, "purged")
	}
	if resp.Key == "" {
		t.Error("resp.Key is empty, want non-empty cache key")
	}
	if secondCalled.Load() {
		t.Error("second AllowFunc was called after first returned true")
	}
	if originCalls.Load() != 1 {
		t.Errorf("originCalls after PURGE = %d, want 1", originCalls.Load())
	}

	// Subsequent GET must revalidate with origin
	getRec2 := httptest.NewRecorder()
	handler(getRec2, httptest.NewRequest(http.MethodGet, "http://example.com/allowed", nil))
	if originCalls.Load() != 2 {
		t.Errorf("originCalls after GET post-PURGE = %d, want 2 (expected revalidation)", originCalls.Load())
	}
}

func TestPurge_AllowFuncsEvaluation(t *testing.T) {
	tests := []struct {
		name       string
		allowFuncs []func(*http.Request) (bool, error)
		wantCode   int
		wantStatus string
		wantReval  bool
	}{
		{
			name: "denied by allow func",
			allowFuncs: []func(*http.Request) (bool, error){
				func(*http.Request) (bool, error) { return false, nil },
			},
			wantCode:   http.StatusForbidden,
			wantStatus: http.StatusText(http.StatusForbidden),
			wantReval:  false,
		},
		{
			name: "error only allow func",
			allowFuncs: []func(*http.Request) (bool, error){
				func(*http.Request) (bool, error) { return false, errors.New("boom") },
			},
			wantCode:   http.StatusForbidden,
			wantStatus: http.StatusText(http.StatusForbidden),
			wantReval:  false,
		},
		{
			name: "error then allow",
			allowFuncs: []func(*http.Request) (bool, error){
				func(*http.Request) (bool, error) { return false, errors.New("boom") },
				func(*http.Request) (bool, error) { return true, nil },
			},
			wantCode:   http.StatusOK,
			wantStatus: "purged",
			wantReval:  true,
		},
		{
			name: "deny then allow",
			allowFuncs: []func(*http.Request) (bool, error){
				func(*http.Request) (bool, error) { return false, nil },
				func(*http.Request) (bool, error) { return true, nil },
			},
			wantCode:   http.StatusOK,
			wantStatus: "purged",
			wantReval:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var originCalls atomic.Int32
			origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originCalls.Add(1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("body"))
			})

			handler := newPurgeTestSetup(t, config.PurgeConfig{
				Enable:     true,
				AllowFuncs: tc.allowFuncs,
			}, origin)

			// Populate cache
			getRec := httptest.NewRecorder()
			handler(getRec, httptest.NewRequest(http.MethodGet, "http://example.com/eval", nil))
			if originCalls.Load() != 1 {
				t.Fatalf("initial GET originCalls = %d, want 1", originCalls.Load())
			}

			// Send PURGE
			purgeRec := httptest.NewRecorder()
			handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/eval", nil))

			if purgeRec.Code != tc.wantCode {
				t.Errorf("PURGE status = %d, want %d", purgeRec.Code, tc.wantCode)
			}
			resp := decodePurgeResponse(t, purgeRec)
			if resp.HTTP != tc.wantCode {
				t.Errorf("resp.HTTP = %d, want %d", resp.HTTP, tc.wantCode)
			}
			if resp.Status != tc.wantStatus {
				t.Errorf("resp.Status = %q, want %q", resp.Status, tc.wantStatus)
			}

			// Verify whether subsequent GET revalidates
			getRec2 := httptest.NewRecorder()
			handler(getRec2, httptest.NewRequest(http.MethodGet, "http://example.com/eval", nil))
			wantCalls := int32(1)
			if tc.wantReval {
				wantCalls = 2
			}
			if originCalls.Load() != wantCalls {
				t.Errorf("originCalls after second GET = %d, want %d", originCalls.Load(), wantCalls)
			}
		})
	}
}

func TestPurge_NotFound(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	})

	handler := newPurgeTestSetup(t, config.PurgeConfig{
		Enable: true,
		AllowFuncs: []func(*http.Request) (bool, error){
			func(*http.Request) (bool, error) { return true, nil },
		},
	}, origin)

	purgeRec := httptest.NewRecorder()
	handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/missing", nil))

	if purgeRec.Code != http.StatusNotFound {
		t.Errorf("PURGE status = %d, want %d", purgeRec.Code, http.StatusNotFound)
	}
	resp := decodePurgeResponse(t, purgeRec)
	if resp.HTTP != http.StatusNotFound {
		t.Errorf("resp.HTTP = %d, want %d", resp.HTTP, http.StatusNotFound)
	}
	if resp.Status != http.StatusText(http.StatusNotFound) {
		t.Errorf("resp.Status = %q, want %q", resp.Status, http.StatusText(http.StatusNotFound))
	}
	if resp.Key == "" {
		t.Error("resp.Key is empty, want non-empty cache key")
	}
	if originCalls.Load() != 0 {
		t.Errorf("originCalls after PURGE on missing item = %d, want 0", originCalls.Load())
	}
}

func TestPurge_NonPurgeUnsafeMethodStillForwards(t *testing.T) {
	var originCalls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	})

	handler := newPurgeTestSetup(t, config.PurgeConfig{
		Enable: true,
		AllowFuncs: []func(*http.Request) (bool, error){
			func(*http.Request) (bool, error) { return false, nil },
		},
	}, origin)

	postRec := httptest.NewRecorder()
	handler(postRec, httptest.NewRequest(http.MethodPost, "http://example.com/resource", nil))

	if postRec.Code != http.StatusCreated {
		t.Errorf("POST status = %d, want %d", postRec.Code, http.StatusCreated)
	}
	if originCalls.Load() != 1 {
		t.Errorf("originCalls after POST = %d, want 1", originCalls.Load())
	}
}

func TestPurge_StoreServeCacheThenRevalidate(t *testing.T) {
	allowAll := config.PurgeConfig{
		Enable: true,
		AllowFuncs: []func(*http.Request) (bool, error){
			func(*http.Request) (bool, error) { return true, nil },
		},
	}

	t.Run("origin returns updated 200", func(t *testing.T) {
		var originCalls atomic.Int32
		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := originCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			if n == 1 {
				_, _ = w.Write([]byte("v1"))
			} else {
				_, _ = w.Write([]byte("v2"))
			}
		})

		handler := newPurgeTestSetup(t, allowAll, origin)

		// 1. Store record in cache
		rec1 := httptest.NewRecorder()
		handler(rec1, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle", nil))
		if rec1.Code != http.StatusOK || rec1.Body.String() != "v1" {
			t.Fatalf("GET 1: code=%d body=%q, want 200 and %q", rec1.Code, rec1.Body.String(), "v1")
		}
		if originCalls.Load() != 1 {
			t.Fatalf("GET 1: originCalls=%d, want 1", originCalls.Load())
		}

		// 2. Serve record from cache
		rec2 := httptest.NewRecorder()
		handler(rec2, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle", nil))
		if rec2.Code != http.StatusOK || rec2.Body.String() != "v1" {
			t.Fatalf("GET 2: code=%d body=%q, want 200 and %q", rec2.Code, rec2.Body.String(), "v1")
		}
		if originCalls.Load() != 1 {
			t.Fatalf("GET 2: originCalls=%d, want 1 (should be served from cache)", originCalls.Load())
		}
		if got := rec2.Header().Get("Cache-Status"); got == "" {
			t.Errorf("GET 2: expected non-empty Cache-Status header")
		} else if !containsHit(got) {
			t.Errorf("GET 2: Cache-Status = %q, want hit", got)
		}

		// 3. Purge the record
		purgeRec := httptest.NewRecorder()
		handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/lifecycle", nil))
		if purgeRec.Code != http.StatusOK {
			t.Fatalf("PURGE: status=%d, want %d", purgeRec.Code, http.StatusOK)
		}
		resp := decodePurgeResponse(t, purgeRec)
		if resp.Status != "purged" {
			t.Fatalf("PURGE: resp.Status=%q, want %q", resp.Status, "purged")
		}
		if originCalls.Load() != 1 {
			t.Fatalf("PURGE: originCalls=%d, want 1", originCalls.Load())
		}

		// 4. Next GET is forced to revalidate and returns updated body
		rec3 := httptest.NewRecorder()
		handler(rec3, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle", nil))
		if rec3.Code != http.StatusOK || rec3.Body.String() != "v2" {
			t.Errorf("GET 3 (post-purge): code=%d body=%q, want 200 and %q", rec3.Code, rec3.Body.String(), "v2")
		}
		if originCalls.Load() != 2 {
			t.Errorf("GET 3 (post-purge): originCalls=%d, want 2 (expected revalidation)", originCalls.Load())
		}

		// 5. Subsequent GET serves the new record from cache
		rec4 := httptest.NewRecorder()
		handler(rec4, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle", nil))
		if rec4.Code != http.StatusOK || rec4.Body.String() != "v2" {
			t.Errorf("GET 4: code=%d body=%q, want 200 and %q", rec4.Code, rec4.Body.String(), "v2")
		}
		if originCalls.Load() != 2 {
			t.Errorf("GET 4: originCalls=%d, want 2 (should be served from cache)", originCalls.Load())
		}
	})

	t.Run("origin returns 304 Not Modified on conditional revalidation", func(t *testing.T) {
		var originCalls atomic.Int32
		var sawIfNoneMatch atomic.Value
		origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := originCalls.Add(1)
			if n > 1 {
				sawIfNoneMatch.Store(r.Header.Get("If-None-Match"))
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1-etag"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("v1"))
		})

		handler := newPurgeTestSetup(t, allowAll, origin)

		// 1. Store record in cache
		rec1 := httptest.NewRecorder()
		handler(rec1, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle-304", nil))
		if rec1.Code != http.StatusOK || rec1.Body.String() != "v1" {
			t.Fatalf("GET 1: code=%d body=%q, want 200 and %q", rec1.Code, rec1.Body.String(), "v1")
		}

		// 2. Serve record from cache
		rec2 := httptest.NewRecorder()
		handler(rec2, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle-304", nil))
		if rec2.Code != http.StatusOK || rec2.Body.String() != "v1" {
			t.Fatalf("GET 2: code=%d body=%q, want 200 and %q", rec2.Code, rec2.Body.String(), "v1")
		}
		if originCalls.Load() != 1 {
			t.Fatalf("GET 2: originCalls=%d, want 1 (should be served from cache)", originCalls.Load())
		}
		if got := rec2.Header().Get("Cache-Status"); !containsHit(got) {
			t.Errorf("GET 2: Cache-Status = %q, want hit", got)
		}

		// 3. Purge the record
		purgeRec := httptest.NewRecorder()
		handler(purgeRec, httptest.NewRequest(methodPurge, "http://example.com/lifecycle-304", nil))
		if purgeRec.Code != http.StatusOK {
			t.Fatalf("PURGE: status=%d, want %d", purgeRec.Code, http.StatusOK)
		}

		// 4. Next GET revalidates with If-None-Match and receives cached body on 304
		rec3 := httptest.NewRecorder()
		handler(rec3, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle-304", nil))
		if rec3.Code != http.StatusOK || rec3.Body.String() != "v1" {
			t.Errorf("GET 3 (post-purge): code=%d body=%q, want 200 and %q", rec3.Code, rec3.Body.String(), "v1")
		}
		if originCalls.Load() != 2 {
			t.Errorf("GET 3 (post-purge): originCalls=%d, want 2 (expected revalidation)", originCalls.Load())
		}
		if got, _ := sawIfNoneMatch.Load().(string); got != `"v1-etag"` {
			t.Errorf("GET 3 (post-purge): origin If-None-Match = %q, want %q", got, `"v1-etag"`)
		}

		// 5. Subsequent GET is served from cache again without hitting origin
		rec4 := httptest.NewRecorder()
		handler(rec4, httptest.NewRequest(http.MethodGet, "http://example.com/lifecycle-304", nil))
		if rec4.Code != http.StatusOK || rec4.Body.String() != "v1" {
			t.Errorf("GET 4: code=%d body=%q, want 200 and %q", rec4.Code, rec4.Body.String(), "v1")
		}
		if originCalls.Load() != 2 {
			t.Errorf("GET 4: originCalls=%d, want 2 (should be served from cache)", originCalls.Load())
		}
	})
}

func containsHit(cacheStatus string) bool {
	return cacheStatus == "hit" || strings.Contains(cacheStatus, "; hit")
}
