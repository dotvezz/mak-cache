package storage_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/storage"
)

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (r *trackingReadCloser) Close() error {
	r.closed = true
	return nil
}

func TestWrap_GetHydratesReadCloserOnPromotion(t *testing.T) {
	rc := &trackingReadCloser{Reader: strings.NewReader("streamed-body")}

	var promotedBody string
	var promotedRC io.ReadCloser
	outer := &mockProvider{
		getFunc: func(ctx context.Context, key string) (*cache.Entry, error) {
			return nil, storage.ErrNotFound
		},
		setFunc: func(ctx context.Context, key string, val *cache.Entry) error {
			promotedBody = string(val.Body)
			promotedRC = val.ReadCloser
			return nil
		},
	}
	inner := &mockProvider{
		getFunc: func(ctx context.Context, key string) (*cache.Entry, error) {
			e := &cache.Entry{Status: 200}
			e.SetReader(rc)
			return e, nil
		},
	}

	wrapped := storage.Wrap[*cache.Entry](inner, outer)
	got, err := wrapped.Get(context.Background(), "k1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !rc.closed {
		t.Error("expected inner ReadCloser to be closed after hydration")
	}
	if got.ReadCloser != nil {
		t.Error("expected returned entry ReadCloser to be nil after hydration")
	}
	if string(got.Body) != "streamed-body" {
		t.Errorf("got Body = %q, want %q", string(got.Body), "streamed-body")
	}
	if promotedBody != "streamed-body" {
		t.Errorf("promoted Body = %q, want %q", promotedBody, "streamed-body")
	}
	if promotedRC != nil {
		t.Error("expected promoted entry ReadCloser to be nil")
	}
}
