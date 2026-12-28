package caddy

import (
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/dotvezz/mak-cache/config"
)

func TestParseStorageConfig_Files(t *testing.T) {
	t.Run("directory and human-readable storage_limit", func(t *testing.T) {
		input := `cache {
			storage files {
				directory /var/cache/mak-cache/
				storage_limit 10MB
			}
			metadata_storage files {
				directory /var/cache/mak-meta
			}
		}`

		d := caddyfile.NewTestDispenser(input)
		d.Next()

		var cfg config.Config
		if err := parseFromCustomHelper(d, &cfg); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if len(cfg.Storage) != 1 || cfg.Storage[0].Files == nil {
			t.Fatalf("expected 1 files storage config, got %+v", cfg.Storage)
		}
		if got := cfg.Storage[0].Files.Directory; got != "/var/cache/mak-cache" {
			t.Errorf("Directory = %q, want %q", got, "/var/cache/mak-cache")
		}
		if got := cfg.Storage[0].Files.StorageLimit; got != 10_000_000 {
			t.Errorf("StorageLimit = %d, want %d", got, 10_000_000)
		}

		if len(cfg.MetadataStorage) != 1 || cfg.MetadataStorage[0].Files == nil {
			t.Fatalf("expected 1 files metadata storage config, got %+v", cfg.MetadataStorage)
		}
		if got := cfg.MetadataStorage[0].Files.Directory; got != "/var/cache/mak-meta" {
			t.Errorf("Metadata Directory = %q, want %q", got, "/var/cache/mak-meta")
		}
		if got := cfg.MetadataStorage[0].Files.StorageLimit; got != 0 {
			t.Errorf("Metadata StorageLimit = %d, want 0", got)
		}
	})

	t.Run("raw byte storage_limit", func(t *testing.T) {
		input := `cache {
			storage files {
				directory /tmp/cache
				storage_limit 4096
			}
		}`

		d := caddyfile.NewTestDispenser(input)
		d.Next()

		var cfg config.Config
		if err := parseFromCustomHelper(d, &cfg); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := cfg.Storage[0].Files.StorageLimit; got != 4096 {
			t.Errorf("StorageLimit = %d, want 4096", got)
		}
	})

	t.Run("errors", func(t *testing.T) {
		cases := []struct {
			name  string
			input string
		}{
			{
				name: "unexpected positional argument",
				input: `cache {
					storage files /tmp/cache
				}`,
			},
			{
				name: "unknown subkey",
				input: `cache {
					storage files {
						unknown_key value
					}
				}`,
			},
			{
				name: "invalid storage_limit",
				input: `cache {
					storage files {
						storage_limit not-a-size
					}
				}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				d := caddyfile.NewTestDispenser(tc.input)
				d.Next()

				var cfg config.Config
				if err := parseFromCustomHelper(d, &cfg); err == nil {
					t.Error("expected error, got nil")
				}
			})
		}
	})
}
