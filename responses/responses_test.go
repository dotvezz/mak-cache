package responses

import (
	"net/http"
	"testing"
)

func TestNoopWriter(t *testing.T) {
	nw := NoopWriter{}

	if h := nw.Header(); h == nil {
		t.Error("expected non-nil header from NoopWriter")
	}

	n, err := nw.Write([]byte("hello"))
	if err != nil || n != 5 {
		t.Errorf("Write() = (%d, %v), want (5, nil)", n, err)
	}

	nw.WriteHeader(200) // Should not panic or error
}

func TestOneShot(t *testing.T) {
	t.Run("successful write and fire", func(t *testing.T) {
		rec := NewRecorder()

		rec.Header().Set("X-Custom-Header", "value123")
		rec.WriteHeader(http.StatusCreated)

		n, err := rec.Write([]byte("hello world"))
		if err != nil || n != 11 {
			t.Fatalf("Write() = (%d, %v), want (11, nil)", n, err)
		}

		if rec.Status() != http.StatusCreated {
			t.Errorf("Status() = %d, want %d", rec.Status(), http.StatusCreated)
		}
		if rec.Status() != http.StatusCreated {
			t.Errorf("rec StatusCode = %d, want %d", rec.Status(), http.StatusCreated)
		}
		if rec.Buf.String() != "hello world" {
			t.Errorf("rec Body = %q, want 'hello world'", rec.Buf.String())
		}
	})

	t.Run("Reset method", func(t *testing.T) {
		rec := NewRecorder()

		rec.Header().Set("X-Foo", "Bar")
		rec.WriteHeader(http.StatusAccepted)
		_, _ = rec.Write([]byte("some data"))

		rec.Reset()

		if len(rec.Header()) != 0 {
			t.Errorf("expected empty header after Reset, got %v", rec.Header())
		}
		if rec.Buf.Len() != 0 {
			t.Errorf("expected empty body buffer after Reset, got %q", rec.Buf.String())
		}
	})

	t.Run("multiple writes append to buffer", func(t *testing.T) {
		rec := NewRecorder()
		rec.WriteHeader(http.StatusOK)

		if _, err := rec.Write([]byte("hello ")); err != nil {
			t.Fatalf("first Write() error: %v", err)
		}
		if _, err := rec.Write([]byte("world")); err != nil {
			t.Fatalf("second Write() error: %v", err)
		}

		if got := rec.Buf.String(); got != "hello world" {
			t.Errorf("Buf.String() = %q, want %q", got, "hello world")
		}
	})
}
