package cache

import (
	"bytes"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/responses"
)

func dyn(s string) string {
	return strings.Clone(s)
}

func dynSlice(ss []string) []string {
	res := make([]string, len(ss))
	for i := range ss {
		res[i] = dyn(ss[i])
	}
	return res
}

func measureAlloc[T any](n int, factory func() *T) uint64 {
	slice := make([]*T, n)
	runtime.GC()
	var ms1 runtime.MemStats
	runtime.ReadMemStats(&ms1)

	for i := 0; i < n; i++ {
		slice[i] = factory()
	}

	var ms2 runtime.MemStats
	runtime.ReadMemStats(&ms2)

	runtime.KeepAlive(slice)

	if ms2.TotalAlloc > ms1.TotalAlloc {
		return (ms2.TotalAlloc - ms1.TotalAlloc) / uint64(n)
	}
	return 0
}

func measureHeapAllocation(n int, factory func() *Entry) uint64 {
	return measureAlloc(n, factory)
}

func TestHeapSizeAccuracy(t *testing.T) {
	tests := []struct {
		name      string
		threshold float64
		factory   func() *Entry
	}{
		{
			name:      "Minimal / Empty Entry",
			threshold: 0.70,
			factory: func() *Entry {
				e := &Entry{
					Status:  204,
					Body:    nil,
					Headers: nil,
					Metadata: Metadata{
						Date:    time.Now(),
						Expires: time.Now().Add(time.Minute),
						Evict:   time.Now().Add(time.Minute),
					},
				}
				e.RefreshHeapSize()
				return e
			},
		},
		{
			name:      "Small CSS Asset (512B)",
			threshold: 0.25,
			factory: func() *Entry {
				e := &Entry{
					Status: 200,
					Body:   bytes.Repeat([]byte("body{color:#333;margin:0;}"), 18),
					Headers: [][2]string{
						{dyn("Content-Type"), dyn("text/css; charset=utf-8")},
						{dyn("Cache-Control"), dyn("public, max-age=86400")},
						{dyn("ETag"), dyn("\"css-v1.2.3-hash\"")},
					},
					Metadata: Metadata{
						ETag:         dyn("\"css-v1.2.3-hash\""),
						Vary:         dynSlice([]string{"accept-encoding"}),
						CacheControl: dynSlice([]string{"public", "max-age=86400"}),
						Date:         time.Now(),
						Expires:      time.Now().Add(24 * time.Hour),
						Evict:        time.Now().Add(24 * time.Hour),
					},
				}
				e.RefreshHeapSize()
				return e
			},
		},
		{
			name:      "Medium JSON API Response (4KB)",
			threshold: 0.15,
			factory: func() *Entry {
				headers := [][2]string{
					{dyn("Content-Type"), dyn("application/json; charset=utf-8")},
					{dyn("Cache-Control"), dyn("public, max-age=300, s-maxage=600")},
					{dyn("Vary"), dyn("Accept-Encoding, Accept-Language, X-Api-Version")},
					{dyn("X-RateLimit-Limit"), dyn("10000")},
					{dyn("X-RateLimit-Remaining"), dyn("9950")},
					{dyn("X-RateLimit-Reset"), dyn("1600000000")},
					{dyn("Server"), dyn("Caddy/v2.8.4")},
					{dyn("Set-Cookie"), dyn("session=abcdef1234567890; Path=/; Secure; HttpOnly")},
					{dyn("Set-Cookie"), dyn("pref_lang=en-US; Path=/")},
				}
				e := &Entry{
					Status:  200,
					Body:    bytes.Repeat([]byte(`{"id":101,"name":"widget","properties":["fast","secure","cacheable"]},`), 60),
					Headers: headers,
					Metadata: Metadata{
						ETag:         dyn("\"W/api-v2-widget-101\""),
						Vary:         dynSlice([]string{"accept-encoding", "accept-language", "x-api-version"}),
						CacheControl: dynSlice([]string{"public", "max-age=300", "s-maxage=600"}),
						Variants:     dynSlice([]string{"/api/v2/widget/101/details", "/api/v2/widget/101/metrics"}),
						Date:         time.Now(),
						Expires:      time.Now().Add(5 * time.Minute),
						Evict:        time.Now().Add(10 * time.Minute),
					},
				}
				e.RefreshHeapSize()
				return e
			},
		},
		{
			name:      "Large Binary Image Payload (64KB)",
			threshold: 0.05,
			factory: func() *Entry {
				e := &Entry{
					Status: 200,
					Body:   bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, 8192),
					Headers: [][2]string{
						{dyn("Content-Type"), dyn("image/png")},
						{dyn("Content-Length"), dyn("65536")},
						{dyn("Cache-Control"), dyn("public, max-age=31536000, immutable")},
						{dyn("ETag"), dyn("\"img-sha256-9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08\"")},
					},
					Metadata: Metadata{
						ETag:         dyn("\"img-sha256-9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08\""),
						CacheControl: dynSlice([]string{"public", "max-age=31536000", "immutable"}),
						Date:         time.Now(),
						Expires:      time.Now().Add(365 * 24 * time.Hour),
						Evict:        time.Now().Add(365 * 24 * time.Hour),
					},
				}
				e.RefreshHeapSize()
				return e
			},
		},
		{
			name:      "Vary-Heavy Entry with Many Links",
			threshold: 0.15,
			factory: func() *Entry {
				vary := dynSlice([]string{
					"accept", "accept-encoding", "accept-language", "authorization",
					"cookie", "origin", "x-requested-with", "x-custom-tenant",
				})
				links := make([]string, 20)
				for i := range links {
					links[i] = "/linked/resource/path/item/" + strconv.Itoa(i)
				}
				e := &Entry{
					Status: 200,
					Body:   bytes.Repeat([]byte("html-data-chunk-payload-"), 40),
					Headers: [][2]string{
						{dyn("Content-Type"), dyn("text/html; charset=utf-8")},
						{dyn("Vary"), dyn("Accept, Accept-Encoding, Accept-Language, Authorization, Cookie, Origin, X-Requested-With, X-Custom-Tenant")},
					},
					Metadata: Metadata{
						ETag:         dyn("\"heavy-vary-etag-v1\""),
						Vary:         vary,
						CacheControl: dynSlice([]string{"public", "max-age=60"}),
						Variants:     links,
						Date:         time.Now(),
						Expires:      time.Now().Add(time.Minute),
						Evict:        time.Now().Add(time.Minute),
					},
				}
				e.RefreshHeapSize()
				return e
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sample := tt.factory()
			estimated := float64(sample.HeapSize())

			const iterations = 5000
			actual := float64(measureHeapAllocation(iterations, tt.factory))

			t.Logf("[%s] Estimated HeapSize(): %.0f bytes, Actual measured TotalAlloc: %.0f bytes", tt.name, estimated, actual)

			if actual > 0 {
				diff := math.Abs(estimated - actual)
				ratio := diff / actual
				t.Logf("[%s] Absolute Difference: %.0f bytes (%.2f%%)", tt.name, diff, ratio*100)

				if ratio > tt.threshold {
					t.Errorf("[%s] HeapSize estimate %.0f bytes deviated by %.2f%% from actual measured heap alloc %.0f bytes (threshold: %.0f%%)",
						tt.name, estimated, ratio*100, actual, tt.threshold*100)
				}
			}
		})
	}
}

