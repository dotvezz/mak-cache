package otter

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
)

func TestNewProvider(t *testing.T) {
	t.Run("Valid configuration", func(t *testing.T) {
		cfg := config.OtterConfig{
			MemoryLimit: 10000,
		}

		provider, err := NewProvider[*cache.Metadata](cfg)
		if err != nil {
			t.Fatalf("expected no error creating provider, got: %v", err)
		}
		if provider == nil {
			t.Fatal("expected provider to be non-nil")
		}
	})

	t.Run("Invalid configuration", func(t *testing.T) {
		cfg := config.OtterConfig{
			MemoryLimit: 0,
		}

		provider, err := NewProvider[*cache.Metadata](cfg)
		if err == nil {
			t.Fatal("expected error creating provider with invalid memory limit, got nil")
		}
		if provider != nil {
			t.Errorf("expected provider to be nil on error, got %v", provider)
		}
	})
}

func TestProvider_Metadata_SetGet(t *testing.T) {
	type testCase[T storage.Storable] struct {
		name                       string
		key                        string
		value                      *cache.Metadata
		wantSetError, wantGetError bool
	}
	tests := []testCase[*cache.Metadata]{
		{
			name: "simple",
			key:  "simple",
			value: &cache.Metadata{
				ETag: "eTag",
			},
		},
	}
	p, _ := NewProvider[*cache.Metadata](config.OtterConfig{
		MemoryLimit: 10_000_000,
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := p.Set(context.Background(), tt.key, tt.value)
			if err != nil && !tt.wantSetError {
				t.Errorf("Get() error = %v, wantErr %v", err, tt.wantSetError)
				return
			}
			got, err := p.Get(context.Background(), tt.key)
			if err != nil != tt.wantGetError {
				t.Errorf("Get() error = %v, wantErr %v", err, tt.wantGetError)
				return
			}
			if !reflect.DeepEqual(got, tt.value) {
				t.Errorf("Get() got = %v, want %v", got, tt.value)
			}
		})
	}
}

func TestProvider_GetMissingReturnsErrNotFound(t *testing.T) {
	p, err := NewProvider[*cache.Metadata](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	_, err = p.Get(context.Background(), "missing")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Get(missing) error = %v, want %v", err, storage.ErrNotFound)
	}
}

func TestProvider_Entry_SetGetUpdate(t *testing.T) {
	p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	ctx := context.Background()
	v1 := &cache.Entry{
		Status: 200,
		Body:   []byte("v1"),
		Metadata: cache.Metadata{
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		},
	}
	v2 := &cache.Entry{
		Status: 200,
		Body:   []byte("v2"),
		Metadata: cache.Metadata{
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		},
	}

	if err := p.Set(ctx, "k1", v1); err != nil {
		t.Fatalf("Set() unexpected error: %v", err)
	}
	got1, err := p.Get(ctx, "k1")
	if err != nil {
		t.Fatalf("Get() unexpected error: %v", err)
	}
	if string(got1.Body) != "v1" {
		t.Errorf("Get() body = %q, want %q", string(got1.Body), "v1")
	}

	if err := p.Update(ctx, "k1", v2); err != nil {
		t.Fatalf("Update() unexpected error: %v", err)
	}
	got2, err := p.Get(ctx, "k1")
	if err != nil {
		t.Fatalf("Get() after Update unexpected error: %v", err)
	}
	if string(got2.Body) != "v2" {
		t.Errorf("Get() after Update body = %q, want %q", string(got2.Body), "v2")
	}
}
