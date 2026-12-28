package cache

import (
	"bufio"
	"bytes"
	"io"
	"testing"
	"time"
)

func TestEntry_UnmarshalWithoutBodyAndReader(t *testing.T) {
	src := &Entry{
		Status: 201,
		Body:   []byte("payload-bytes"),
		Headers: [][2]string{
			{"Content-Type", "application/octet-stream"},
		},
		Metadata: Metadata{
			ETag:  `"etag-123"`,
			Evict: time.Now().Add(10 * time.Minute).Truncate(time.Second),
		},
	}

	var buf bytes.Buffer
	if err := src.MarshalTo(&buf); err != nil {
		t.Fatalf("MarshalTo error: %v", err)
	}

	var dst Entry
	br := bufio.NewReader(&buf)
	if err := dst.UnmarshalWithoutBody(br); err != nil {
		t.Fatalf("UnmarshalWithoutBody error: %v", err)
	}

	if dst.Status != src.Status {
		t.Errorf("Status = %d, want %d", dst.Status, src.Status)
	}
	if dst.ETag != src.ETag {
		t.Errorf("ETag = %q, want %q", dst.ETag, src.ETag)
	}
	if len(dst.Body) != 0 {
		t.Errorf("expected empty Body from UnmarshalWithoutBody, got %q", string(dst.Body))
	}

	remaining, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("reading remaining body: %v", err)
	}
	if string(remaining) != string(src.Body) {
		t.Errorf("remaining body = %q, want %q", string(remaining), string(src.Body))
	}

	// Close with nil ReadCloser should be a no-op.
	if err := dst.Close(); err != nil {
		t.Errorf("Close() on nil ReadCloser returned error: %v", err)
	}

	// Close with non-nil ReadCloser should delegate to it.
	dst.SetReader(io.NopCloser(bytes.NewReader(remaining)))
	if err := dst.Close(); err != nil {
		t.Errorf("Close() on non-nil ReadCloser returned error: %v", err)
	}
}
