package cache

import (
	"math"
	"strings"
	"testing"
	"time"
)

type storable interface {
	HeapSize() int
	RefreshHeapSize()
	MarshalTo(Writer) error
	Unmarshal(Reader) error
	EvictAt() time.Time
}

var (
	_ storable = (*Entry)(nil)
	_ storable = (*Metadata)(nil)
	_ storable = (*GroupData)(nil)
)

func TestGroupMetadata_EvictAt(t *testing.T) {
	t.Run("non-zero Evict returns configured time", func(t *testing.T) {
		evict := time.Now().Add(10 * time.Minute)
		gm := &GroupData{
			Name:     "users",
			Revision: 1,
			Evict:    evict,
		}
		if got := gm.EvictAt(); !got.Equal(evict) {
			t.Errorf("EvictAt() = %v, want %v", got, evict)
		}
	})

	t.Run("zero Evict returns far-future endOfTime", func(t *testing.T) {
		now := time.Now()
		gm := &GroupData{
			Name:     "users",
			Revision: 1,
		}
		got := gm.EvictAt()
		if got.IsZero() {
			t.Fatal("EvictAt() returned zero time for zero Evict, expected non-zero far-future time")
		}
		if !got.After(now) {
			t.Errorf("EvictAt() = %v, expected to be after %v", got, now)
		}
		if ttl := got.Sub(now); ttl <= 0 {
			t.Errorf("EvictAt().Sub(now) = %v, expected positive duration", ttl)
		}
	})
}

func TestGroupMetadata_HeapSize(t *testing.T) {
	t.Run("computes lazily when not refreshed", func(t *testing.T) {
		empty := &GroupData{}
		withKey := &GroupData{
			Name:     dyn("group:products"),
			Revision: 3,
		}

		emptySize := empty.HeapSize()
		if emptySize <= 0 {
			t.Fatalf("empty.HeapSize() = %d, expected > 0", emptySize)
		}

		withKeySize := withKey.HeapSize()
		if withKeySize <= emptySize {
			t.Errorf("withKey.HeapSize() = %d, expected > empty.HeapSize() (%d)", withKeySize, emptySize)
		}
	})

	t.Run("caches size until RefreshHeapSize is called", func(t *testing.T) {
		gm := &GroupData{
			Name:     dyn("short"),
			Revision: 1,
		}
		initial := gm.HeapSize()

		gm.Name = strings.Repeat("x", 256)
		if cached := gm.HeapSize(); cached != initial {
			t.Errorf("HeapSize() changed before RefreshHeapSize(): got %d, want cached %d", cached, initial)
		}

		gm.RefreshHeapSize()
		grown := gm.HeapSize()
		if grown <= initial {
			t.Errorf("HeapSize() after growing Key and RefreshHeapSize() = %d, want > %d", grown, initial)
		}

		gm.Name = ""
		gm.RefreshHeapSize()
		shrunk := gm.HeapSize()
		if shrunk >= initial {
			t.Errorf("HeapSize() after clearing Key and RefreshHeapSize() = %d, want < %d", shrunk, initial)
		}
	})
}

func TestGroupMetadata_HeapSizeAccuracy(t *testing.T) {
	longGroupKey := strings.Repeat("g", 256)

	tests := []struct {
		name      string
		threshold float64
		factory   func() *GroupData
	}{
		{
			name:      "Minimal / Empty GroupMetadata",
			threshold: 0.30,
			factory: func() *GroupData {
				gm := &GroupData{}
				gm.RefreshHeapSize()
				return gm
			},
		},
		{
			name:      "Short Group Key",
			threshold: 0.25,
			factory: func() *GroupData {
				gm := &GroupData{
					Name:     dyn("users"),
					Revision: 1,
				}
				gm.RefreshHeapSize()
				return gm
			},
		},
		{
			name:      "Typical Group Key",
			threshold: 0.15,
			factory: func() *GroupData {
				gm := &GroupData{
					Name:     dyn("tenant:12345:group:products:featured"),
					Revision: 42,
					Evict:    time.Now().Add(time.Hour),
				}
				gm.RefreshHeapSize()
				return gm
			},
		},
		{
			name:      "Long Group Key (256B)",
			threshold: 0.10,
			factory: func() *GroupData {
				gm := &GroupData{
					Name:     dyn(longGroupKey),
					Revision: math.MaxUint16,
					Evict:    time.Now().Add(24 * time.Hour),
				}
				gm.RefreshHeapSize()
				return gm
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sample := tt.factory()
			estimated := float64(sample.HeapSize())

			const iterations = 5000
			actual := float64(measureAlloc(iterations, tt.factory))

			t.Logf("[%s] Estimated HeapSize(): %.0f bytes, Actual measured TotalAlloc: %.0f bytes", tt.name, estimated, actual)

			if actual > 0 {
				diff := math.Abs(estimated - actual)
				ratio := diff / actual
				t.Logf("[%s] Absolute Difference: %.0f bytes (%.2f%%)", tt.name, diff, ratio*100)

				if ratio > tt.threshold {
					t.Errorf("[%s] HeapSize estimate %.0f bytes deviated by %.2f%% from actual measured heap alloc %.0f bytes (threshold: %.0f%%)",
						tt.name, estimated, ratio*100, actual, tt.threshold*100)
				}
			}
		})
	}
}
