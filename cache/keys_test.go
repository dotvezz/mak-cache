package cache_test

import (
	"net/http"
	"testing"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
)

func TestKeygen(t *testing.T) {
	t.Run("nil request returns empty string", func(t *testing.T) {
		key := cache.NewKeygen(nil, &config.Config{}).String()
		if key != "" {
			t.Errorf("got %q, want empty string", key)
		}
	})

	t.Run("default components (host, path, query)", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "http://example.com:8080/foo/bar?b=2&a=1", nil)
		cfg := &config.Config{Key: config.CacheKeyConfig{}}
		key1 := cache.NewKeygen(req, cfg).String()
		if key1 == "" {
			t.Fatal("expected non-empty key")
		}

		// Same host, path, query (different query parameter order) -> sorted query produces same key
		req2, _ := http.NewRequest("GET", "http://example.com:8080/foo/bar?a=1&b=2", nil)
		key2 := cache.NewKeygen(req2, cfg).String()
		if key1 != key2 {
			t.Errorf("expected key1 (%s) == key2 (%s)", key1, key2)
		}
	})

	t.Run("custom components: scheme, host, port, method, path, query, header", func(t *testing.T) {
		req, _ := http.NewRequest("POST", "https://example.com:8080/foo/bar?param=1", nil)
		req.Header.Set("X-Custom-Header", "my-value")

		cfg := &config.Config{Key: config.CacheKeyConfig{
			Components: []string{"scheme", "host", "port", "method", "path", "query", "header.x-custom-header"},
		}}
		key1 := cache.NewKeygen(req, cfg).String()
		if key1 == "" {
			t.Fatal("expected non-empty key")
		}

		// Changing method should alter key when 'method' component is included
		reqGet, _ := http.NewRequest("GET", "https://example.com:8080/foo/bar?param=1", nil)
		reqGet.Header.Set("X-Custom-Header", "my-value")
		keyGet := cache.NewKeygen(reqGet, cfg).String()
		if key1 == keyGet {
			t.Errorf("expected different key when method changes")
		}

		// Changing scheme should alter key when 'scheme' component is included
		reqHTTP, _ := http.NewRequest("POST", "http://example.com:8080/foo/bar?param=1", nil)
		reqHTTP.Header.Set("X-Custom-Header", "my-value")
		if key1 == cache.NewKeygen(reqHTTP, cfg).String() {
			t.Errorf("expected different key when scheme changes")
		}

		// Changing host should alter key when 'host' component is included
		reqHost, _ := http.NewRequest("POST", "https://other.example.com:8080/foo/bar?param=1", nil)
		reqHost.Header.Set("X-Custom-Header", "my-value")
		if key1 == cache.NewKeygen(reqHost, cfg).String() {
			t.Errorf("expected different key when host changes")
		}

		// Changing port should alter key when 'port' component is included
		reqPort, _ := http.NewRequest("POST", "https://example.com:9443/foo/bar?param=1", nil)
		reqPort.Header.Set("X-Custom-Header", "my-value")
		if key1 == cache.NewKeygen(reqPort, cfg).String() {
			t.Errorf("expected different key when port changes")
		}

		// Changing path should alter key when 'path' component is included
		reqPath, _ := http.NewRequest("POST", "https://example.com:8080/foo/baz?param=1", nil)
		reqPath.Header.Set("X-Custom-Header", "my-value")
		if key1 == cache.NewKeygen(reqPath, cfg).String() {
			t.Errorf("expected different key when path changes")
		}

		// Changing header should alter key when 'header.<Name>' component is included
		reqHdr, _ := http.NewRequest("POST", "https://example.com:8080/foo/bar?param=1", nil)
		reqHdr.Header.Set("X-Custom-Header", "other-value")
		if key1 == cache.NewKeygen(reqHdr, cfg).String() {
			t.Errorf("expected different key when header value changes")
		}
	})

	t.Run("specific query parameter component (query.<Name>)", func(t *testing.T) {
		cfg := &config.Config{Key: config.CacheKeyConfig{
			Components: []string{"host", "path", "query.version"},
		}}

		reqV1A, _ := http.NewRequest("GET", "http://example.com/api?version=1&noise=a", nil)
		reqV1B, _ := http.NewRequest("GET", "http://example.com/api?version=1&noise=b", nil)
		reqV2, _ := http.NewRequest("GET", "http://example.com/api?version=2&noise=a", nil)

		if k1, k2 := cache.NewKeygen(reqV1A, cfg).String(), cache.NewKeygen(reqV1B, cfg).String(); k1 != k2 {
			t.Errorf("expected unrelated query param to be ignored: %q != %q", k1, k2)
		}
		if k1, k2 := cache.NewKeygen(reqV1A, cfg).String(), cache.NewKeygen(reqV2, cfg).String(); k1 == k2 {
			t.Errorf("expected changing query.version to alter key, both were %q", k1)
		}
	})

	t.Run("hashing options: MD5 default, FNVHash, and NoHash", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "http://example.com/items?b=2&a=1", nil)

		md5Key := cache.NewKeygen(req, &config.Config{Key: config.CacheKeyConfig{}}).String()
		fnvKey := cache.NewKeygen(req, &config.Config{Key: config.CacheKeyConfig{FNVHash: true}}).String()
		rawKey := cache.NewKeygen(req, &config.Config{Key: config.CacheKeyConfig{NoHash: true}}).String()
		bothKey := cache.NewKeygen(req, &config.Config{Key: config.CacheKeyConfig{FNVHash: true, NoHash: true}}).String()

		if len(md5Key) != 32 {
			t.Errorf("expected default MD5 hex key length 32, got %d (%q)", len(md5Key), md5Key)
		}
		if len(fnvKey) == 0 || fnvKey == md5Key {
			t.Errorf("expected FNVHash key (%q) to be non-empty and differ from MD5 key (%q)", fnvKey, md5Key)
		}
		if len(rawKey) == 0 || rawKey == md5Key || rawKey == fnvKey {
			t.Errorf("expected NoHash key (%q) to differ from MD5 (%q) and FNVHash (%q)", rawKey, md5Key, fnvKey)
		}
		if bothKey != rawKey {
			t.Errorf("expected NoHash to take precedence over FNVHash: got %q, want %q", bothKey, rawKey)
		}
	})

	t.Run("NoQuerySort flag", func(t *testing.T) {
		cfgSorted := &config.Config{Key: config.CacheKeyConfig{NoQuerySort: false}}
		cfgUnsorted := &config.Config{Key: config.CacheKeyConfig{NoQuerySort: true}}

		req1, _ := http.NewRequest("GET", "http://example.com/test?b=2&a=1", nil)
		req2, _ := http.NewRequest("GET", "http://example.com/test?a=1&b=2", nil)

		// With sorting (default), different param order produces same key
		keySorted1 := cache.NewKeygen(req1, cfgSorted).String()
		keySorted2 := cache.NewKeygen(req2, cfgSorted).String()
		if keySorted1 != keySorted2 {
			t.Errorf("sorted query string keys should match: %s != %s", keySorted1, keySorted2)
		}

		// With NoQuerySort=true, param order is preserved
		keyUnsorted1 := cache.NewKeygen(req1, cfgUnsorted).String()
		keyUnsorted2 := cache.NewKeygen(req2, cfgUnsorted).String()
		if keyUnsorted1 == keyUnsorted2 {
			t.Errorf("unsorted query string keys should differ when order differs")
		}
	})

	t.Run("StripQueryParams", func(t *testing.T) {
		cfg := &config.Config{Key: config.CacheKeyConfig{
			StripQueryParams: []string{"utm_source", "fbclid"},
		}}

		req1, _ := http.NewRequest("GET", "http://example.com/page?id=123&utm_source=google", nil)
		req2, _ := http.NewRequest("GET", "http://example.com/page?id=123", nil)

		key1 := cache.NewKeygen(req1, cfg).String()
		key2 := cache.NewKeygen(req2, cfg).String()
		if key1 != key2 {
			t.Errorf("stripped parameter should produce matching keys: %s != %s", key1, key2)
		}

		// Test NoQuerySort with StripQueryParams
		cfgUnsorted := &config.Config{Key: config.CacheKeyConfig{
			NoQuerySort:      true,
			StripQueryParams: []string{"utm_source"},
		}}
		keyUnsorted1 := cache.NewKeygen(req1, cfgUnsorted).String()
		keyUnsorted2 := cache.NewKeygen(req2, cfgUnsorted).String()
		if keyUnsorted1 != keyUnsorted2 {
			t.Errorf("unsorted stripped parameter should produce matching keys: %s != %s", keyUnsorted1, keyUnsorted2)
		}
	})

	t.Run("Vary headers integration", func(t *testing.T) {
		cfg := &config.Config{Key: config.CacheKeyConfig{}}

		reqGzip, _ := http.NewRequest("GET", "http://example.com/page", nil)
		reqGzip.Header.Set("Accept-Encoding", "gzip")

		reqBr, _ := http.NewRequest("GET", "http://example.com/page", nil)
		reqBr.Header.Set("Accept-Encoding", "br")

		keyGzip := cache.NewKeygen(reqGzip, cfg).WithVary([]string{"Accept-Encoding"}).String()
		keyBr := cache.NewKeygen(reqBr, cfg).WithVary([]string{"Accept-Encoding"}).String()

		if keyGzip == keyBr {
			t.Errorf("differing Vary header values should produce different keys")
		}

		// Header already included in components should not duplicate in vary
		cfgHeader := &config.Config{Key: config.CacheKeyConfig{
			Components: []string{"host", "path", "header.accept-encoding"},
		}}
		keyHeader := cache.NewKeygen(reqGzip, cfgHeader).WithVary([]string{"Accept-Encoding"}).String()
		if keyHeader == "" {
			t.Fatal("expected non-empty key")
		}
	})

	t.Run("Invalid/unknown components ignored", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "http://example.com/page", nil)
		cfg := &config.Config{Key: config.CacheKeyConfig{
			Components: []string{"host", "path", "unknown_comp"},
		}}
		key := cache.NewKeygen(req, cfg).String()
		if key == "" {
			t.Fatal("expected non-empty key")
		}
	})
}
