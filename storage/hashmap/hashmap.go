// Package hashmap provides a "special" storage provider, not meant to be exposed as a configurable  storage provider
// for most production use cases.
package hashmap

import (
	"context"

	"github.com/dotvezz/mak-cache/storage"
)

func NewProvider[T storage.Storable]() Provider[T] {
	return Provider[T]{m: make(map[string]T)}
}

// Provider is used as the default storage provider for cache.GroupData if no other provider is specified. It has
// limited functionality that makes it suitable for cache.GroupData specifically, and not cache.Entry or cache.Metadata.
// Most notably, it does not support timed expiry or LRU eviction. For cache.GroupData, which is small and does not
// expire, it is a suitable choice. For any other storable type, it is not recommended and therefore no support for it
// is provided via the standard config.Config struct.
type Provider[T storage.Storable] struct {
	m map[string]T
}

func (p Provider[T]) Get(_ context.Context, k string) (v T, err error) {
	var ok bool
	if v, ok = p.m[k]; !ok {
		err = storage.ErrNotFound
	}
	return v, err
}

func (p Provider[T]) Set(_ context.Context, k string, v T) error {
	p.m[k] = v
	return nil
}

func (p Provider[T]) Update(ctx context.Context, k string, v T) error {
	return p.Set(ctx, k, v)
}
