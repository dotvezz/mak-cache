package mak

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/storage"
)

func (m *Middleware) getMetadata(ctx context.Context, key string) (meta *cache.Metadata, found bool) {
	// Prefixing the key with "m" to avoid possible collisions with entry keys, since it's possible to configure a
	// shared storage backend
	key = "m" + key
	var err error
	if m.metadataStorage == nil {
		// Allow for entry storage to act as metadata storage, if no dedicated metadata storage is configured
		var e *cache.Entry
		e, err = m.entryStorage.Get(ctx, key)
		if err == nil {
			meta = &e.Metadata
		}
	} else {
		meta, err = m.metadataStorage.Get(ctx, key)
	}

	found = err == nil
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		m.Error("getMetadata",
			slog.String("key", key),
			slog.String("error", err.Error()),
		)
	}

	return meta, found
}

func (m *Middleware) setMetadata(ctx context.Context, key string, meta *cache.Metadata) error {
	if meta == nil {
		return fmt.Errorf("metadata is nil")
	}

	// Prefixing the key with "m" to avoid possible collisions with entry keys, since it's possible to configure a
	// shared storage backend
	key = "m" + key

	// Allow for entry storage to act as metadata storage, if no dedicated metadata storage is configured
	if m.metadataStorage == nil {
		e := &cache.Entry{
			Metadata: *meta,
		}
		return m.entryStorage.Set(ctx, key, e)
	}

	return m.metadataStorage.Set(ctx, key, meta)
}

func (m *Middleware) updateMetadata(ctx context.Context, key string, md *cache.Metadata) error {
	if md == nil {
		return fmt.Errorf("metadata is nil")
	}

	// Prefixing the key with "m" to avoid possible collisions with entry keys, since it's possible to configure a
	// shared storage backend
	key = "m" + key

	// Allow for entry storage to act as metadata storage, if no dedicated metadata storage is configured
	if m.metadataStorage == nil {
		e := &cache.Entry{
			Metadata: *md,
		}
		return m.entryStorage.Update(ctx, key, e)
	}

	return m.metadataStorage.Update(ctx, key, md)
}

func (m *Middleware) getEntry(ctx context.Context, key string) (entry *cache.Entry, found bool) {
	// Prefixing the key with "e" to avoid possible collisions with metadata keys, since it's possible to configure a
	// shared storage backend
	key = "e" + key
	var err error
	entry, err = m.entryStorage.Get(ctx, key)
	found = err == nil
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		m.Error("getEntry",
			slog.String("key", key),
			slog.String("error", err.Error()),
		)
	}

	return entry, found
}

func (m *Middleware) setEntry(ctx context.Context, key string, entry *cache.Entry) error {
	// Prefixing the key with "e" to avoid possible collisions with metadata keys, since it's possible to configure a
	// shared storage backend
	key = "e" + key
	return m.entryStorage.Set(ctx, key, entry)
}

func (m *Middleware) updateEntry(ctx context.Context, key string, entry *cache.Entry) error {
	// Prefixing the key with "e" to avoid possible collisions with metadata keys, since it's possible to configure a
	// shared storage backend
	key = "e" + key
	return m.entryStorage.Update(ctx, key, entry)
}

func (m *Middleware) invalidateGroup(ctx context.Context, origin, name string) error {
	gd := m.getOrInitializeGroupData(ctx, origin, name)

	gd.Revision++
	return m.groupDataStorage.Set(ctx, origin+name, gd)
}

func (m *Middleware) getGroupData(ctx context.Context, origin, name string) (gd *cache.GroupData, found bool) {
	var err error
	gd, err = m.groupDataStorage.Get(ctx, origin+name)

	if err != nil {
		return nil, false
	}

	return gd, true
}

func (m *Middleware) getOrInitializeGroupData(ctx context.Context, origin, name string) (gd *cache.GroupData) {
	key := origin + name
	g, err := m.groupDataStorage.Get(ctx, key)

	if err != nil && errors.Is(err, storage.ErrNotFound) {
		// If the group isn't found, we want to create a group at revision 0
		g = &cache.GroupData{
			Revision: 0,
			Origin:   origin,
			Name:     name,
			// TODO: Configurable eviction timing - current default is the end of time
		}

		err = m.groupDataStorage.Set(ctx, key, g)
	}

	return g
}
