package mak

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/config"
)

func TestMiddleware_FilesStorageWiring(t *testing.T) {
	dir := t.TempDir()
	metaDir := t.TempDir()

	mw, err := New(WithConfig(config.Config{
		Timing: config.TimingConfig{
			TTL: 5 * time.Minute,
		},
		Storage: []config.StorageConfig{
			{
				Files: &config.FilesConfig{
					Directory: dir,
				},
			},
		},
		MetadataStorage: []config.StorageConfig{
			{
				Files: &config.FilesConfig{
					Directory: metaDir,
				},
			},
		},
	}))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}

	var calls atomic.Int32
	origin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "public, max-age=60")
		_, _ = w.Write([]byte("served-from-disk"))
	})

	handler := mw(origin)

	// First request: miss -> origin -> stored to disk.
	req1 := httptest.NewRequest(http.MethodGet, "http://example.com/resource", nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)

	body1, _ := io.ReadAll(rec1.Body)
	if string(body1) != "served-from-disk" {
		t.Fatalf("first response body = %q, want %q", string(body1), "served-from-disk")
	}

	// Second request: hit -> streamed from disk.
	req2 := httptest.NewRequest(http.MethodGet, "http://example.com/resource", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	body2, _ := io.ReadAll(rec2.Body)
	if string(body2) != "served-from-disk" {
		t.Fatalf("second response body = %q, want %q", string(body2), "served-from-disk")
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("origin called %d times, want 1", got)
	}
}
