package caddy

import (
	"reflect"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/dotvezz/mak-cache/config"
)

func TestParseFromCustomHelper(t *testing.T) {
	input := `cache {
		timing {
			ttl 10s
			max_stale 5m
			ttl_splay 1s
			stale_if_error 2m
		}
		status_timings 404 500 {
			ttl 1m
		}
		etag {
			disable false
			crc32 true
			sha256 false
		}
		key {
			components method path query
			strip_query_params query1 query2
			no_query_sort true
			fnv_hash true
			no_hash false
		}
		headers {
			override_origin_cache_control true
			override_client_cache_control true
		}
		storage otter {
			memory_limit 5000000
		}
		metadata_storage otter {
			memory_limit 10000000
		}
		group_data_storage otter {
			memory_limit 5000000
		}
		cache_groups {
			disable true
		}
		refresh {
			disable true
			timeout 500ms
		}
		prometheus my_prefix
	}`

	d := caddyfile.NewTestDispenser(input)
	// Consume the outer block/directive name "cache"
	d.Next()

	var cfg config.Config
	err := parseFromCustomHelper(d, &cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify Timing
	expectedTiming := config.TimingConfig{
		TTL:          10 * time.Second,
		MaxStale:     5 * time.Minute,
		TTLSplay:     1 * time.Second,
		StaleIfError: 2 * time.Minute,
	}
	if !reflect.DeepEqual(cfg.Timing, expectedTiming) {
		t.Errorf("expected Timing %+v, got %+v", expectedTiming, cfg.Timing)
	}

	// Verify StatusTimings
	if len(cfg.StatusTimings) != 2 {
		t.Errorf("expected 2 status timings, got %d", len(cfg.StatusTimings))
	}
	expectedStatusTiming := config.StatusTimingConfig{
		TTL: 1 * time.Minute,
	}
	for _, code := range []int{404, 500} {
		if got, ok := cfg.StatusTimings[code]; !ok {
			t.Errorf("missing status timing for %d", code)
		} else if !reflect.DeepEqual(got, expectedStatusTiming) {
			t.Errorf("for code %d: expected status timing %+v, got %+v", code, expectedStatusTiming, got)
		}
	}

	// Verify ETag
	expectedETag := config.ETagConfig{
		Disable: false,
		CRC32:   true,
		SHA256:  false,
	}
	if !reflect.DeepEqual(cfg.ETag, expectedETag) {
		t.Errorf("expected ETag %+v, got %+v", expectedETag, cfg.ETag)
	}

	// Verify Key
	expectedKey := config.CacheKeyConfig{
		Components:       []string{"method", "path", "query"},
		StripQueryParams: []string{"query1", "query2"},
		NoQuerySort:      true,
		FNVHash:          true,
		NoHash:           false,
	}
	if !reflect.DeepEqual(cfg.Key, expectedKey) {
		t.Errorf("expected Key %+v, got %+v", expectedKey, cfg.Key)
	}

	// Verify Headers
	expectedHeaders := config.HeadersConfig{
		OverrideOriginCacheControl: true,
		OverrideClientCacheControl: true,
	}
	if !reflect.DeepEqual(cfg.Headers, expectedHeaders) {
		t.Errorf("expected Headers %+v, got %+v", expectedHeaders, cfg.Headers)
	}

	// Verify Storage
	if len(cfg.Storage) != 1 {
		t.Fatalf("expected 1 storage config, got %v", len(cfg.Storage))
	}
	s := cfg.Storage[0]
	if s.Otter == nil {
		t.Fatal("expected Storage.Otter to not be nil")
	}

	// Verify MetadataStorage
	if len(cfg.MetadataStorage) != 1 {
		t.Fatalf("expected 1 metadata storage config, got %v", len(cfg.MetadataStorage))
	}
	m := cfg.MetadataStorage[0]
	if m.Otter == nil {
		t.Fatal("expected MetadataStorage.Otter to not be nil")
	}

	// Verify GroupDataStorage
	if len(cfg.GroupDataStorage) != 1 {
		t.Fatalf("expected 1 group data storage config, got %v", len(cfg.GroupDataStorage))
	}
	g := cfg.GroupDataStorage[0]
	if g.Otter == nil {
		t.Fatal("expected GroupDataStorage.Otter to not be nil")
	}

	// Verify Groups
	expectedGroups := config.GroupsConfig{
		Disable: true,
	}
	if !reflect.DeepEqual(cfg.Groups, expectedGroups) {
		t.Errorf("expected Groups %+v, got %+v", expectedGroups, cfg.Groups)
	}

	// Verify Refresh
	expectedRefresh := config.RefreshConfig{
		Disable: true,
		Timeout: 500 * time.Millisecond,
	}
	if !reflect.DeepEqual(cfg.Refresh, expectedRefresh) {
		t.Errorf("expected Refresh %+v, got %+v", expectedRefresh, cfg.Refresh)
	}

	// Verify Prometheus
	expectedPrometheus := config.PrometheusConfig{
		Prefix: "my_prefix",
	}
	if !reflect.DeepEqual(cfg.Prometheus, expectedPrometheus) {
		t.Errorf("expected Prometheus %+v, got %+v", expectedPrometheus, cfg.Prometheus)
	}
}

func TestParseFromCustomHelperErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name: "unknown option",
			input: `cache {
				unknown_option value
			}`,
		},
		{
			name: "invalid status code",
			input: `cache {
				status_timings abc {
					ttl 10s
				}
			}`,
		},
		{
			name: "missing status code",
			input: `cache {
				status_timings {
					ttl 10s
				}
			}`,
		},
		{
			name: "invalid boolean",
			input: `cache {
				etag {
					disable invalid_bool
				}
			}`,
		},
		{
			name: "invalid duration",
			input: `cache {
				timing {
					ttl 5_invalid
				}
			}`,
		},
		{
			name: "invalid prometheus arguments",
			input: `cache {
				prometheus prefix1 prefix2
			}`,
		},
		{
			name: "unknown cache_groups subkey",
			input: `cache {
				cache_groups {
					unknown_subkey true
				}
			}`,
		},
		{
			name: "invalid cache_groups disable bool",
			input: `cache {
				cache_groups {
					disable invalid_bool
				}
			}`,
		},
		{
			name: "invalid key fnv_hash bool",
			input: `cache {
				key {
					fnv_hash not_a_bool
				}
			}`,
		},
		{
			name: "invalid key no_hash bool",
			input: `cache {
				key {
					no_hash not_a_bool
				}
			}`,
		},
		{
			name: "unknown headers subkey",
			input: `cache {
				headers {
					unknown_subkey true
				}
			}`,
		},
		{
			name: "invalid headers override_origin_cache_control bool",
			input: `cache {
				headers {
					override_origin_cache_control not_a_bool
				}
			}`,
		},
		{
			name: "invalid valkey timeout",
			input: `cache {
				storage valkey localhost:6379 {
					timeout not_a_duration
				}
			}`,
		},
		{
			name: "invalid in_memory size",
			input: `cache {
				storage in_memory not_a_size
			}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := caddyfile.NewTestDispenser(tc.input)
			d.Next()
			var cfg config.Config
			err := parseFromCustomHelper(d, &cfg)
			if err == nil {
				t.Error("expected error but got nil")
			}
		})
	}
}

func TestParseFromCustomHelper_StorageAliases(t *testing.T) {
	input := `cache {
		entries in_memory 128MB
		entry_storage valkey localhost:6379 {
			timeout 100ms
		}
		metadata in_memory 64MB
		group_data redis {
			address redis.internal:6379
			timeout 75ms
		}
	}`

	d := caddyfile.NewTestDispenser(input)
	d.Next()

	var cfg config.Config
	if err := parseFromCustomHelper(d, &cfg); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(cfg.Storage) != 2 {
		t.Fatalf("expected 2 entry storage configs, got %d", len(cfg.Storage))
	}
	if cfg.Storage[0].Otter == nil || cfg.Storage[0].Otter.MemoryLimit != 128_000_000 {
		t.Errorf("Storage[0] = %+v, want Otter with MemoryLimit 128000000", cfg.Storage[0])
	}
	if cfg.Storage[1].Valkey == nil || cfg.Storage[1].Valkey.Address != "localhost:6379" || cfg.Storage[1].Valkey.Timeout != 100*time.Millisecond {
		t.Errorf("Storage[1] = %+v, want Valkey localhost:6379 timeout 100ms", cfg.Storage[1])
	}
	if len(cfg.MetadataStorage) != 1 || cfg.MetadataStorage[0].Otter == nil || cfg.MetadataStorage[0].Otter.MemoryLimit != 64_000_000 {
		t.Errorf("MetadataStorage = %+v, want 1 Otter with MemoryLimit 64000000", cfg.MetadataStorage)
	}
	if len(cfg.GroupDataStorage) != 1 || cfg.GroupDataStorage[0].Valkey == nil || cfg.GroupDataStorage[0].Valkey.Address != "redis.internal:6379" || cfg.GroupDataStorage[0].Valkey.Timeout != 75*time.Millisecond {
		t.Errorf("GroupDataStorage = %+v, want 1 Valkey redis.internal:6379 timeout 75ms", cfg.GroupDataStorage)
	}
}
