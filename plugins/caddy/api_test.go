package caddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
)

var (
	_ caddy.AdminRouter  = (*AdminRouter)(nil)
	_ caddy.Provisioner  = (*AdminRouter)(nil)
	_ caddy.CleanerUpper = (*Handler)(nil)
)

func newTestProvisionedHandler(t *testing.T, configKey string) *Handler {
	t.Helper()

	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)

	h := &Handler{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		ConfigKey: configKey,
		Config: config.Config{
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
						MemoryLimit: 10_000_000,
					},
				},
			},
		},
	}

	if err := h.Provision(ctx); err != nil {
		t.Fatalf("Provision() unexpected error: %v", err)
	}
	t.Cleanup(func() {
		_ = h.Cleanup()
	})
	return h
}

func newTestAdminRouter(t *testing.T) *AdminRouter {
	t.Helper()

	ctx, cancel := caddy.NewContext(caddy.Context{Context: context.Background()})
	t.Cleanup(cancel)

	router := new(AdminRouter)
	if err := router.Provision(ctx); err != nil {
		t.Fatalf("AdminRouter.Provision() unexpected error: %v", err)
	}
	return router
}

func invokeAdminAPI(t *testing.T, router *AdminRouter, method, rawURL, configKey, pathType string) (*httptest.ResponseRecorder, error) {
	t.Helper()

	req := httptest.NewRequest(method, rawURL, nil)
	if configKey != "" {
		req.SetPathValue("key", configKey)
	}
	if pathType != "" {
		req.SetPathValue("type", pathType)
	}
	rec := httptest.NewRecorder()

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("AdminAPI panicked on %s %s: %v", method, rawURL, r)
			}
		}()
		err = router.AdminAPI(rec, req)
	}()

	return rec, err
}

func serveThroughHandler(t *testing.T, h *Handler, req *http.Request, origin http.HandlerFunc) *http.Response {
	t.Helper()

	rec := httptest.NewRecorder()
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		origin(w, r)
		return nil
	})
	if err := h.ServeHTTP(rec, req, next); err != nil {
		t.Fatalf("ServeHTTP() unexpected error: %v", err)
	}
	return rec.Result()
}

func assertAPIErrorStatus(t *testing.T, err error, wantStatus int) {
	t.Helper()

	if err == nil {
		t.Fatalf("expected caddy.APIError with status %d, got nil", wantStatus)
	}
	var apiErr caddy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected caddy.APIError, got %T (%v)", err, err)
	}
	if apiErr.HTTPStatus != wantStatus {
		t.Errorf("APIError.HTTPStatus = %d, want %d (err = %v, message = %q)", apiErr.HTTPStatus, wantStatus, apiErr.Err, apiErr.Message)
	}
}

func TestQueryToRequest(t *testing.T) {
	t.Run("valid_url_method_and_headers", func(t *testing.T) {
		q := url.Values{
			"url":    {"https://example.com/items/123?foo=bar"},
			"method": {http.MethodGet},
			"header": {
				"Accept:application/json",
				"X-Custom:one",
				"X-Custom:two",
				"MalformedHeaderWithoutColon",
			},
		}

		req, err := queryToRequest(q)
		if err != nil {
			t.Fatalf("queryToRequest() unexpected error: %v", err)
		}
		if req.URL == nil || req.URL.String() != "https://example.com/items/123?foo=bar" {
			t.Errorf("req.URL = %v, want %q", req.URL, "https://example.com/items/123?foo=bar")
		}
		if req.Method != http.MethodGet {
			t.Errorf("req.Method = %q, want %q", req.Method, http.MethodGet)
		}
		if got := req.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept header = %q, want %q", got, "application/json")
		}
		wantCustom := []string{"one", "two"}
		if got := req.Header.Values("X-Custom"); !slices.Equal(got, wantCustom) {
			t.Errorf("X-Custom headers = %v, want %v", got, wantCustom)
		}
	})

	t.Run("invalid_url", func(t *testing.T) {
		q := url.Values{
			"url": {"://invalid-url"},
		}
		if _, err := queryToRequest(q); err == nil {
			t.Errorf("queryToRequest() with invalid URL: expected error, got nil")
		}
	})
}

