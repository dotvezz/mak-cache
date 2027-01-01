# mak-cache/plugins/caddy

A high-performance HTTP caching module for [Caddy v2](https://caddyserver.com/) (`http.handlers.mak_cache`), built for real-world use with precision and care.

`mak-cache` brings broad, enterprise-grade HTTP caching features to Caddy, featuring
- Full RFC 9111 / RFC 9211 compliance.
- Dynamic `Vary` response header handling
- RFC 5861 background stale-while-revalidate refreshes
- RFC 9875 `Cache-Groups` support with group invalidation
- Multi-tier storage (in-memory, filesystem with zero-copy `sendfile(2)` support when served directly from disk, Valkey/Redis, etc)
- Decoupled metadata indexing
- Cache Stampede Protection
  - Configurable dynamic TTL Splay to prevent thundering herds triggered by client synchronization.
  - Aggressive coalescing of requests, storage fetches, and revalidation calls to upstream origins.
- Detailed Prometheus metrics for cache and storage performance measurement
- Native Caddy Admin API endpoints for inspecting and invalidating cached resources and RFC 9875 cache groups
- Optional HTTP `PURGE` support, with Caddy matcher-based authorization
  - As `PURGE` is not defined in any relevant RFC, and RFC-compliant-by-default is a core goal for mak-cache, `PURGE` is disabled by default.

Benchmarked against Souin, Varnish, and NGINX. Proven in production. Performance under load compares very favorably to Souin and the Souin-based `caddyserver/cache-handler` plugin, offering significantly reduced memory overhead and stable latencies in-line with industry standard enterprise caching proxies, with minimal configuration and all RFC features supported out-of-the-box.

---

## Installation

Like other Caddy modules, you compile Caddy with `mak-cache` using [xcaddy](https://caddyserver.com/docs/build#xcaddy).

### Build a Single Binary

```shell
xcaddy build \
  --with github.com/dotvezz/mak-cache/plugins/caddy
```

Or run directly via Go:

```shell
go run github.com/caddyserver/xcaddy/cmd/xcaddy build \
  --with github.com/dotvezz/mak-cache/plugins/caddy
```

### Dockerfile Example

```dockerfile
FROM docker.io/caddy:builder-alpine AS build

RUN xcaddy build \
    --with github.com/dotvezz/mak-cache/plugins/caddy

FROM docker.io/caddy:alpine AS run

COPY --from=build /usr/bin/caddy /usr/bin/caddy
```

---

## Directive Placement & Ordering

The module registers the `mak_cache` directive automatically in Caddy's HTTP handler chain **before `rewrite`**:

```
mak_cache -> rewrite -> ... -> reverse_proxy
```

This ensures that incoming requests are checked against the cache before rewrites or proxy roundtrips, and responses from upstream handlers (e.g. `reverse_proxy`, `file_server`) are captured, evaluated for cacheability, and served efficiently.

---

## Caddyfile Configuration Reference

The `mak_cache` directive can be configured:
1. **Globally**: Inside the top-level global options block `{ ... }`. This allows sharing a single cache instance across multiple site blocks or defining named cache profiles.
2. **Per Site / Route**: Inside a site block `example.com { ... }` or route handler block.

### Syntax Overview

```Caddyfile
mak_cache [optional_profile_name] {
    timing {
        ttl <duration>
        max_stale <duration>
        ttl_splay <duration>
        stale_if_error <duration>
    }

    status_timings <status_codes...> {
        ttl <duration>
    }

    storage <in_memory|otter> <size>
    # OR
    storage <valkey|redis> <address>
    # OR
    storage files {
        directory <path>
        storage_limit <size>
    }

    metadata <in_memory|otter|valkey|redis|files> <config>
    group_data <in_memory|otter|valkey|redis> <config>

    cache_groups {
        disable [bool]
    }

    key {
        components <component...>
        strip_query_params <param...>
        no_query_sort [bool]
        fnv_hash [bool]
        no_hash [bool]
    }

    refresh {
        disable [bool]
        timeout <duration>
    }

    etag {
        disable [bool]
        crc32 [bool]
        sha256 [bool]
    }

    headers {
        override_origin_cache_control [bool]
        override_client_cache_control [bool]
    }

    purge {
        disable
        allow_for <matcher...>
    }

    prometheus [prefix]
}
```

---

### Configuration Directives

#### `timing`
Defines default timing rules applied when the upstream origin does not supply explicit `Cache-Control` directives.
- `ttl <duration>`: Default TTL for cache entries (e.g., `10m`, `1h`, `750h`).
- `max_stale <duration>`: Maximum staleness allowed for serving cached entries while revalidating asynchronously in the background (RFC 5861 `stale-while-revalidate`).
- `ttl_splay <duration>`: Maximum random jitter added to the downstream response `TTL` to prevent synchronized cache expirations across downstream clients.
- `stale_if_error <duration>`: Maximum staleness allowed for serving cached entries when an upstream origin error occurs (RFC 5861 `stale-if-error`).

#### `status_timings` / `status_timing`
Configures negative caching and status-specific TTLs for one or more HTTP status codes:
```Caddyfile
status_timings 404 410 {
    ttl 1m
}

status_timings 500 502 503 {
    ttl 5s
}
```

#### `storage` / `entries` / `entry_storage`
Configures where cache response bodies and entries are stored. At least one storage backend must be configured.
- **In-Memory (Otter)**:
  ```Caddyfile
  storage in_memory 256MB
  # Or with otter alias and block syntax:
  storage otter {
      memory_limit 256MB
  }
  ```
  Sizes accept human-readable byte formats (e.g., `128MB`, `2GB`) or raw integer bytes. Powered by [Otter](https://github.com/maypok86/otter) with S3-FIFO eviction and size-class heap accounting.
- **Distributed (Valkey / Redis)**:
  ```Caddyfile
  storage valkey localhost:6379
  # Or with redis alias and block syntax:
  storage redis {
      address localhost:6379
      timeout 50ms
  }
  # Inline address with optional timeout block:
  storage valkey localhost:6379 {
      timeout 100ms
  }
  ```
  - `address <host:port>`: Network address of the Valkey/Redis server.
  - `timeout <duration>`: Per-operation timeout for `Get`/`Set` calls (defaults to `50ms`).
- **Filesystem (`files`)**:
  ```Caddyfile
  storage files {
      directory /var/cache/mak-cache
      storage_limit 10GB
  }
  ```
  - `directory <path>`: Writable directory where cached files and lock files are stored.
  - `storage_limit <size>` *(optional)*: Maximum disk usage before LRU eviction removes older entries. Accepts human-readable byte formats (e.g., `512MB`, `10GB`) or raw integer bytes. When omitted or `0`, no size limit is enforced.
  - Uses file locking (`flock`) and streams entry response bodies directly from disk via `*os.File`. For unencrypted HTTP1 connections, this allows Caddy/Go to take advantage of `sendfile(2)` for zero-copy serving.
- **Tiered / Layered Storage**:
  You can declare multiple storage backends (such as `in_memory`, `files`, and `valkey`). Defining an in-memory layer followed by a backing layer automatically chains them:
  ```Caddyfile
  entries in_memory 128MB
  entries valkey redis-cluster.internal:6379
  ```
  Cache lookups check L1 (in-memory) first. If L1 misses and L2 (e.g., `files` or `valkey`) hits, the entry is automatically promoted back into L1. Writes and updates propagate across all tiers.

#### `metadata` / `metadata_storage`
Configures a dedicated storage provider for cache key metadata (Vary headers, ETags, expiration timestamps, linked variants).
```Caddyfile
metadata in_memory 64MB
entries valkey localhost:6379
```
*Why use dedicated metadata storage?* It allows Caddy to keep metadata for millions of keys in ultra-fast local memory, avoiding remote Valkey/Redis network hops for cache misses, Vary evaluations, and conditional request checks.

#### `group_data` / `group_data_storage`
Configures an optional dedicated storage provider for RFC 9875 cache group revision data (`Cache-Groups` / `Cache-Group-Invalidation`).
```Caddyfile
group_data valkey localhost:6379
```
If omitted, `mak-cache` uses a lightweight in-memory hashmap by default. Configuring Valkey/Redis is useful when sharing group invalidations across multiple Caddy instances, or Otter when you want bounded memory usage with LRU eviction.

#### `cache_groups`
Controls RFC 9875 `Cache-Groups` and `Cache-Group-Invalidation` header handling (enabled by default):
- `disable [bool]`: Disables all `Cache-Groups` and `Cache-Group-Invalidation` handling, metadata tracking, and group purging. *(Warning: breaks RFC 9875 compliance).*
  - This carries some small overhead, and upstream origin support for sending Cache-Groups headers is not universal (it is a fairly recent RFC). It can safely be disabled, however it is recommended to leave enabled.

#### `key`
Controls how cache keys are computed from incoming requests:
- `components <list...>`: Ordered list of components included in the key. Defaults to `host path query`. Supported components:
  - `scheme`: URL scheme (`http`, `https`).
  - `host`: Hostname (lowercase, port stripped).
  - `port`: Host port.
  - `method`: HTTP verb (`GET`, `HEAD`, etc.).
  - `path`: Request URL path.
  - `query`: Query string parameters.
  - `query.<Param-Name>`: A specific query string parameter.
  - `header.<Header-Name>`: A specific request header (e.g., `header.Accept`, `header.X-Country-Code`).
- `strip_query_params <param...>`: Strips specific query string parameters from the cache key (e.g., `utm_source`, `utm_medium`, `utm_campaign`, `fbclid`).
- `no_query_sort [bool]`: Disables alphabetical sorting of query string parameters. Default is `false` (parameters are sorted to normalize keys).
- `fnv_hash [bool]`: Hashes cache keys using 64-bit FNV-1a instead of MD5.
- `no_hash [bool]`: Disables hashing of cache key components, using the raw concatenated key string directly. Takes precedence over `fnv_hash` if both are enabled.
*(Default key hashing is MD5 if neither `fnv_hash` nor `no_hash` is enabled).*

#### `refresh`
Controls asynchronous background revalidation (RFC 5861 `stale-while-revalidate`):
- `disable [bool]`: Disables background revalidation, forcing stale requests to block on origin revalidation.
- `timeout <duration>`: Maximum duration to allow for an asynchronous background revalidation request (defaults to `30s`).

#### `etag`
Controls HTTP entity tag processing:
- `disable [bool]`: Disables storing and validating ETags.
- `crc32 [bool]`: Generates missing ETags on-the-fly using CRC32 checksums.
- `sha256 [bool]`: Generates missing ETags on-the-fly using SHA-256.
*(Default is MD5 if neither `crc32` nor `sha256` is enabled).*

#### `headers`
Adjusts header evaluation and HTTP specification compliance:
- `override_origin_cache_control [bool]`: Force configured cache TTL and timing even if origin returns `no-cache`, `no-store`, or `private`. *(Warning: breaks RFC 9111 compliance).*
- `override_client_cache_control [bool]`: Ignore client-side cache bypass directives such as `no-cache` or `max-age=0`. *(Warning: breaks RFC 9111 compliance).*

#### `purge` / `allow_purge`
Enables and restricts invalidation of individual cached resources via the HTTP `PURGE` method (disabled by default). Declaring `purge` (or its alias `allow_purge`) enables `PURGE` handling unless `disable` is specified inside the block:
- `disable`: Explicitly disables HTTP `PURGE` handling (takes no argument).
- `allow_for <matcher...>`: Authorizes `PURGE` requests using any standard Caddy HTTP matcher (e.g., `header`, `remote_ip`, `client_ip`). Multiple `allow_for` directives are evaluated with **OR** semantics—a request is allowed if it matches any configured matcher set. If no `allow_for` directives are specified while `purge` is enabled, **all** `PURGE` requests are allowed.

```Caddyfile
purge {
    allow_for header X-Purge-Token secret
    allow_for remote_ip 127.0.0.1 10.0.0.0/8
}
```

To allow all `PURGE` requests without restriction:
```Caddyfile
purge
```

Every `PURGE` request receives a JSON response (`Content-Type: application/json`):
```json
{
  "HTTP": 200,
  "status": "purged",
  "key": "1da3b6a6967c85e0e85ccb735a3bb77d"
}
```
- `200 OK` (`"status": "purged"`): Entry was found and marked for revalidation on the next request.
- `404 Not Found` (`"status": "Not Found"`): No cached entry matched the computed cache key.
- `403 Forbidden` (`"status": "Forbidden"`): `PURGE` is disabled or no `allow_for` matcher matched the request.

Example request:
```shell
curl -s -X PURGE -H "X-Purge-Token: secret" https://api.example.com/items/123
```

#### `prometheus`
Enables Prometheus metric instrumentation using Caddy's built-in Prometheus registry (`ctx.GetMetricsRegistry()`):
```Caddyfile
prometheus my_cache
# Or:
prometheus {
    prefix my_cache
}
```
When a prefix is configured, `mak-cache` automatically exports:
- **Middleware metrics:** `<prefix>_requests`, `<prefix>_hits`, `<prefix>_stale_count`, `<prefix>_collapse_count`, `<prefix>_error_count`, `<prefix>_ttfb_seconds`, and `<prefix>_transfer_seconds`.
- **Storage metrics (scoped with `_entry` or `_metadata`):**
  - Otter: `<prefix>_{entry,metadata}_otter_in_memory_{hits,gets,sets,get_seconds,set_seconds,item_count,bytes_used}`
  - Valkey / Redis: `<prefix>_{entry,metadata}_redis_valkey_{hits,gets,sets,get_errors,set_errors,get_seconds,set_seconds}`

---

## Caddyfile Usage Scopes

### 1. Simple In-Memory Site Cache

Caches responses for `api.example.com` backed by an upstream reverse proxy:

```Caddyfile
api.example.com {
    mak_cache {
        timing {
            ttl 10m
            max_stale 2m
            ttl_splay 5s
        }

        storage in_memory 256MB
    }

    reverse_proxy http://internal-api:8000
}
```

### 2. Global Shared Cache Across Multiple Sites

Define a global cache in the top-level options block. Multiple site blocks reference it, sharing the same in-memory cache instance:

```Caddyfile
{
    mak_cache {
        timing {
            ttl 5m
            max_stale 1m
        }

        storage in_memory 512MB
    }
}

api.example.com {
    mak_cache
    reverse_proxy http://api-service:8080
}

web.example.com {
    mak_cache
    reverse_proxy http://web-service:3000
}
```

### 3. Named Profiles for Different Workloads

Define distinct cache profiles with different TTLs and capacities in the global block, then reference them by name:

```Caddyfile
{
    # Long-lived static assets cache
    mak_cache assets {
        timing {
            ttl 720h # 30 days
        }

        storage in_memory 1GB
    }

    # Short-lived dynamic API cache with singleflight coalescing
    mak_cache api {
        timing {
            ttl 2m
            max_stale 30s
            ttl_splay 3s
        }

        status_timings 404 {
            ttl 30s
        }

        storage in_memory 256MB
    }
}

static1.example.com {
    mak_cache assets
    reverse_proxy http://cdn-origin:8080
}

static2.example.com {
    mak_cache assets
    reverse_proxy http://cdn-origin:8080
}

api.example.com {
    mak_cache api
    reverse_proxy http://api-origin:8080
}
```

### 4. Enterprise Two-Tier Caching (L1 Memory + L2 Valkey/Redis)

Combines fast local RAM with a shared distributed Valkey/Redis instance and in-memory metadata:

```Caddyfile
{
    mak_cache {
        timing {
            ttl 30m
            max_stale 5m
        }

        # Fast local metadata index
        metadata in_memory 64MB

        # Layer 1: In-memory cache (fastest)
        entries in_memory 256MB

        # Layer 2: Distributed Valkey/Redis cluster
        entries valkey valkey.internal.net:6379
    }
}

api.example.com {
    mak_cache
    reverse_proxy http://api-backend:8080
}
```

### 5. Production API Gateway with Query Stripping & Negative Caching

```Caddyfile
api.example.com {
    mak_cache {
        timing {
            ttl 15m
            max_stale 2m
            ttl_splay 5s
        }

        # Cache 404s briefly, but avoid caching 5xx errors
        status_timings 404 {
            ttl 30s
        }

        # Strip marketing / tracking parameters to increase cache hit ratio
        key {
            strip_query_params utm_source utm_medium utm_campaign fbclid gclid
        }

        storage in_memory 512MB

        etag {
            sha256 true
        }

        # Allow HTTP PURGE only with a shared token header
        purge {
            allow_for header X-Purge-Token {$PURGE_TOKEN}
        }
    }

    reverse_proxy http://api-cluster:9000
}
```

---

## Admin API

The plugin automatically registers the `admin.api.mak_cache` module on Caddy's Admin API listener (default `http://localhost:2019`), exposing endpoints to inspect and invalidate individual cached resources and RFC 9875 cache groups:

```text
GET    /mak_cache/{key}/resources
DELETE /mak_cache/{key}/resources
GET    /mak_cache/{key}/groups
DELETE /mak_cache/{key}/groups
```

### Path Parameters

- `{key}`: The cache profile name:
  - Use `default` for unnamed global `mak_cache { ... }` blocks or inline site/route `mak_cache { ... }` blocks without a profile name.
  - Use `<profile_name>` (e.g., `api`, `assets`) when targeting a named global profile (`mak_cache api { ... }`).
  - *Multi-handler fan-out*: When multiple handlers share the same `{key}`, `GET` queries handlers until a match is found. `DELETE` invalidates shared global storage once (avoiding double revision increments) and fans out across all isolated inline handlers that hold a matching resource or group.
- `{type}`: Either `resources` or `groups`.

Unsupported HTTP methods return `405 Method Not Allowed`. Unknown profile keys, uncached resources, or uninitialized groups return `404 Not Found`.

---

### Resource Endpoints (`/mak_cache/{key}/resources`)

Constructs a synthetic request from query parameters to compute the cache key using the profile's `key` configuration (including query parameter sorting, `strip_query_params`, and key hashing options).

#### Query Parameters
- `url` *(required)*: Full URL of the resource (e.g., `https://api.example.com/items/123?page=1`). Include any URL components (`scheme`, `host`, `port`, `path`, `query`) referenced by your `key.components` configuration (defaults to `host`, `path`, `query`).
- `method` *(optional)*: HTTP method (e.g., `GET`), required when `method` is included in `key.components`.
- `header` *(optional, repeatable)*: Request header in `Name:Value` format (no space after `:`, e.g., `header=Accept:application/json&header=X-Tenant:acme`), used when `header.<Name>` is included in `key.components`.

#### Inspect a Resource (`GET`)

```shell
curl -sG "http://localhost:2019/mak_cache/default/resources" \
  --data-urlencode "url=https://api.example.com/items/123" \
  --data-urlencode "method=GET"
```

Response (`200 OK`):
```json
{
  "cache_groups": ["items", "featured"],
  "date": "2026-09-03T18:40:00Z",
  "expires": "2026-09-03T18:50:00Z",
  "evict": "2026-09-03T18:52:00Z",
  "needs_revalidation": false
}
```

#### Invalidate a Resource (`DELETE`)

Marks the resource's metadata with `needs_revalidation: true`, forcing the next incoming request to revalidate against the upstream origin before serving:

```shell
curl -s -X DELETE -G "http://localhost:2019/mak_cache/default/resources" \
  --data-urlencode "url=https://api.example.com/items/123" \
  --data-urlencode "method=GET"
```

Response (`200 OK`):
```json
{
  "success": true,
  "summary": "Resource marked invalid"
}
```

---

### Cache Group Endpoints (`/mak_cache/{key}/groups`)

Inspects or invalidates RFC 9875 `Cache-Groups` scoped by origin (`tls` + `host`) and group name. *(Requires `cache_groups` to remain enabled).*

#### Query Parameters
- `tls` *(required)*: Boolean indicating whether the origin traffic uses TLS (`true` for `https`, `false` for `http`).
- `host` *(required)*: Request `Host` header value of the origin (case-insensitive; include `:port` if requests arrive with an explicit port).
- `name` *(required)*: Exact `Cache-Groups` group name (case-sensitive per RFC 9875).

#### Inspect a Cache Group (`GET`)

```shell
curl -sG "http://localhost:2019/mak_cache/api/groups" \
  --data-urlencode "tls=true" \
  --data-urlencode "host=api.example.com" \
  --data-urlencode "name=products"
```

Response (`200 OK`):
```json
{
  "name": "products",
  "origin": "httpsapi.example.com",
  "revision": 0
}
```

#### Invalidate a Cache Group (`DELETE`)

Increments the group's revision counter, immediately invalidating all cached entries belonging to that group for the specified origin:

```shell
curl -s -X DELETE -G "http://localhost:2019/mak_cache/api/groups" \
  --data-urlencode "tls=true" \
  --data-urlencode "host=api.example.com" \
  --data-urlencode "name=products"
```

Response (`200 OK`):
```json
{
  "success": true,
  "summary": "Group revision incremented"
}
```

---

## Response Verification: RFC 9211 `Cache-Status`

To observe cache performance, inspect the `Cache-Status` header on HTTP responses:

```shell
curl -I https://api.example.com/items/123
```

Example response headers:

```http
HTTP/2 200
Content-Type: application/json
Age: 42
Expires: Thu, 03 Sep 2026 18:50:00 GMT
ETag: "9a2f64c178..."
Cache-Status: github.com/dotvezz/mak-cache; hit; ttl=558; key=98b3ca...
```

On a collapsed cache miss:
```http
Cache-Status: github.com/dotvezz/mak-cache; collapsed; fwd=uri-miss; fwd-status=200; stored; key=98b3ca...
```
