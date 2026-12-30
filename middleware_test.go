package mak

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mock_origin "github.com/dotvezz/mak-cache/_test/mock-origin"
	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/headers"
	"github.com/dustin/go-humanize"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

type middlewareTestWant struct {
	status             int
	body               []byte
	cacheStatusNeeds   []string
	cacheStatusAvoids  []string
	originRequestCount *int
}

type middlewareTestStep struct {
	name       string
	req        http.Request
	delay      time.Duration
	resetCount bool
	want       middlewareTestWant
}

func runMiddlewareTestSteps(t *testing.T, steps []middlewareTestStep) {
	t.Helper()

	mockTime := must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z"))
	now = func() time.Time {
		return mockTime
	}
	t.Cleanup(func() {
		now = time.Now
	})

	gotMiddleware := must(New(
		WithConfig(config.Config{
			Timing: config.TimingConfig{
				TTL: 10 * time.Second,
			},
			Storage: []config.StorageConfig{
				{
					Otter: &config.OtterConfig{
						MemoryLimit: must(humanize.ParseBytes("100MB")),
					},
				},
			},
		}),
	))
	mockOrigin := new(mock_origin.MockOrigin)
	handle := gotMiddleware(mockOrigin).ServeHTTP

	// always reset the counter at the beginning of each test group
	mockOrigin.ResetCount()

	for _, tt := range steps {
		t.Run(tt.name, func(t *testing.T) {
			if tt.delay > 0 {
				mockTime = mockTime.Add(tt.delay)
				// Small yield to allow background goroutines (e.g. SWR background refresh) to execute
				time.Sleep(10 * time.Millisecond)
			}
			rec := httptest.NewRecorder()

			handle(rec, &tt.req)

			resp := rec.Result()
			var gotBody []byte
			if resp.Body != nil {
				defer resp.Body.Close()
				gotBody, _ = io.ReadAll(resp.Body)
			}

			if tt.want.status != 0 && resp.StatusCode != tt.want.status {
				t.Errorf("HTTP Status: got %d, want %d", resp.StatusCode, tt.want.status)
			}

			if tt.want.body != nil && !slices.Equal(gotBody, tt.want.body) {
				t.Errorf("HTTP Body:\n  got %s\n want %s", string(gotBody), string(tt.want.body))
			}

			cacheStatus := resp.Header.Values("Cache-Status")
			noCacheStatus := len(cacheStatus) == 0
			wantCacheStatus := len(tt.want.cacheStatusNeeds) > 0

			if noCacheStatus && wantCacheStatus {
				t.Errorf("Cache-Status: header is missing")
			}

			var gotCacheStatus string
			if !noCacheStatus {
				gotCacheStatus = cacheStatus[len(cacheStatus)-1]
			}

			for _, need := range tt.want.cacheStatusNeeds {
				if !strings.Contains(gotCacheStatus, need) {
					t.Errorf("Cache-Status: missing %s, got %s", need, gotCacheStatus)
				}
			}

			for _, avoid := range tt.want.cacheStatusAvoids {
				if strings.Contains(gotCacheStatus, avoid) {
					t.Errorf("Cache-Status: should not contain %s, got %s", avoid, gotCacheStatus)
				}
			}

			if tt.want.originRequestCount != nil && *tt.want.originRequestCount != mockOrigin.RequestCount() {
				t.Errorf("Origin Request Count: got %d, want %d", mockOrigin.RequestCount(), *tt.want.originRequestCount)
			}

			if tt.resetCount {
				mockOrigin.ResetCount()
			}
		})
	}
}

func TestMiddleware_ServeHTTP_ConcurrentMissCollapse(t *testing.T) {
	gotMiddleware := must(New(
		WithConfig(config.Config{
			Timing: config.TimingConfig{
				TTL: 10 * time.Second,
			},
			Storage: []config.StorageConfig{
				{
					Otter: &config.OtterConfig{
						MemoryLimit: must(humanize.ParseBytes("100MB")),
					},
				},
			},
		}),
	))
	mockOrigin := new(mock_origin.MockOrigin)
	handle := gotMiddleware(mockOrigin).ServeHTTP

	const numRequests = 10
	type result struct {
		status      int
		cacheStatus string
	}
	results := make([]result, numRequests)
	var wg sync.WaitGroup
	wg.Add(numRequests)

	for i := 0; i < numRequests; i++ {
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/slow/500?t10=1")),
			}
			handle(rec, &req)
			resp := rec.Result()
			if resp.Body != nil {
				resp.Body.Close()
			}
			cs := resp.Header.Get("Cache-Status")
			results[idx] = result{
				status:      resp.StatusCode,
				cacheStatus: cs,
			}
		}(i)
	}

	wg.Wait()

	hasCollapsed := false
	for _, res := range results {
		if res.status != 200 {
			t.Errorf("HTTP Status: got %d, want 200", res.status)
		}
		if strings.Contains(res.cacheStatus, "collapsed") {
			hasCollapsed = true
		}
	}

	if !hasCollapsed {
		t.Errorf("Cache-Status: expected at least one response to contain 'collapsed'")
	}

	if mockOrigin.RequestCount() != 1 {
		t.Errorf("Origin Request Count: got %d, want 1", mockOrigin.RequestCount())
	}
}