func TestCaddyAdminAPIModuleRegistration(t *testing.T) {
	adminModules := caddy.GetModules("admin.api")
	var found bool
	for _, m := range adminModules {
		if string(m.ID) == adminModuleID {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected module %q to be registered with Caddy, registered admin.api modules: %v", adminModuleID, adminModules)
	}
}

func TestAdminRouter_Routes_ServeMuxMatching(t *testing.T) {
	router := newTestAdminRouter(t)
	routes := router.Routes()
	if len(routes) == 0 {
		t.Fatalf("Routes() returned no routes")
	}

	// Caddy mounts AdminRoute patterns directly onto an http.ServeMux.
	mux := http.NewServeMux()
	var handlerCalled atomic.Bool
	for _, route := range routes {
		r := route
		mux.Handle(r.Pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			handlerCalled.Store(true)
			if err := r.Handler.ServeHTTP(w, req); err != nil {
				var apiErr caddy.APIError
				if errors.As(err, &apiErr) && apiErr.HTTPStatus != 0 {
					w.WriteHeader(apiErr.HTTPStatus)
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			}
		}))
	}

	for _, profileKey := range []string{"default", "api"} {
		t.Run(profileKey, func(t *testing.T) {
			_ = newTestProvisionedHandler(t, profileKey)
			handlerCalled.Store(false)

			target := fmt.Sprintf("http://localhost:2019/mak_cache/%s/groups?tls=false&host=example.com&name=test", profileKey)
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if !handlerCalled.Load() {
				t.Errorf("request to %s did not match registered route pattern(s) %+v (ServeMux status = %d)", target, routes, rec.Code)
			}
		})
	}
}

func TestAdminRouter_Provision_InitializesLoggerForAdminAPI(t *testing.T) {
	_ = newTestProvisionedHandler(t, "default")
	router := newTestAdminRouter(t)

	// Trigger an error path in AdminAPI to ensure error logging does not panic with nil Logger.
	_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?tls=invalid", "default", "groups")
	if err == nil {
		t.Errorf("expected error for invalid tls parameter, got nil")
	}
}

func TestAdminRouter_AdminAPI_UnknownKeyTypeAndUnsupportedMethods(t *testing.T) {
	_ = newTestProvisionedHandler(t, "default")
	router := newTestAdminRouter(t)

	t.Run("unknown_key", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/nonexistent/groups?tls=false&host=example.com&name=g", "nonexistent", "groups")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	t.Run("unknown_type", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/unknown", "default", "unknown")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	for _, typ := range []string{"groups", "resources"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch} {
			t.Run(fmt.Sprintf("%s_%s", method, typ), func(t *testing.T) {
				rec, err := invokeAdminAPI(t, router, method, "/mak_cache/default/"+typ, "default", typ)
				if err == nil {
					t.Fatalf("expected error (405 Method Not Allowed) for %s on %s, got nil (status=%d, body=%q)", method, typ, rec.Code, rec.Body.String())
				}
				assertAPIErrorStatus(t, err, http.StatusMethodNotAllowed)
			})
		}
	}
}