func TestEntry_GetHeader(t *testing.T) {
	entry := &Entry{
		Headers: [][2]string{
			{"Content-Type", "text/html"},
			{"Set-Cookie", "session=abc"},
			{"Set-Cookie", "theme=dark"},
		},
	}

	t.Run("single header match", func(t *testing.T) {
		vals := entry.GetHeader("content-type")
		if len(vals) != 1 || vals[0] != "text/html" {
			t.Errorf("GetHeader('content-type') = %v, want ['text/html']", vals)
		}
	})

	t.Run("multiple header matches", func(t *testing.T) {
		vals := entry.GetHeader("Set-Cookie")
		if len(vals) != 2 || vals[0] != "session=abc" || vals[1] != "theme=dark" {
			t.Errorf("GetHeader('Set-Cookie') = %v, want ['session=abc', 'theme=dark']", vals)
		}
	})

	t.Run("non-existent header", func(t *testing.T) {
		vals := entry.GetHeader("X-Missing")
		if len(vals) != 0 {
			t.Errorf("GetHeader('X-Missing') = %v, want empty", vals)
		}
	})

	t.Run("case-insensitive lookup", func(t *testing.T) {
		vals := entry.GetHeader("SET-COOKIE")
		if len(vals) != 2 || vals[0] != "session=abc" || vals[1] != "theme=dark" {
			t.Errorf("GetHeader('SET-COOKIE') = %v, want ['session=abc', 'theme=dark']", vals)
		}
	})

	t.Run("nil headers slice", func(t *testing.T) {
		empty := &Entry{}
		if vals := empty.GetHeader("Content-Type"); len(vals) != 0 {
			t.Errorf("GetHeader on nil Headers = %v, want empty", vals)
		}
	})
}