func TestMiddleware_ServeHTTP_VaryAcceptEncoding(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "gzip miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/accept-encoding?t6=1")),
				Header: http.Header{"Accept-Encoding": []string{"gzip"}},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "gzip hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/accept-encoding?t6=1")),
				Header: http.Header{"Accept-Encoding": []string{"gzip"}},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(0),
			},
		},
		{
			name: "br miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/accept-encoding?t6=1")),
				Header: http.Header{"Accept-Encoding": []string{"br"}},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(1),
			},
		},
		{
			name: "br hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/accept-encoding?t6=1")),
				Header: http.Header{"Accept-Encoding": []string{"br"}},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(0),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlPrivate(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss not stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/private?t4=1")),
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				cacheStatusAvoids:  []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "second request not hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/private?t4=1")),
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_SimpleExample(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "inital request miss",
			req: http.Request{
				Method: "GET",
				URL:    &url.URL{Path: "/cacheable"},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"miss"},
				originRequestCount: new(1),
			},
		},
		{
			name: "second request hit",
			req: http.Request{
				Method: "GET",
				URL:    &url.URL{Path: "/cacheable"},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit", "ttl=10", "key=1da3b6a6967c85e0e85ccb735a3bb77d"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_Bypasses(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "post bypasses cache",
			req: http.Request{
				Method: http.MethodPost,
				URL:    &url.URL{Path: "/thing"},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
		{
			name: "put bypasses cache",
			req: http.Request{
				Method: http.MethodPut,
				URL:    &url.URL{Path: "/thing"},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
		{
			name: "patch bypasses cache",
			req: http.Request{
				Method: http.MethodPatch,
				URL:    &url.URL{Path: "/thing"},
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_BasicMissAndHit(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t1=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t1=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_TTLExpiration(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "initial miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t2=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "expiration after TTL",
			delay: 11 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t2=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlNoStore(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss not stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/no-store?t3=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				cacheStatusAvoids:  []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "second request not hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/no-store?t3=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlMaxAgeOverride(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t5=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "immediate hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t5=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "expired after max-age",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t5=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_VaryStar(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/star?t7=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				originRequestCount: new(1),
			},
		},
		{
			name: "second request miss", // because the first response had vary=* and was uncacheable
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/vary/star?t7=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=bypass"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_ETagConditional(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/etag?t8=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "conditional request matching ETag 304",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/etag?t8=1")),
				Header: http.Header{"If-None-Match": []string{`"test-etag-12345"`}},
			},
			want: middlewareTestWant{
				status:             304,
				originRequestCount: new(1),
			},
		},
		{
			name: "conditional request mismatch ETag 200",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/etag?t8=1")),
				Header: http.Header{"If-None-Match": []string{`"mismatch-etag"`}},
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_NonCacheableHTTPMethods(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "post fwd method",
			req: http.Request{
				Method: http.MethodPost,
				URL:    must(url.Parse("/thing")),
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
		{
			name: "put fwd method",
			req: http.Request{
				Method: http.MethodPut,
				URL:    must(url.Parse("/thing")),
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
		{
			name: "delete fwd method",
			req: http.Request{
				Method: http.MethodDelete,
				URL:    must(url.Parse("/cacheable")),
			},
			resetCount: true,
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_StaleWhileRevalidate(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "initial miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/swr/10?t11=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "stale window request triggers background refresh",
			delay: 2 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/swr/10?t11=1")),
			},
			want: middlewareTestWant{
				status: 200,
			},
		},
		{
			name:  "hit after background refresh completes",
			delay: 1 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/swr/10?t11=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlSMaxAge(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/s-maxage?t12=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "immediate hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/s-maxage?t12=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "expired after s-maxage",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/s-maxage?t12=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlNoCacheResponse(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/no-cache?t13=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				originRequestCount: new(1),
			},
		},
		{
			name: "second request revalidates or not unvalidated hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/no-cache?t13=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlNoCacheRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "store in cache",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t14=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "normal request gets hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t14=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name: "request with no-cache forces origin revalidation",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t14=1")),
				Header: http.Header{"Cache-Control": []string{"no-cache"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlNoStoreRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "request with no-store in request header not stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t15=1")),
				Header: http.Header{"Cache-Control": []string{"no-store"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "subsequent request is miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t15=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_ExpiresPast(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "expires past initial request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/past?t16a=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "expires past second request not a fresh hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/past?t16a=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_ExpiresFuture(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "expires future initial request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/future?t16b=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				originRequestCount: new(1),
			},
		},
		{
			name: "expires future second request hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/future?t16b=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_MaxAgePrecedenceOverExpires(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/max-age-override?t17=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "immediate hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/max-age-override?t17=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "expired after max-age",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/expires/max-age-override?t17=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlMustRevalidate(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored on miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/must-revalidate?t18=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "hit while fresh",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/must-revalidate?t18=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "requires revalidation when stale",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/must-revalidate?t18=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_WeakETagConditional(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "initial request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/etag/weak?t19=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "conditional request with weak ETag 304",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/etag/weak?t19=1")),
				Header: http.Header{"If-None-Match": []string{`W/"weak-etag-1234"`}},
			},
			want: middlewareTestWant{
				status:             304,
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheInvalidationOnUnsafeMethods(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "prime cache",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/thing?t20=1")),
			},
			want: middlewareTestWant{
				status:             404,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "verify hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/thing?t20=1")),
			},
			want: middlewareTestWant{
				status:             404,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
		{
			name: "send unsafe method POST to target URI",
			req: http.Request{
				Method: http.MethodPost,
				URL:    must(url.Parse("/thing?t20=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=method"},
				originRequestCount: new(2),
			},
		},
		{
			name: "subsequent GET is cache miss after POST invalidation",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/thing?t20=1")),
			},
			want: middlewareTestWant{
				status:             404,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(3),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_UncacheableStatusCode500(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss on first request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/status/500?t21=1")),
			},
			want: middlewareTestWant{
				status:             500,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				originRequestCount: new(1),
			},
		},
		{
			name: "status 500 is not cached",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/status/500?t21=1")),
			},
			want: middlewareTestWant{
				status:             500,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheableStatusCode404(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored on miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/status/404?t22=1")),
			},
			want: middlewareTestWant{
				status:             404,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "hit on second request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/status/404?t22=1")),
			},
			want: middlewareTestWant{
				status:             404,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_AgeHeaderPresenceOnHits(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "first request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t23=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name:  "second request hit after delay",
			delay: 1 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t23=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_HEADMethodCaching(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "prime cache with GET",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t24=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "HEAD request for cached resource",
			req: http.Request{
				Method: http.MethodHead,
				URL:    must(url.Parse("/cacheable?t24=1")),
			},
			want: middlewareTestWant{
				status: 200,
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlMaxAgeZeroRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "prime cache",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t25=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name:  "max-age=0 request forces revalidation",
			delay: 1 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t25=1")),
				Header: http.Header{"Cache-Control": []string{"max-age=0"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlPublic(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/public?t26=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "cache hit",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/public?t26=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_AuthorizedRequestDefault(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "authorized request miss not stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t27=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss"},
				cacheStatusAvoids:  []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "authorized request second request miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cacheable?t27=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_AuthorizedRequestWithPublic(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored when public directive present",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/public?t28=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "cache hit on second request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/public?t28=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_AuthorizedRequestWithSMaxAge(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored when s-maxage directive present",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/s-maxage?t29=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "cache hit on second request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/s-maxage?t29=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_AuthorizedRequestWithMustRevalidate(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored when must-revalidate directive present",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/must-revalidate?t30=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name: "cache hit on second request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/must-revalidate?t30=1")),
				Header: http.Header{"Authorization": []string{"Bearer secret-token-123"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"hit"},
				originRequestCount: new(1),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlMinFreshRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored on miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t31=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "revalidates or miss when remaining freshness < min-fresh",
			delay: 1 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t31=1")),
				Header: http.Header{"Cache-Control": []string{"min-fresh=5"}},
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusAvoids:  []string{"hit"},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlMaxStaleRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored on miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t32=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "serves stale response when max-stale permits",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t32=1")),
				Header: http.Header{"Cache-Control": []string{"max-stale=10"}},
			},
			want: middlewareTestWant{
				status: 200,
			},
		},
	})
}

func TestMiddleware_ServeHTTP_IfModifiedSinceConditional(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "initial request",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/last-modified?t33=1")),
			},
			want: middlewareTestWant{
				status:             200,
				originRequestCount: new(1),
			},
		},
		{
			name: "conditional request with matching Last-Modified",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/last-modified?t33=1")),
				Header: http.Header{"If-Modified-Since": []string{"Wed, 21 Oct 2015 07:28:00 GMT"}},
			},
			want: middlewareTestWant{
				status: 200,
			},
		},
	})
}

func TestMiddleware_ServeHTTP_StaleWhileRevalidateWindowExpiration(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "initial miss and stored",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/swr/10?t34=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd=uri-miss", "stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "forwards to origin after SWR window expires",
			delay: 12 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/swr/10?t34=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"fwd="},
				originRequestCount: new(2),
			},
		},
	})
}

func TestMiddleware_ServeHTTP_CacheControlStaleIfErrorRequest(t *testing.T) {
	runMiddlewareTestSteps(t, []middlewareTestStep{
		{
			name: "stored on miss",
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t36=1")),
			},
			want: middlewareTestWant{
				status:             200,
				cacheStatusNeeds:   []string{"stored"},
				originRequestCount: new(1),
			},
		},
		{
			name:  "header accepted and response returned",
			delay: 3 * time.Second,
			req: http.Request{
				Method: http.MethodGet,
				URL:    must(url.Parse("/cache-control/max-age/2?t36=1")),
				Header: http.Header{"Cache-Control": []string{"stale-if-error=10"}},
			},
			want: middlewareTestWant{
				status: 200,
			},
		},
	})
}

func TestMiddleware_requestRequiresRevalidation(t *testing.T) {
	type args struct {
		reqCC       headers.CacheControl
		entry       *cache.Entry
		requestTime time.Time
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			name: "Default",
			args: args{
				reqCC: headers.CacheControl{},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date: must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-02T00:00:00Z")),
			},
			want: false,
		},
		{
			name: "Revalidate for Cache-Control Min-Fresh",
			args: args{
				reqCC: headers.CacheControl{
					MinFresh: new(must(time.ParseDuration("1h"))),
				},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date: must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-02T00:00:00Z")),
			},
			want: true,
		},
		{
			name: "No-Cache",
			args: args{
				reqCC: headers.CacheControl{
					NoCache: true,
				},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date: must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-02T00:00:00Z")),
			},
			want: true,
		},
		{
			name: "MaxAge exceeded forces revalidation",
			args: args{
				reqCC: headers.CacheControl{
					MaxAge: new(30 * time.Second),
				},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date:    must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
						Expires: must(time.Parse(time.RFC3339, "2023-01-02T00:00:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-01T00:01:00Z")),
			},
			want: true,
		},
		{
			name: "MaxAge satisfied does not force revalidation",
			args: args{
				reqCC: headers.CacheControl{
					MaxAge: new(2 * time.Minute),
				},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date:    must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
						Expires: must(time.Parse(time.RFC3339, "2023-01-02T00:00:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-01T00:01:00Z")),
			},
			want: false,
		},
		{
			name: "MinFresh satisfied does not force revalidation",
			args: args{
				reqCC: headers.CacheControl{
					MinFresh: new(30 * time.Second),
				},
				entry: &cache.Entry{
					Metadata: cache.Metadata{
						Date:    must(time.Parse(time.RFC3339, "2023-01-01T00:00:00Z")),
						Expires: must(time.Parse(time.RFC3339, "2023-01-01T00:05:00Z")),
					},
				},
				requestTime: must(time.Parse(time.RFC3339, "2023-01-01T00:01:00Z")),
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requestRequiresRevalidation(tt.args.reqCC, tt.args.entry, tt.args.requestTime); got != tt.want {
				t.Errorf("requestRequiresRevalidation() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMiddleware_ServeHTTP_KeyHashing(t *testing.T) {
	cases := []struct {
		name    string
		keyCfg  config.CacheKeyConfig
		wantKey string
	}{
		{
			name:    "default MD5",
			keyCfg:  config.CacheKeyConfig{},
			wantKey: "key=1da3b6a6967c85e0e85ccb735a3bb77d",
		},
		{
			name:    "FNVHash",
			keyCfg:  config.CacheKeyConfig{FNVHash: true},
			wantKey: "key=" + cache.NewKeygen(httptest.NewRequest(http.MethodGet, "/cacheable", nil), &config.Config{Key: config.CacheKeyConfig{FNVHash: true}}).String(),
		},
		{
			name:    "NoHash",
			keyCfg:  config.CacheKeyConfig{NoHash: true},
			wantKey: "key=" + cache.NewKeygen(httptest.NewRequest(http.MethodGet, "/cacheable", nil), &config.Config{Key: config.CacheKeyConfig{NoHash: true}}).String(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mw := must(New(WithConfig(config.Config{
				Timing: config.TimingConfig{TTL: 10 * time.Second},
				Key:    tc.keyCfg,
				Storage: []config.StorageConfig{
					{Otter: &config.OtterConfig{MemoryLimit: must(humanize.ParseBytes("10MB"))}},
				},
			})))
			handle := mw(new(mock_origin.MockOrigin)).ServeHTTP

			rec := httptest.NewRecorder()
			handle(rec, httptest.NewRequest(http.MethodGet, "/cacheable", nil))
			cs := rec.Result().Header.Get("Cache-Status")
			if !strings.Contains(cs, tc.wantKey) {
				t.Errorf("Cache-Status = %q, want substring %q", cs, tc.wantKey)
			}
		})
	}
}

func TestMiddleware_ServeHTTP_OverrideCacheControlHeaders(t *testing.T) {
	t.Run("OverrideOriginCacheControl caches no-store origin response", func(t *testing.T) {
		mw := must(New(WithConfig(config.Config{
			Timing:  config.TimingConfig{TTL: 10 * time.Second},
			Headers: config.HeadersConfig{OverrideOriginCacheControl: true},
			Storage: []config.StorageConfig{
				{Otter: &config.OtterConfig{MemoryLimit: must(humanize.ParseBytes("10MB"))}},
			},
		})))
		mockOrigin := new(mock_origin.MockOrigin)
		handle := mw(mockOrigin).ServeHTTP

		rec1 := httptest.NewRecorder()
		handle(rec1, httptest.NewRequest(http.MethodGet, "/cache-control/no-store?override_origin=1", nil))
		if got := rec1.Result().Header.Get("Cache-Status"); !strings.Contains(got, "stored") {
			t.Errorf("first request Cache-Status = %q, want 'stored'", got)
		}

		rec2 := httptest.NewRecorder()
		handle(rec2, httptest.NewRequest(http.MethodGet, "/cache-control/no-store?override_origin=1", nil))
		if got := rec2.Result().Header.Get("Cache-Status"); !strings.Contains(got, "hit") {
			t.Errorf("second request Cache-Status = %q, want 'hit'", got)
		}
		if mockOrigin.RequestCount() != 1 {
			t.Errorf("Origin Request Count = %d, want 1", mockOrigin.RequestCount())
		}
	})

	t.Run("OverrideClientCacheControl ignores client no-cache", func(t *testing.T) {
		mw := must(New(WithConfig(config.Config{
			Timing:  config.TimingConfig{TTL: 10 * time.Second},
			Headers: config.HeadersConfig{OverrideClientCacheControl: true},
			Storage: []config.StorageConfig{
				{Otter: &config.OtterConfig{MemoryLimit: must(humanize.ParseBytes("10MB"))}},
			},
		})))
		mockOrigin := new(mock_origin.MockOrigin)
		handle := mw(mockOrigin).ServeHTTP

		rec1 := httptest.NewRecorder()
		handle(rec1, httptest.NewRequest(http.MethodGet, "/cacheable?override_client=1", nil))

		req2 := httptest.NewRequest(http.MethodGet, "/cacheable?override_client=1", nil)
		req2.Header.Set("Cache-Control", "no-cache")
		rec2 := httptest.NewRecorder()
		handle(rec2, req2)
		if got := rec2.Result().Header.Get("Cache-Status"); !strings.Contains(got, "hit") {
			t.Errorf("second request Cache-Status = %q, want 'hit'", got)
		}
		if mockOrigin.RequestCount() != 1 {
			t.Errorf("Origin Request Count = %d, want 1", mockOrigin.RequestCount())
		}
	})
}
