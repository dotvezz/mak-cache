# mak-cache

[![Go Reference](https://pkg.go.dev/badge/github.com/dotvezz/mak-cache.svg)](https://pkg.go.dev/github.com/dotvezz/mak-cache)

A high-performance, RFC-compliant HTTP caching library for Go, featuring native integration as
a [Caddy v2](https://caddyserver.com/) module. `mak-cache` attempts to follow one foundational principle: **The
Principle of Least Surprise**: Sane, RFC-compliant defaults out of the box.

It is designed from the ground up for high-throughput, low-latency workloads. It provides cache stampede mitigation, has
a storage architecture designed for flexibility and tiered storage layers, decoupled metadata indexing, and strict
adherence to modern HTTP caching specifications.

While keeping overhead minimal through custom binary serialization and zero-allocation memory accounting, its
performance under load compares very favorably to Souin and benchmarks close to enterprise caching proxies such as NGINX
and Varnish.

---

## Contributing

Any person who wishes to contribute, test and report issues, or otherwise collaborate will be welcomed with open arms!
Please do not hesitate to reach out.

### On AI-Assisted Contributions

Disclosure of AI usage in contributions is suggested but not required.

While the core maintainer predominantly maintains this project by hand, it is not an "artisanal" project; it is meant to
be used and improved in the real world. AI-assisted contributions will never be rejected solely on the basis of being
AI-assisted.

---

## Caddy Plugin

`mak-cache` includes a native plugin for Caddy v2, providing Caddyfile directives and global configuration blocks.

For complete Caddy documentation, installation steps, and Caddyfile examples, see
the [Caddy Plugin README](plugins/caddy/readme.md).

---


## Features

- **Standards Compliance by Default**:
    - **[RFC 9111](https://www.rfc-editor.org/rfc/rfc9111.html)** (HTTP Caching): Expiration model, `Age` calculation,
      `Cache-Control` response directives (`max-age`, `s-maxage`, `no-cache`, `no-store`, `private`, `public`,
      `must-revalidate`, `proxy-revalidate`), `Expires` header parsing with `max-age` precedence, and client request
      directives (`no-cache`, `no-store`, `max-age`, `min-fresh`, `max-stale`).
    - **[RFC 9110](https://www.rfc-editor.org/rfc/rfc9110.html)** (HTTP Semantics): Safe method handling (`GET`,
      `HEAD`), RFC 9110 §15.1 heuristic cacheability status codes (`200`, `203`, `204`, `206`, `300`, `301`, `308`,
      `404`, `405`, `410`, `414`, `501`), and authorization constraints (authenticated responses are private unless
      explicitly marked `public`, `s-maxage`, or `must-revalidate`).
    - **[RFC 5861](https://www.rfc-editor.org/rfc/rfc5861.html)** (Stale-While-Revalidate & Stale-If-Error): Serve stale
      content within the revalidation window while refreshing asynchronously in the background.
    - **[RFC 9211](https://www.rfc-editor.org/rfc/rfc9211.html)** (Cache-Status HTTP Header): Standardized response
      header indicating cache hit/miss status, forward reasons, TTL, key, and collapsing.
    - **[RFC 9875](https://www.rfc-editor.org/rfc/rfc9875.html)** (Cache-Groups): Supports `Cache-Groups` and
      `Cache-Group-Invalidation` response headers.
    - **Automatic Invalidation (RFC 9211 §4.4)**: Automatically marks entries and their `Vary`-linked variants fore
      revalidation upon successful unsafe HTTP requests (`POST`, `PUT`, `PATCH`, `DELETE`).
- **Optional HTTP `PURGE` support**:
    - Disabled by default,  as `PURGE` is not defined in any relevant RFC, and RFC-compliant-by-default is a core goal for mak-cache.
    - Also includes a mechanism to define authorization rules if global public `PURGE` support is not desired.
- **Configurable Behavior if Strict Compliance is Undesirable**:
    - Client `Cache-Control` can be ignored to prevent abuse from untrusted clients.
    - Origin `Cache-Control` can be ignored to override with desired cache and timing behavior.
- **Flexible Storage Engines**:
    - **In-Memory**: Powered by [Otter](https://github.com/maypok86/otter) with S3-FIFO eviction, dynamic time-to-evict
      calculation, and heap size calculation with configurable storage limits.
    - **Distributed**: High-performance distributed key-value storage supporting Valkey or Redis (>= v6) with native TTL
      propagation.
    - **Filesystem**: On-disk storage with file locking so multiple processes can share a folder for cache storage, with LRU eviction for optional storage limits, and
      streaming reads for cached entry bodies so responses can be served directly from disk without buffering the full
      body in memory—enabling zero-copy `sendfile(2)` transfers when supported by the OS and connection.
    - **Tiered Storage**: You can optionally combine a fast L1 in-memory cache with L2 filesystem, L3 Valkey/Redis, or any preferred layer arrangement
      storage. Cache hits in backing layers automatically promote entries into nearer layers (hydrating streamed entry
      bodies from disk readers when promoting).
    - **Decoupled Metadata Storage**: You can optionally store cache metadata (ETags, Vary headers, expiry times, linked
      keys) independently from response bodies.
    - **Configurable Group Data Storage**: Cache group revision data for RFC 9875 defaults to a lightweight in-memory
      hashmap, or can be backed by Otter or Valkey/Redis (e.g., for shared group invalidations across multiple nodes).
      - Cache-Groups metadata is assumed to never expire. By default, it is kept in-memory in a Go map. In this configuraiton, its maximum size is unbounded and has no FIFO/LRU eviction. By configuring storage to use Otter, you gain the S3-FIFO eviction and size limits provided by Otter.
      - Most deployments will likely be fine with the default unbounded map, however if you expect to have extreme cache group cardinality then you may want to configure storage to use Otter.
    - **Low-Overhead Serialization**: `mak-cache` ships with a custom high-performance binary serialization format for
      cache storage, minimizing encoding/decoding overhead.
- **Cache Stampede Protection**:
    - **Request Coalesce / Collapsing**: Aggressively coalesces requests, metadata and entry storage fetches, and revalidation calls to upstream origins.
    - **TTL Splay / Jitter**: Configurable downstream TTL jitter to prevent thundering herds triggered by client synchronization.
- **Advanced Cache Key Generation w/ Canonicalization**:
    - Configurable key hashing (MD5 by default, configurable to 64-bit FNV-1a via `Key.FNVHash`, or unhashed raw keys via `Key.NoHash`).
    - Configurable key components: `scheme`, `host`, `port`, `method`, `path`, `query`, and arbitrary request headers
      (`header.<Name>`).
    - Request header canonicalization (`Accept`, `Accept-Language`, `Cache-Control`, ordered `Cache-Groups`, and  `Accept-Encoding` ranked by compression algorithms) to minimize bytes across the wire, maximize cache hit rates, and prevent key fragmentation.
    - Full `Vary` response header support with dynamic secondary cache key generation.
    - Full RFC 9875 `Cache-Groups` and `Cache-Group-Invalidation` support.
- **Validation & Conditional Requests**:
    - Handles `If-None-Match` conditional requests, as well as performing `If-None-Match` conditional revalidation for
      stored values.
    - Automatic generation of `304 Not Modified` responses for downstream clients.
    - On-the-fly ETag generation when missing from origin responses (MD5 default, CRC32, or SHA256).
- **Negative Caching (`StatusTimings`)**: **WIP**
    - Configurable custom TTL for specific HTTP status codes (e.g., short-lived caching for `404 Not Found` or `500 Internal Server Error`).
- **Metrics & Observability**:
    - Prometheus metrics support with a configurable prefix, exporting middleware-level request/hit/stale/collapse/error
      counters, TTFB and transfer duration histograms (with native histogram support), and per-tier storage metrics for
      both Otter and Valkey/Redis.
- **Admin & Invalidation API**:
    - Programmatic `mak.AdminAPI` handle (`mak.WithAdminAPI`) for inspecting cached resource metadata and invalidating
      individual resources or RFC 9875 cache groups directly from Go applications.
    - Native Caddy Admin API integration (`admin.api.mak_cache`) exposing HTTP endpoints for querying and invalidating
      cached resources and cache groups per cache profile.

---

### Custom Binary Encoding

Instead of relying on generic serialization formats like bson or gob, `mak-cache` uses an optimized, compact binary
protocol:

- **Entries** (`entr\x01`): Serializes headers, status code, metadata, and raw body.
- **Metadata** (`meta\x03`): Serializes ETag, Vary headers, Cache-Control directives, timestamps (`Expires`, `Date`,
  `Evict`), revalidation flags, and Cache-Groups.
- **Group Data** (`grup\x01`): Serializes cache group names and revision numbers for RFC 9875 invalidation.

### Tiered Storage & Read-Through Promotion

Storage providers implement the `storage.Provider[T]` interface. When multiple providers are chained using
`storage.Wrap`:

- `Get`: Checks the nearest layer (e.g., L1 Otter). On a miss, it checks the backing layer (e.g., L2 Valkey). When an
  item is found in the backing layer, it is automatically written to the nearer layer.
- `Set` / `Update`: Writes propagate across all configured layers.
    - It's understood that `Set`/`Update` operations will typically be implemented identically, however they are left as
      separate methods to allow for implementation flexibility and optimization.

---

## Installation

```shell
go get github.com/dotvezz/mak-cache
```

---

## Using as Go HTTP Middleware

`mak-cache` can be integrated into any standard Go HTTP service, router, or framework (such as `net/http`, Chi, Gorilla
Mux, Gin, Echo, etc.).

### Quickstart Example

```go
package main

import (
	"fmt"
	"net/http"
	"time"

	mak "github.com/dotvezz/mak-cache"
	"github.com/dotvezz/mak-cache/config"
)

func main() {
	// 1. Configure the cache
	cfg := config.Config{
		Timing: config.TimingConfig{
			TTL:      10 * time.Minute,
			MaxStale: 2 * time.Minute,
		},
		Storage: []config.StorageConfig{
			{
				Otter: &config.OtterConfig{
					MemoryLimit: 128 * 1024 * 1024, // 128 MB in-memory cache
				},
			},
		},
	}

	// 2. Initialize the middleware
	cacheMiddleware, err := mak.New(mak.WithConfig(cfg))
	if err != nil {
		panic(err)
	}

	// 3. Define your application handler
	mux := http.NewServeMux()
	mux.HandleFunc("/data", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"time":"%s"}`, time.Now().Format(time.RFC3339Nano))
	})

	// 4. Wrap with mak-cache middleware
	handler := cacheMiddleware(mux)

	fmt.Println("Server running on :8080")
	http.ListenAndServe(":8080", handler)
}
```

### Comprehensive Multi-Tier & Advanced Configuration

```go
package main

import (
	"net/http"
	"time"

	mak "github.com/dotvezz/mak-cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/prometheus/client_golang/prometheus"
)

func setupCache() (func(http.Handler) http.Handler, error) {
	return mak.New(
		mak.WithPrometheusRegistrer(prometheus.DefaultRegisterer),
		mak.WithConfig(config.Config{
			// Default timing rules
			Timing: config.TimingConfig{
				TTL:      15 * time.Minute,
				MaxStale: 5 * time.Minute,  // Stale-While-Revalidate window
				TTLSplay: 10 * time.Second, // Jitter added to downstream TTL
			},

			// Negative caching for error statuses
			StatusTimings: map[int]config.StatusTimingConfig{
				http.StatusNotFound: {
					TTL: 30 * time.Second,
				},
				http.StatusInternalServerError: {
					TTL: 5 * time.Second,
				},
			},

			// Tiered cache storage: L1 Memory -> L2 Filesystem / Valkey/Redis
			Storage: []config.StorageConfig{
				{
					Otter: &config.OtterConfig{
						MemoryLimit: 256 * 1024 * 1024, // 256MB L1
					},
				},
				{
					Files: &config.FilesConfig{
						Directory:    "/var/cache/mak-cache", // L2 On-disk cache
						StorageLimit: 10 * 1024 * 1024 * 1024, // Optional 10GB LRU limit (0 = unlimited)
					},
				},
				{
					Valkey: &config.ValkeyConfig{
						Address: "localhost:6379",       // L3 Shared Valkey/Redis
						Timeout: 50 * time.Millisecond,  // Operation timeout (default: 50ms)
					},
				},
			},

			// Dedicated in-memory metadata storage for fast key & Vary lookups
			MetadataStorage: []config.StorageConfig{
				{
					Otter: &config.OtterConfig{
						MemoryLimit: 64 * 1024 * 1024, // 64MB Metadata index
					},
				},
			},

			// Optional storage for RFC 9875 Cache-Groups revision data (defaults to in-memory hashmap)
			GroupDataStorage: []config.StorageConfig{
				{
					Valkey: &config.ValkeyConfig{
						Address: "localhost:6379",
					},
				},
			},

			// RFC 9875 Cache-Groups handling (enabled by default)
			Groups: config.GroupsConfig{
				Disable: false,
			},

			// Cache key configuration
			Key: config.CacheKeyConfig{
				Components:       []string{"host", "path", "query"},
				StripQueryParams: []string{"utm_source", "utm_medium", "utm_campaign", "fbclid"},
				NoQuerySort:      false, // Normalized query parameter ordering
				FNVHash:          false, // MD5 by default; set FNVHash for FNV-1a or NoHash to disable hashing
				NoHash:           false,
			},

			// Asynchronous background refresh
			Refresh: config.RefreshConfig{
				Disable: false,
				Timeout: 10 * time.Second,
			},

			// Automatic on-the-fly ETag generation for responses lacking one
			ETag: config.ETagConfig{
				Disable: false,
				CRC32:   false,
				SHA256:  false, // MD5 by default, or set SHA256/CRC32 to true
			},

			// Header behavior
			Headers: config.HeadersConfig{
				OverrideOriginCacheControl: false, // Strictly respect origin by default
				OverrideClientCacheControl: false, // Strictly respect client directives by default
			},

			// Upstream forward timeout
			Forward: config.ForwardConfig{
				Timeout: 30 * time.Second,
			},

			// Optional HTTP PURGE support
			Purge: config.PurgeConfig{
				Enable: true,
				AllowFuncs: []func(r *http.Request) (bool, error){
					func(r *http.Request) (bool, error) {
						return r.Header.Get("X-Purge-Token") == "secret", nil
					},
				},
			},

			// Prometheus metrics (also requires mak.WithPrometheusRegistrer)
			Prometheus: config.PrometheusConfig{
				Prefix: "my_service_cache",
			},
		}),
	)
}
```

---

## Admin API

`mak-cache` exposes a programmatic `mak.AdminAPI` handle for inspecting and invalidating cached resources and RFC 9875 cache groups from Go code. Pass `mak.WithAdminAPI(&admin)` to `mak.New(...)` during setup to bind the handle to the middleware instance.

> For Caddy users, the plugin automatically mounts HTTP endpoints on Caddy's Admin API listener (`/mak_cache/{key}/resources` and `/mak_cache/{key}/groups`). See the [Caddy Plugin README](plugins/caddy/readme.md#admin-api) for endpoint documentation and `curl` examples.

### Available Operations

- **`GetResource(ctx context.Context, r *http.Request) (md *cache.Metadata, found bool)`**
  Computes the cache key for `r` using the middleware's `Key` configuration (`Components`, `StripQueryParams`, query sorting, hashing options, etc.) and returns the stored `*cache.Metadata` (`ETag`, `Vary`, `CacheControl`, `Date`, `Expires`, `Evict`, `NeedsRevalidation`, and `CacheGroups`).
- **`InvalidateResource(ctx context.Context, r *http.Request) error`**
  Marks the cached metadata matching `r` with `NeedsRevalidation = true`, forcing the next request for that resource to revalidate with the upstream origin before serving. Returns `storage.ErrNotFound` if the resource is not cached.
- **`GetGroupData(ctx context.Context, tls bool, host, groupName string) (gd *cache.GroupData, found bool)`**
  Returns RFC 9875 group state (`Name`, `Origin`, `Revision`) for the given scheme (`tls=false` for `http`, `tls=true` for `https`), origin `host` (case-insensitive), and `groupName` (case-sensitive per RFC 9875).
- **`InvalidateGroup(ctx context.Context, tls bool, host, groupName string) error`**
  Increments the group's `Revision` counter, immediately invalidating all cached responses tagged with that `Cache-Groups` value on the specified origin (`tls` + `host`). Returns `storage.ErrNotFound` if the group has not been initialized (or if `Groups.Disable` is `true`).

### Go Usage Example

```go
var admin mak.AdminAPI

cacheMiddleware, err := mak.New(
	mak.WithConfig(cfg),
	mak.WithAdminAPI(&admin),
)
if err != nil {
	panic(err)
}

// Inspect or invalidate a specific cached resource
targetReq, _ := http.NewRequest(http.MethodGet, "https://example.com/articles/42?a=1&b=2", nil)
if md, found := admin.GetResource(ctx, targetReq); found {
	fmt.Printf("Expires: %s, Groups: %v, NeedsRevalidation: %v\n",
		md.Expires, md.CacheGroups, md.NeedsRevalidation)
}

if err := admin.InvalidateResource(ctx, targetReq); errors.Is(err, storage.ErrNotFound) {
	// Resource was not in cache
}

// Inspect or invalidate an RFC 9875 cache group on https://example.com
if gd, found := admin.GetGroupData(ctx, true, "example.com", "articles"); found {
	fmt.Printf("Group %q at revision %d\n", gd.Name, gd.Revision)
}

if err := admin.InvalidateGroup(ctx, true, "example.com", "articles"); err != nil {
	// Returns storage.ErrNotFound if the group does not exist
}
```

---

## HTTP `PURGE` Support

`mak-cache` supports invalidating individual cached resources via the HTTP `PURGE` method. It is **disabled by default** (`Purge.Enable: false`), returning `403 Forbidden` for any `PURGE` request.

When enabled, `mak-cache` checks `Purge.AllowFuncs`:
- If `AllowFuncs` is empty or `nil`, **all** `PURGE` requests are allowed.
- If one or more functions are provided, the request is allowed if **any** function returns `(true, nil)` (logical OR). Errors returned by an allow function are logged and treated as non-matching.

A successful `PURGE` marks the cached entry's metadata with `NeedsRevalidation = true`, forcing the next request for that key to revalidate with the upstream origin.

### JSON Response (`mak.PurgeResponse`)

All `PURGE` requests receive a `Content-Type: application/json` response:

```json
{
  "HTTP": 200,
  "status": "purged",
  "key": "1da3b6a6967c85e0e85ccb735a3bb77d"
}
```

| HTTP Status | `status` Field | Meaning |
|-------------|----------------|---------|
| `200 OK` | `"purged"` | Matching cache entry was found and marked for revalidation. |
| `404 Not Found` | `"Not Found"` | No cached metadata entry existed for the computed cache key. |
| `403 Forbidden` | `"Forbidden"` | `Purge.Enable` is `false`, or no `AllowFuncs` matcher allowed the request. |

### Go Configuration Example

```go
cfg := config.Config{
	// ... storage and timing config ...
	Purge: config.PurgeConfig{
		Enable: true,
		AllowFuncs: []func(r *http.Request) (bool, error){
			func(r *http.Request) (bool, error) {
				return r.Header.Get("X-Purge-Token") == "secret", nil
			},
		},
	},
}
```

> For Caddy users, the plugin exposes `purge` / `allow_purge` Caddyfile directives using native Caddy HTTP matchers. See the [Caddy Plugin README](plugins/caddy/readme.md#purge--allow_purge) for details.

---

## RFC 9211 `Cache-Status` Header

Every response processed by `mak-cache` includes an RFC 9211 `Cache-Status` header providing full transparency into
cache decisions:

```http
Cache-Status: github.com/dotvezz/mak-cache; hit; ttl=540; key=1da3b6a6967c85e0e85ccb735a3bb77d
```

### Directives:

- `hit`: The response was served directly from cache.
- `ttl=<seconds>`: Remaining lifetime of the cached entry.
- `key=<key>`: Cache key used for the lookup (hashed by default, or raw when `Key.NoHash` is enabled).
- `collapsed`: The request was coalesced with an in-flight request, preventing origin stampede.
- `stored`: The response was newly stored into cache storage.
- `fwd=<reason>`: The request was forwarded to the upstream origin handler. Reasons include:
    - `uri-miss`: No metadata or cache entry existed for the URI.
    - `vary-miss`: Metadata existed, but headers did not match any stored `Vary` variant.
    - `stale`: Cached entry had expired and was outside the refresh window.
    - `request`: Client request headers forced revalidation (`no-cache`, `max-age=0`, `min-fresh`, etc.).
    - `bypass`: Uncacheable response or request (`no-store`, `private`, `Vary: *`).
    - `method`: Unsafe HTTP method (`POST`, `PUT`, `PATCH`, `DELETE`).
- `fwd-status=<status>`: Upstream origin HTTP status code.

---

## Prometheus Metrics

Prometheus metrics are enabled when both `Prometheus.Prefix` is non-empty and a `prometheus.Registerer` is supplied via `mak.WithPrometheusRegistrer(reg)` (in the Caddy plugin, Caddy's metrics registry is wired up automatically).

### Middleware Metrics
- `<prefix>_requests` (Counter): Total requests handled by the cache middleware.
- `<prefix>_hits` (Counter): Total cache hits.
- `<prefix>_stale_count` (Counter): Total stale responses served.
- `<prefix>_collapse_count` (Counter): Total requests coalesced via singleflight.
- `<prefix>_error_count` (Counter): Total middleware request/response errors.
- `<prefix>_ttfb_seconds` (Histogram): Time to first byte in seconds.
- `<prefix>_transfer_seconds` (Histogram): Full response transfer time in seconds.

### Storage Metrics
Each configured storage provider also exports metrics scoped by storage role (`_entry` or `_metadata`):
- **Otter (in-memory)**: `<prefix>_{entry,metadata}_otter_in_memory_{hits,gets,sets}` (Counters), `..._{get,set}_seconds` (Histograms), and `..._{item_count,bytes_used}` (Gauges).
- **Valkey / Redis**: `<prefix>_{entry,metadata}_redis_valkey_{hits,gets,sets,get_errors,set_errors}` (Counters) and `..._{get,set}_seconds` (Histograms).

---

## Configuration Reference

| Struct Field                         | Type                         | Default                     | Description                                                                                              |
|--------------------------------------|------------------------------|-----------------------------|----------------------------------------------------------------------------------------------------------|
| `Timing.TTL`                         | `time.Duration`              | `0`                         | Default time-to-live for cache entries when origin specifies no directives.                              |
| `Timing.MaxStale`                    | `time.Duration`              | `0`                         | Stale-While-Revalidate window allowing stale responses during background refresh.                        |
| `Timing.TTLSplay`                    | `time.Duration`              | `0`                         | Maximum random duration added to downstream TTL to prevent stampedes.                                    |
| `Timing.StaleIfError`                | `time.Duration`              | `0`                         | Maximum staleness allowed when serving cached entries on upstream errors (RFC 5861 `stale-if-error`).    |
| `StatusTimings`                      | `map[int]StatusTimingConfig` | `nil`                       | Custom timing rules for specific HTTP status codes (e.g. 404, 500).                                      |
| `Storage`                            | `[]StorageConfig`            | `nil`                       | One or more storage providers (`Otter`, `Valkey`, or `Files`). Multiple providers form a layered cache.  |
| `Storage[].Otter.MemoryLimit`        | `uint64`                     | `0`                         | Maximum memory limit in bytes for an Otter in-memory storage tier.                                       |
| `Storage[].Valkey.Address`           | `string`                     | `""`                        | Network address (`host:port`) for a Valkey/Redis storage tier.                                           |
| `Storage[].Valkey.Timeout`           | `time.Duration`              | `50ms`                      | Per-operation timeout for Valkey/Redis `Get`/`Set` calls.                                                |
| `Storage[].Files.Directory`          | `string`                     | `""`                        | Writable directory path for on-disk filesystem storage. Streams bodies directly from `*os.File`, allowing zero-copy `sendfile(2)` when supported (see note below). |
| `Storage[].Files.StorageLimit`       | `uint64`                     | `0`                         | Optional maximum storage size in bytes for filesystem storage (LRU eviction when > `0`).                 |
| `MetadataStorage`                    | `[]StorageConfig`            | `nil`                       | Independent storage providers for metadata index lookups.                                                |
| `GroupDataStorage`                   | `[]StorageConfig`            | `nil`                       | Independent storage providers for RFC 9875 group revision data (defaults to an in-memory hashmap).       |
| `Groups.Disable`                     | `bool`                       | `false`                     | Disables RFC 9875 `Cache-Groups` and `Cache-Group-Invalidation` header handling.                         |
| `Key.Components`                     | `[]string`                   | `["host", "path", "query"]` | Components forming the cache key (`scheme`, `host`, `port`, `method`, `path`, `query`, `header.<Name>`,  `query.<Name>`). |
| `Key.StripQueryParams`               | `[]string`                   | `nil`                       | Query parameters to strip from the cache key.                                                            |
| `Key.NoQuerySort`                    | `bool`                       | `false`                     | Disables sorting/normalization of query string parameters.                                               |
| `Key.FNVHash`                        | `bool`                       | `false`                     | Use 64-bit FNV-1a for cache key hashing instead of MD5.                                                  |
| `Key.NoHash`                         | `bool`                       | `false`                     | Disables cache key hashing, using the raw concatenated key components instead of MD5.                    |
| `Refresh.Disable`                    | `bool`                       | `false`                     | Disables asynchronous background revalidation.                                                           |
| `Refresh.Timeout`                    | `time.Duration`              | `30s`                       | Maximum duration to wait for background refresh.                                                         |
| `Forward.Timeout`                    | `time.Duration`              | `30s`                       | Maximum duration to wait for a forwarded upstream origin request.                                        |
| `ETag.Disable`                       | `bool`                       | `false`                     | Disables ETag handling and generation.                                                                   |
| `ETag.CRC32`                         | `bool`                       | `false`                     | Use CRC32 for on-the-fly ETag calculation instead of MD5.                                                |
| `ETag.SHA256`                        | `bool`                       | `false`                     | Use SHA256 for on-the-fly ETag calculation instead of MD5.                                               |
| `Headers.OverrideOriginCacheControl` | `bool`                       | `false`                     | Overrides origin Cache-Control headers with configured timing (breaks RFC 9111).                         |
| `Headers.OverrideClientCacheControl` | `bool`                               | `false`                     | Overrides client request Cache-Control directives (breaks RFC 9111).                                     |
| `Purge.Enable`                       | `bool`                               | `false`                     | Enables handling of HTTP `PURGE` requests to mark cached entries for revalidation.                       |
| `Purge.AllowFuncs`                   | `[]func(*http.Request) (bool, error)`| `nil`                       | Request matcher functions authorizing `PURGE` (OR semantics). Allows all `PURGE` requests when empty.    |
| `Prometheus.Prefix`                  | `string`                             | `""`                        | Metrics name prefix. Enables Prometheus metrics when non-empty and a `prometheus.Registerer` is set.     |

> **Note on `sendfile(2)` (Filesystem Storage):** Cached entry bodies stored on disk are streamed via the underlying `*os.File` using `io.CopyBuffer`. When serving directly from filesystem storage over an unbuffered plain-TCP, Go can automatically use `sendfile(2)` on Linux/Unix to transfer the response body without copying it through userspace. Connections using TLS, HTTP/2, or response-wrapping middleware generally fall back to buffered copying.

---

## Roadmap

- [x] RFC 9875 `Cache-Groups` and `Cache-Group-Invalidation`
  - Implemented instead of vendor-specific `Cache-Tag`, `Surrogate-Key`, etc.
- [x] Cache purge admin endpoints
- [x] Metrics
- [x] Negative caching
- [ ] Full-featured conditional request handling beyond `If-None-Match`
- [ ] Overhaul of `OverrideOriginCacheControl` and `OverrideClientCacheControl`, with `OverrideExpires`

## License

MIT
