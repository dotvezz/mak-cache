package files

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
)

func TestNewProvider(t *testing.T) {
	t.Run("valid writable directory", func(t *testing.T) {
		p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
			Directory: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if p == nil {
			t.Fatal("expected non-nil provider")
		}
	})

	t.Run("nonexistent directory", func(t *testing.T) {
		badDir := filepath.Join(t.TempDir(), "does-not-exist")
		p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
			Directory: badDir,
		})
		if err == nil {
			t.Fatal("expected error for nonexistent directory, got nil")
		}
		if p != nil {
			t.Fatalf("expected nil provider on error, got %v", p)
		}
	})
}

func TestProvider_Entry_SetGet(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	evict := time.Now().Add(10 * time.Minute).Truncate(time.Second)
	want := &cache.Entry{
		Status: 200,
		Body:   []byte("hello filesystem cache"),
		Headers: [][2]string{
			{"Content-Type", "text/plain"},
		},
		Metadata: cache.Metadata{
			ETag:  `"abc123"`,
			Evict: evict,
		},
	}

	if err := p.Set(ctx, "entry1", want); err != nil {
		t.Fatalf("Set() error: %v", err)
	}

	got, err := p.Get(ctx, "entry1")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	defer got.Close()

	if got.Status != want.Status {
		t.Errorf("Status = %d, want %d", got.Status, want.Status)
	}
	if got.ETag != want.ETag {
		t.Errorf("ETag = %q, want %q", got.ETag, want.ETag)
	}
	if got.ReadCloser == nil {
		t.Fatal("expected ReadCloser to be set for *cache.Entry")
	}

	body, err := io.ReadAll(got.ReadCloser)
	if err != nil {
		t.Fatalf("reading entry body: %v", err)
	}
	if string(body) != string(want.Body) {
		t.Errorf("Body = %q, want %q", string(body), string(want.Body))
	}
}

func TestProvider_Metadata_SetGet(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Metadata, *cache.Metadata](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	want := &cache.Metadata{
		ETag:  `"meta-etag"`,
		Evict: time.Now().Add(5 * time.Minute).Truncate(time.Second),
	}

	if err := p.Set(ctx, "meta1", want); err != nil {
		t.Fatalf("Set() error: %v", err)
	}

	got, err := p.Get(ctx, "meta1")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}

	if got.ETag != want.ETag {
		t.Errorf("ETag = %q, want %q", got.ETag, want.ETag)
	}
}

func TestProvider_GroupData_SetGet(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.GroupData, *cache.GroupData](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	want := &cache.GroupData{
		Name:     "products",
		Revision: 3,
	}

	if err := p.Set(ctx, "group1", want); err != nil {
		t.Fatalf("Set() error: %v", err)
	}

	got, err := p.Get(ctx, "group1")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}

	if got.Name != want.Name {
		t.Errorf("Name = %q, want %q", got.Name, want.Name)
	}
	if got.Revision != want.Revision {
		t.Errorf("Revision = %d, want %d", got.Revision, want.Revision)
	}
}

func TestProvider_SetOverwritesExistingKey(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	evict := time.Now().Add(5 * time.Minute)
	if err := p.Set(ctx, "k", &cache.Entry{
		Status:   200,
		Body:     []byte("initial-longer-body"),
		Metadata: cache.Metadata{Evict: evict},
	}); err != nil {
		t.Fatalf("first Set() error: %v", err)
	}
	if err := p.Set(ctx, "k", &cache.Entry{
		Status:   201,
		Body:     []byte("new"),
		Metadata: cache.Metadata{Evict: evict},
	}); err != nil {
		t.Fatalf("second Set() error: %v", err)
	}

	got, err := p.Get(ctx, "k")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	defer got.Close()

	if got.Status != 201 {
		t.Errorf("Status = %d, want 201", got.Status)
	}
	body, err := io.ReadAll(got.ReadCloser)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	if string(body) != "new" {
		t.Errorf("Body = %q, want %q", string(body), "new")
	}
}

func TestProvider_GetMissingReturnsErrNotFound(t *testing.T) {
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	_, err = p.Get(context.Background(), "missing")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Get() error = %v, want %v", err, storage.ErrNotFound)
	}
}

func TestProvider_GetExpiredReturnsErrNotFound(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	expired := &cache.Entry{
		Status: 200,
		Body:   []byte("stale"),
		Metadata: cache.Metadata{
			Evict: time.Now().Add(-1 * time.Minute),
		},
	}

	if err := p.Set(ctx, "expired", expired); err != nil {
		t.Fatalf("Set() error: %v", err)
	}

	_, err = p.Get(ctx, "expired")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Get() error = %v, want %v", err, storage.ErrNotFound)
	}
}

func TestProvider_Update(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	v1 := &cache.Entry{
		Status:   200,
		Body:     []byte("v1"),
		Metadata: cache.Metadata{Evict: time.Now().Add(5 * time.Minute)},
	}
	v2 := &cache.Entry{
		Status:   200,
		Body:     []byte("v2"),
		Metadata: cache.Metadata{Evict: time.Now().Add(5 * time.Minute)},
	}

	if err := p.Set(ctx, "k", v1); err != nil {
		t.Fatalf("Set() error: %v", err)
	}
	if err := p.Update(ctx, "k", v2); err != nil {
		t.Fatalf("Update() error: %v", err)
	}

	got, err := p.Get(ctx, "k")
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	defer got.Close()

	body, err := io.ReadAll(got.ReadCloser)
	if err != nil {
		t.Fatalf("ReadAll error: %v", err)
	}
	if string(body) != "v2" {
		t.Errorf("Body = %q, want %q", string(body), "v2")
	}
}

func TestProvider_LRUEviction(t *testing.T) {
	ctx := context.Background()
	entry := func(payload string) *cache.Entry {
		return &cache.Entry{
			Status:   200,
			Body:     []byte(payload),
			Metadata: cache.Metadata{Evict: time.Now().Add(10 * time.Minute)},
		}
	}

	// Set a limit large enough for ~1 entry but smaller than 2 entries (~200 bytes serialized each).
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory:    t.TempDir(),
		StorageLimit: 250,
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	if err := p.Set(ctx, "k1", entry(string(make([]byte, 120)))); err != nil {
		t.Fatalf("Set(k1) error: %v", err)
	}
	if err := p.Set(ctx, "k2", entry(string(make([]byte, 120)))); err != nil {
		t.Fatalf("Set(k2) error: %v", err)
	}

	if _, err := p.Get(ctx, "k1"); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("expected k1 to be evicted (ErrNotFound), got err=%v", err)
	}
	got, err := p.Get(ctx, "k2")
	if err != nil {
		t.Fatalf("expected k2 to remain cached, got err=%v", err)
	}
	got.Close()
}

func TestProvider_ConcurrentSetGet(t *testing.T) {
	ctx := context.Background()
	p, err := NewProvider[cache.Entry, *cache.Entry](config.FilesConfig{
		Directory: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewProvider error: %v", err)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := "shared"
			val := &cache.Entry{
				Status:   200,
				Body:     []byte("concurrent-body"),
				Metadata: cache.Metadata{Evict: time.Now().Add(5 * time.Minute)},
			}
			for range 10 {
				if err := p.Set(ctx, key, val); err != nil {
					t.Errorf("worker %d Set error: %v", id, err)
					return
				}
				got, err := p.Get(ctx, key)
				if err != nil {
					t.Errorf("worker %d Get error: %v", id, err)
					return
				}
				got.Close()
			}
		}(i)
	}
	wg.Wait()
}
