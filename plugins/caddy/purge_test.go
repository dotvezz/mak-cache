package caddy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	mak "github.com/dotvezz/mak-cache"
)

func decodePurgeResponse(t *testing.T, rec *httptest.ResponseRecorder) mak.PurgeResponse {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json")
	}
	var resp mak.PurgeResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode PurgeResponse JSON: %v", err)
	}
	return resp
}

func TestUnmarshalCaddyfile_Purge(t *testing.T) {
	t.Run("enable with allow_for header matcher", func(t *testing.T) {
		input := `mak_cache {
			storage otter {
				memory_limit 10MB
			}
			purge {
				allow_for header X-Purge-Token secret
			}
		}`

		d := caddyfile.NewTestDispenser(input)
		d.Next()

		var h Handler
		if err := h.UnmarshalCaddyfile(d); err != nil {
			t.Fatalf("UnmarshalCaddyfile() unexpected error: %v", err)
		}
		if !h.Config.Purge.Enable {
			t.Errorf("Config.Purge.Enable = false, want true")
		}
		if len(h.PurgeMatcherSets) != 1 {
			t.Fatalf("len(PurgeMatcherSets) = %d, want 1", len(h.PurgeMatcherSets))
		}
	})

	t.Run("allow_purge alias and disable", func(t *testing.T) {
		input := `mak_cache {
			allow_purge {
				disable
			}
		}`

		d := caddyfile.NewTestDispenser(input)
		d.Next()

		var h Handler
		if err := h.UnmarshalCaddyfile(d); err != nil {
			t.Fatalf("UnmarshalCaddyfile() unexpected error: %v", err)
		}
		if h.Config.Purge.Enable {
			t.Errorf("Config.Purge.Enable = true, want false")
		}
	})

	t.Run("unknown purge subkey", func(t *testing.T) {
		input := `mak_cache {
			purge {
				bogus
			}
		}`

		d := caddyfile.NewTestDispenser(input)
		d.Next()

		var h Handler
		if err := h.UnmarshalCaddyfile(d); err == nil {
			t.Error("expected error for unknown purge subkey, got nil")
		}
	})
}

func newCaddyRequest(method, target string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	ctx := context.WithValue(req.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer())
	return req.WithContext(ctx)
}

func TestHandler_PurgeWithHeaderMatcher(t *testing.T) {
	input := `mak_cache {
		storage otter {
			memory_limit 10MB
		}
		timing {
			ttl 60s
		}
		refresh {
			disable true
		}
		purge {
			allow_for header X-Purge-Token secret
		}
	}`

	d := caddyfile.NewTestDispenser(input)
	d.Next()

	h := new(Handler)
	if err := h.UnmarshalCaddyfile(d); err != nil {
		t.Fatalf("UnmarshalCaddyfile() unexpected error: %v", err)
	}

	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	defer cancel()
	if err := h.Provision(ctx); err != nil {
		t.Fatalf("Provision() unexpected error: %v", err)
	}
	defer func() { _ = h.Cleanup() }()

	var originCalls atomic.Int32
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		n := originCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		if n == 1 {
			_, _ = w.Write([]byte("v1"))
		} else {
			_, _ = w.Write([]byte("v2"))
		}
		return nil
	})

	// 1. Populate cache
	rec1 := httptest.NewRecorder()
	if err := h.ServeHTTP(rec1, newCaddyRequest(http.MethodGet, "http://example.com/resource"), next); err != nil {
		t.Fatalf("GET 1 ServeHTTP() error: %v", err)
	}
	if rec1.Code != http.StatusOK || rec1.Body.String() != "v1" || originCalls.Load() != 1 {
		t.Fatalf("GET 1: code=%d body=%q originCalls=%d, want 200, %q, 1", rec1.Code, rec1.Body.String(), originCalls.Load(), "v1")
	}

	// 2. Verify served from cache
	rec2 := httptest.NewRecorder()
	if err := h.ServeHTTP(rec2, newCaddyRequest(http.MethodGet, "http://example.com/resource"), next); err != nil {
		t.Fatalf("GET 2 ServeHTTP() error: %v", err)
	}
	if rec2.Code != http.StatusOK || rec2.Body.String() != "v1" || originCalls.Load() != 1 {
		t.Fatalf("GET 2: code=%d body=%q originCalls=%d, want 200, %q, 1", rec2.Code, rec2.Body.String(), originCalls.Load(), "v1")
	}

	// 3. PURGE attempt with missing/wrong header (matcher miss) should fail with 403
	missReq := newCaddyRequest("PURGE", "http://example.com/resource")
	missReq.Header.Set("X-Purge-Token", "wrong")
	missRec := httptest.NewRecorder()
	if err := h.ServeHTTP(missRec, missReq, next); err != nil {
		t.Fatalf("PURGE miss ServeHTTP() error: %v", err)
	}
	if missRec.Code != http.StatusForbidden {
		t.Errorf("PURGE miss status = %d, want %d", missRec.Code, http.StatusForbidden)
	}
	missResp := decodePurgeResponse(t, missRec)
	if missResp.Status != http.StatusText(http.StatusForbidden) {
		t.Errorf("PURGE miss resp.Status = %q, want %q", missResp.Status, http.StatusText(http.StatusForbidden))
	}

	// Record must still be served from cache after failed PURGE
	rec3 := httptest.NewRecorder()
	if err := h.ServeHTTP(rec3, newCaddyRequest(http.MethodGet, "http://example.com/resource"), next); err != nil {
		t.Fatalf("GET 3 ServeHTTP() error: %v", err)
	}
	if originCalls.Load() != 1 {
		t.Errorf("GET 3: originCalls=%d, want 1 (should still be cached after matcher miss)", originCalls.Load())
	}

	// 4. PURGE attempt with matching header (matcher hit) should succeed with 200
	hitReq := newCaddyRequest("PURGE", "http://example.com/resource")
	hitReq.Header.Set("X-Purge-Token", "secret")
	hitRec := httptest.NewRecorder()
	if err := h.ServeHTTP(hitRec, hitReq, next); err != nil {
		t.Fatalf("PURGE hit ServeHTTP() error: %v", err)
	}
	if hitRec.Code != http.StatusOK {
		t.Errorf("PURGE hit status = %d, want %d", hitRec.Code, http.StatusOK)
	}
	hitResp := decodePurgeResponse(t, hitRec)
	if hitResp.Status != "purged" {
		t.Errorf("PURGE hit resp.Status = %q, want %q", hitResp.Status, "purged")
	}

	// 5. Next GET must revalidate against origin and return updated content
	rec4 := httptest.NewRecorder()
	if err := h.ServeHTTP(rec4, newCaddyRequest(http.MethodGet, "http://example.com/resource"), next); err != nil {
		t.Fatalf("GET 4 ServeHTTP() error: %v", err)
	}
	if rec4.Code != http.StatusOK || rec4.Body.String() != "v2" {
		t.Errorf("GET 4: code=%d body=%q, want 200 and %q", rec4.Code, rec4.Body.String(), "v2")
	}
	if originCalls.Load() != 2 {
		t.Errorf("GET 4: originCalls=%d, want 2 (expected revalidation after purge)", originCalls.Load())
	}
}