func TestAdminRouter_AdminAPI_Resources(t *testing.T) {
	h := newTestProvisionedHandler(t, "default")
	router := newTestAdminRouter(t)

	var version atomic.Int32
	version.Store(1)

	origin := func(w http.ResponseWriter, r *http.Request) {
		v := version.Load()
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"articles"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "article-v%d", v)
	}

	resourceQuery := "url=" + url.QueryEscape("http://example.com/articles/1") + "&method=GET"

	t.Run("get_not_found", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/resources?"+resourceQuery, "default", "resources")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	t.Run("delete_not_found", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/default/resources?"+resourceQuery, "default", "resources")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	t.Run("invalid_url_query", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/resources?url=%3A%2F%2Fbad", "default", "resources")
		if err == nil {
			t.Errorf("expected error for invalid url query parameter, got nil")
		}
	})

	t.Run("missing_url_query_does_not_panic", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/resources", "default", "resources")
		if err == nil {
			t.Errorf("expected error/miss when url query parameter is omitted, got nil")
		}
	})

	// Prime cache via ServeHTTP.
	primeResp := serveThroughHandler(t, h, httptest.NewRequest(http.MethodGet, "http://example.com/articles/1", nil), origin)
	_ = primeResp.Body.Close()

	t.Run("get_cached_resource", func(t *testing.T) {
		rec, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/resources?"+resourceQuery, "default", "resources")
		if err != nil {
			t.Fatalf("GET cached resource unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var rd resourceData
		if err := json.NewDecoder(rec.Body).Decode(&rd); err != nil {
			t.Fatalf("failed to decode resourceData JSON: %v", err)
		}
		if !slices.Equal(rd.CacheGroups, []string{"articles"}) {
			t.Errorf("rd.CacheGroups = %v, want [articles]", rd.CacheGroups)
		}
		if rd.Date.IsZero() || rd.Expires.IsZero() || rd.EvictAt.IsZero() {
			t.Errorf("expected non-zero Date/Expires/EvictAt, got %+v", rd)
		}
		if rd.NeedsRevalidation {
			t.Errorf("rd.NeedsRevalidation = true, want false")
		}
	})

	t.Run("delete_cached_resource_invalidates", func(t *testing.T) {
		version.Store(2)

		rec, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/default/resources?"+resourceQuery, "default", "resources")
		if err != nil {
			t.Fatalf("DELETE cached resource unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var res invalidationResult
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("failed to decode invalidationResult JSON: %v", err)
		}
		if !res.Success {
			t.Errorf("res.Success = false, want true")
		}
		if res.Summary != "Resource marked invalid" {
			t.Errorf("res.Summary = %q, want %q", res.Summary, "Resource marked invalid")
		}

		// Verify next GET through middleware revalidates and returns v2.
		afterResp := serveThroughHandler(t, h, httptest.NewRequest(http.MethodGet, "http://example.com/articles/1", nil), origin)
		defer afterResp.Body.Close()
		body, _ := io.ReadAll(afterResp.Body)
		if string(body) != "article-v2" {
			t.Errorf("GET body after resource invalidation = %q, want %q", string(body), "article-v2")
		}
	})
}

func TestAdminRouter_AdminAPI_Groups(t *testing.T) {
	h := newTestProvisionedHandler(t, "default")
	router := newTestAdminRouter(t)

	var version atomic.Int32
	version.Store(1)

	origin := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"products"`)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "product-v%d", version.Load())
	}

	groupQuery := "tls=false&host=example.com&name=products"

	t.Run("invalid_tls_param", func(t *testing.T) {
		if _, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?tls=notabool&host=example.com&name=products", "default", "groups"); err == nil {
			t.Errorf("GET groups with invalid tls: expected error, got nil")
		} else if !strings.Contains(err.Error(), "tls") {
			t.Errorf("GET groups with invalid tls: expected tls parse error, got %v", err)
		}

		if _, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/default/groups?tls=notabool&host=example.com&name=products", "default", "groups"); err == nil {
			t.Errorf("DELETE groups with invalid tls: expected error, got nil")
		} else if !strings.Contains(err.Error(), "tls") {
			t.Errorf("DELETE groups with invalid tls: expected tls parse error, got %v", err)
		}
	})

	t.Run("get_not_found", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?"+groupQuery, "default", "groups")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	t.Run("delete_not_found", func(t *testing.T) {
		_, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/default/groups?"+groupQuery, "default", "groups")
		assertAPIErrorStatus(t, err, http.StatusNotFound)
	})

	// Prime cache and initialize "products" group on http://example.com.
	primeResp := serveThroughHandler(t, h, httptest.NewRequest(http.MethodGet, "http://example.com/products/1", nil), origin)
	_ = primeResp.Body.Close()

	t.Run("get_existing_group", func(t *testing.T) {
		rec, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?"+groupQuery, "default", "groups")
		if err != nil {
			t.Fatalf("GET existing group unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var gd groupData
		if err := json.NewDecoder(rec.Body).Decode(&gd); err != nil {
			t.Fatalf("failed to decode groupData JSON: %v", err)
		}
		if gd.Name != "products" {
			t.Errorf("gd.Name = %q, want %q", gd.Name, "products")
		}
		if gd.Origin != "httpexample.com" {
			t.Errorf("gd.Origin = %q, want %q", gd.Origin, "httpexample.com")
		}
		if gd.Revision != 0 {
			t.Errorf("gd.Revision = %d, want 0", gd.Revision)
		}
	})

	t.Run("delete_existing_group_via_AdminAPI", func(t *testing.T) {
		version.Store(2)

		rec, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/default/groups?"+groupQuery, "default", "groups")
		if err != nil {
			t.Fatalf("DELETE existing group unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var res invalidationResult
		if err := json.NewDecoder(rec.Body).Decode(&res); err != nil {
			t.Fatalf("failed to decode invalidationResult JSON: %v", err)
		}
		if !res.Success {
			t.Errorf("res.Success = false, want true")
		}
		if res.Summary != "Group revision incremented" {
			t.Errorf("res.Summary = %q, want %q", res.Summary, "Group revision incremented")
		}

		// Verify group revision incremented to 1.
		getRec, getErr := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?"+groupQuery, "default", "groups")
		if getErr != nil {
			t.Fatalf("GET group after DELETE unexpected error: %v", getErr)
		}
		var gd groupData
		if err := json.NewDecoder(getRec.Body).Decode(&gd); err != nil {
			t.Fatalf("failed to decode groupData JSON: %v", err)
		}
		if gd.Revision != 1 {
			t.Errorf("gd.Revision after DELETE = %d, want 1", gd.Revision)
		}

		// Verify cached response in group was invalidated.
		afterResp := serveThroughHandler(t, h, httptest.NewRequest(http.MethodGet, "http://example.com/products/1", nil), origin)
		defer afterResp.Body.Close()
		body, _ := io.ReadAll(afterResp.Body)
		if string(body) != "product-v2" {
			t.Errorf("GET body after group invalidation = %q, want %q", string(body), "product-v2")
		}
	})

	t.Run("adminInvalidateGroup_result", func(t *testing.T) {
		q := url.Values{
			"tls":  {"false"},
			"host": {"example.com"},
			"name": {"products"},
		}
		res, err := h.adminInvalidateGroup(context.Background(), q)
		if err != nil {
			t.Fatalf("adminInvalidateGroup() unexpected error: %v", err)
		}
		if !res.Success {
			t.Errorf("adminInvalidateGroup() res.Success = false, want true")
		}
		if res.Summary != "Group revision incremented" {
			t.Errorf("adminInvalidateGroup() res.Summary = %q, want %q", res.Summary, "Group revision incremented")
		}
	})

	t.Run("case_sensitive_group_name_and_insensitive_host", func(t *testing.T) {
		rec, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?tls=false&host=EXAMPLE.COM&name=products", "default", "groups")
		if err != nil {
			t.Fatalf("GET group with uppercase host unexpected error: %v", err)
		}
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		_, errWrongCase := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/default/groups?tls=false&host=example.com&name=Products", "default", "groups")
		assertAPIErrorStatus(t, errWrongCase, http.StatusNotFound)
	})
}

func TestAdminRouter_ReloadCleanupSafety(t *testing.T) {
	router := newTestAdminRouter(t)

	// Simulate Caddy reload order: old handler provisioned, then new handler provisioned
	// BEFORE old handler's Cleanup() runs.
	oldHandler := newTestProvisionedHandler(t, "reload_key")
	newHandler := newTestProvisionedHandler(t, "reload_key")

	if err := oldHandler.Cleanup(); err != nil {
		t.Fatalf("oldHandler.Cleanup() unexpected error: %v", err)
	}

	origin := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=60")
		w.Header().Set("Cache-Groups", `"live"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}
	resp := serveThroughHandler(t, newHandler, httptest.NewRequest(http.MethodGet, "http://example.com/live", nil), origin)
	_ = resp.Body.Close()

	rec, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/reload_key/groups?tls=false&host=example.com&name=live", "reload_key", "groups")
	if err != nil {
		t.Fatalf("GET group on newHandler after oldHandler.Cleanup() failed: %v", err)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestAdminRouter_FanOut(t *testing.T) {
	router := newTestAdminRouter(t)

	t.Run("unshared_inline_handlers", func(t *testing.T) {
		h1 := newTestProvisionedHandler(t, "inline_default")
		h2 := newTestProvisionedHandler(t, "inline_default")

		var v1, v2 atomic.Int32
		v1.Store(1)
		v2.Store(1)

		origin1 := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"site1-group", "common"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "site1-v%d", v1.Load())
		}
		origin2 := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"site2-group", "common"`)
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "site2-v%d", v2.Load())
		}

		_ = serveThroughHandler(t, h1, httptest.NewRequest(http.MethodGet, "http://site1.example.com/a", nil), origin1).Body.Close()
		_ = serveThroughHandler(t, h2, httptest.NewRequest(http.MethodGet, "http://site2.example.com/b", nil), origin2).Body.Close()
		_ = serveThroughHandler(t, h1, httptest.NewRequest(http.MethodGet, "http://shared-host.example.com/x", nil), origin1).Body.Close()
		_ = serveThroughHandler(t, h2, httptest.NewRequest(http.MethodGet, "http://shared-host.example.com/x", nil), origin2).Body.Close()

		// GET fans out to h2 when h1 misses.
		recGet, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/inline_default/groups?tls=false&host=site2.example.com&name=site2-group", "inline_default", "groups")
		if err != nil {
			t.Fatalf("fan-out GET to second inline handler failed: %v", err)
		}
		var gd groupData
		if err := json.NewDecoder(recGet.Body).Decode(&gd); err != nil {
			t.Fatalf("decode groupData: %v", err)
		}
		if gd.Name != "site2-group" || gd.Revision != 0 {
			t.Errorf("got groupData %+v, want site2-group rev 0", gd)
		}

		// DELETE fans out to h2 even though h1 returns ErrNotFound.
		v2.Store(2)
		if _, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/inline_default/groups?tls=false&host=site2.example.com&name=site2-group", "inline_default", "groups"); err != nil {
			t.Fatalf("fan-out DELETE to second inline handler failed: %v", err)
		}
		afterSite2 := serveThroughHandler(t, h2, httptest.NewRequest(http.MethodGet, "http://site2.example.com/b", nil), origin2)
		b2, _ := io.ReadAll(afterSite2.Body)
		_ = afterSite2.Body.Close()
		if string(b2) != "site2-v2" {
			t.Errorf("h2 body after group invalidation = %q, want %q", string(b2), "site2-v2")
		}

		// DELETE on a group present in BOTH isolated inline handlers invalidates both.
		v1.Store(2)
		v2.Store(3)
		if _, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/inline_default/groups?tls=false&host=shared-host.example.com&name=common", "inline_default", "groups"); err != nil {
			t.Fatalf("fan-out DELETE across both inline handlers failed: %v", err)
		}
		if g1, ok := h1.adminAPI.GetGroupData(context.Background(), false, "shared-host.example.com", "common"); !ok || g1.Revision != 1 {
			t.Errorf("h1 common group after fan-out DELETE: ok=%v, gd=%+v; want rev 1", ok, g1)
		}
		if g2, ok := h2.adminAPI.GetGroupData(context.Background(), false, "shared-host.example.com", "common"); !ok || g2.Revision != 1 {
			t.Errorf("h2 common group after fan-out DELETE: ok=%v, gd=%+v; want rev 1", ok, g2)
		}
	})

	t.Run("shared_global_handlers_do_not_double_increment", func(t *testing.T) {
		const sharedKey = "global_shared"
		storage.SharedStorageProviders[sharedKey] = nil
		storage.SharedMetadataProviders[sharedKey] = nil
		storage.SharedGroupDataProviders[sharedKey] = nil
		t.Cleanup(func() {
			delete(storage.SharedStorageProviders, sharedKey)
			delete(storage.SharedMetadataProviders, sharedKey)
			delete(storage.SharedGroupDataProviders, sharedKey)
		})

		h1 := newTestProvisionedHandler(t, sharedKey)
		_ = newTestProvisionedHandler(t, sharedKey)

		origin := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("Cache-Groups", `"catalog"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("item"))
		}
		_ = serveThroughHandler(t, h1, httptest.NewRequest(http.MethodGet, "http://example.com/item", nil), origin).Body.Close()

		if _, err := invokeAdminAPI(t, router, http.MethodDelete, "/mak_cache/global_shared/groups?tls=false&host=example.com&name=catalog", sharedKey, "groups"); err != nil {
			t.Fatalf("DELETE group on shared global profile failed: %v", err)
		}

		rec, err := invokeAdminAPI(t, router, http.MethodGet, "/mak_cache/global_shared/groups?tls=false&host=example.com&name=catalog", sharedKey, "groups")
		if err != nil {
			t.Fatalf("GET group on shared global profile failed: %v", err)
		}
		var gd groupData
		if err := json.NewDecoder(rec.Body).Decode(&gd); err != nil {
			t.Fatalf("decode groupData: %v", err)
		}
		if gd.Revision != 1 {
			t.Errorf("gd.Revision on shared global profile = %d, want 1 (must not double-increment across handlers)", gd.Revision)
		}
	})
}