func TestEntry_FromResponse(t *testing.T) {
	t.Run("populates status, body, and headers including multi-value headers", func(t *testing.T) {
		rec := responses.NewRecorder()
		rec.Header().Set("Content-Type", "application/json")
		rec.Header().Add("Vary", "Accept-Encoding")
		rec.Header().Add("Set-Cookie", "a=1")
		rec.Header().Add("Set-Cookie", "b=2")
		rec.WriteHeader(http.StatusOK)
		_, _ = rec.Write([]byte(`{"status":"ok"}`))

		entry := &Entry{
			Status:  http.StatusInternalServerError,
			Body:    []byte("stale"),
			Headers: [][2]string{{"X-Old", "stale"}},
		}
		entry.FromResponse(rec)

		if entry.Status != http.StatusOK {
			t.Errorf("Status = %d, want 200", entry.Status)
		}
		if string(entry.Body) != `{"status":"ok"}` {
			t.Errorf("Body = %q, want '{\"status\":\"ok\"}'", string(entry.Body))
		}
		if len(entry.GetHeader("Content-Type")) != 1 || entry.GetHeader("Content-Type")[0] != "application/json" {
			t.Errorf("Content-Type header mismatch = %v", entry.GetHeader("Content-Type"))
		}
		if cookies := entry.GetHeader("Set-Cookie"); len(cookies) != 2 || cookies[0] != "a=1" || cookies[1] != "b=2" {
			t.Errorf("Set-Cookie headers = %v, want ['a=1', 'b=2']", cookies)
		}
		if old := entry.GetHeader("X-Old"); len(old) != 0 {
			t.Errorf("expected previous headers to be replaced, still got X-Old = %v", old)
		}
	})

	t.Run("empty body response", func(t *testing.T) {
		rec := responses.NewRecorder()
		rec.WriteHeader(http.StatusNoContent)

		entry := &Entry{}
		entry.FromResponse(rec)

		if entry.Status != http.StatusNoContent {
			t.Errorf("Status = %d, want %d", entry.Status, http.StatusNoContent)
		}
		if len(entry.Body) != 0 {
			t.Errorf("Body length = %d, want 0", len(entry.Body))
		}
	})
}

func TestEntry_EvictAt(t *testing.T) {
	evict := time.Now().Add(5 * time.Minute)
	entry := &Entry{
		Metadata: Metadata{Evict: evict},
	}
	if got := entry.EvictAt(); !got.Equal(evict) {
		t.Errorf("EvictAt() = %v, want %v", got, evict)
	}
}

func TestEntry_HeapSize(t *testing.T) {
	t.Run("computes lazily when RefreshHeapSize was not called", func(t *testing.T) {
		empty := &Entry{}
		populated := &Entry{
			Status: 200,
			Body:   make([]byte, 1024),
			Headers: [][2]string{
				{"Content-Type", "text/plain"},
			},
			Metadata: Metadata{
				ETag:        `"v1"`,
				CacheGroups: []string{"group-a", "group-b"},
			},
		}

		if empty.HeapSize() < entryBaseHeapSize {
			t.Errorf("empty.HeapSize() = %d, want >= %d", empty.HeapSize(), entryBaseHeapSize)
		}
		if populated.HeapSize() <= empty.HeapSize()+1024 {
			t.Errorf("populated.HeapSize() = %d, expected > %d", populated.HeapSize(), empty.HeapSize()+1024)
		}
	})

	t.Run("caches size and updates on RefreshHeapSize", func(t *testing.T) {
		entry := &Entry{
			Status: 200,
			Body:   []byte("small"),
		}
		initial := entry.HeapSize()

		entry.Body = make([]byte, 4096)
		entry.Headers = [][2]string{{"X-Key", "value"}}
		entry.CacheGroups = []string{"products", "featured"}
		if got := entry.HeapSize(); got != initial {
			t.Errorf("HeapSize() changed before RefreshHeapSize(): got %d, want %d", got, initial)
		}

		entry.RefreshHeapSize()
		grown := entry.HeapSize()
		if grown < initial+4096 {
			t.Errorf("HeapSize() after RefreshHeapSize() = %d, want >= %d", grown, initial+4096)
		}

		entry.Body = nil
		entry.Headers = nil
		entry.CacheGroups = nil
		entry.RefreshHeapSize()
		if shrunk := entry.HeapSize(); shrunk != entryBaseHeapSize {
			t.Errorf("HeapSize() after clearing fields and RefreshHeapSize() = %d, want %d", shrunk, entryBaseHeapSize)
		}
	})

	t.Run("accounts for Body and Headers spare capacity", func(t *testing.T) {
		tight := &Entry{
			Body:    make([]byte, 16, 16),
			Headers: make([][2]string, 1, 1),
		}
		spare := &Entry{
			Body:    make([]byte, 16, 2048),
			Headers: make([][2]string, 1, 16),
		}
		if spare.HeapSize() <= tight.HeapSize() {
			t.Errorf("spare.HeapSize() (%d) should exceed tight.HeapSize() (%d)", spare.HeapSize(), tight.HeapSize())
		}
	})

	t.Run("embedded Metadata.HeapSize does not clobber Entry.HeapSize", func(t *testing.T) {
		entry := &Entry{
			Status: 200,
			Body:   make([]byte, 4096),
			Headers: [][2]string{
				{"Content-Type", "application/octet-stream"},
			},
			Metadata: Metadata{
				ETag: `"etag-1"`,
			},
		}

		_ = entry.Metadata.HeapSize()

		if got := entry.HeapSize(); got < entryBaseHeapSize+4096 {
			t.Errorf("Entry.HeapSize() = %d after Metadata.HeapSize(), expected >= %d (including Entry base, Body, and Headers)",
				got, entryBaseHeapSize+4096)
		}
	})
}
