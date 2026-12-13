package cache

import (
	"math"
	"strconv"
	"testing"
	"time"
)

func TestMetadata_EvictAt(t *testing.T) {
	t.Run("non-zero Evict", func(t *testing.T) {
		now := time.Now()
		meta := &Metadata{Evict: now}
		if meta.EvictAt() != now {
			t.Errorf("EvictAt() = %v, want %v", meta.EvictAt(), now)
		}
	})

	t.Run("zero Evict", func(t *testing.T) {
		meta := &Metadata{}
		if !meta.EvictAt().IsZero() {
			t.Errorf("EvictAt() = %v, want zero time", meta.EvictAt())
		}
	})
}

func TestMetadata_HeapSize(t *testing.T) {
	t.Run("computes lazily when RefreshHeapSize was not called", func(t *testing.T) {
		empty := &Metadata{}
		if got := empty.HeapSize(); got != metaBaseHeapSize {
			t.Errorf("empty.HeapSize() = %d, want %d", got, metaBaseHeapSize)
		}

		populated := &Metadata{
			ETag:         dyn(`"etag-1"`),
			Vary:         dynSlice([]string{"accept-encoding"}),
			CacheControl: dynSlice([]string{"public", "max-age=60"}),
			Variants:     dynSlice([]string{"/v1/resource"}),
			CacheGroups:  dynSlice([]string{"users", "catalog"}),
		}
		if got := populated.HeapSize(); got <= metaBaseHeapSize {
			t.Errorf("populated.HeapSize() = %d, want > %d", got, metaBaseHeapSize)
		}
	})

	t.Run("each dynamic field contributes to HeapSize", func(t *testing.T) {
		m := &Metadata{}
		prev := m.HeapSize()

		steps := []struct {
			field  string
			mutate func(*Metadata)
		}{
			{"ETag", func(m *Metadata) { m.ETag = dyn(`"etag-value"`) }},
			{"Vary", func(m *Metadata) { m.Vary = dynSlice([]string{"Accept-Encoding"}) }},
			{"CacheControl", func(m *Metadata) { m.CacheControl = dynSlice([]string{"max-age=300"}) }},
			{"Variants", func(m *Metadata) { m.Variants = dynSlice([]string{"variant-key-1"}) }},
			{"CacheGroups", func(m *Metadata) { m.CacheGroups = dynSlice([]string{"group:users", "group:posts"}) }},
		}

		for _, step := range steps {
			step.mutate(m)
			if cached := m.HeapSize(); cached != prev {
				t.Errorf("HeapSize() changed after mutating %s before RefreshHeapSize(): got %d, want %d", step.field, cached, prev)
			}
			m.RefreshHeapSize()
			next := m.HeapSize()
			if next <= prev {
				t.Errorf("HeapSize() after setting %s and RefreshHeapSize() = %d, want > %d", step.field, next, prev)
			}
			prev = next
		}

		m.ETag = ""
		m.Vary = nil
		m.CacheControl = nil
		m.Variants = nil
		m.CacheGroups = nil
		m.RefreshHeapSize()
		if got := m.HeapSize(); got != metaBaseHeapSize {
			t.Errorf("HeapSize() after clearing all fields = %d, want %d", got, metaBaseHeapSize)
		}
	})

	t.Run("accounts for string slice spare capacity", func(t *testing.T) {
		tight := &Metadata{
			Variants:    make([]string, 1, 1),
			CacheGroups: make([]string, 1, 1),
		}
		tight.Variants[0] = "k1"
		tight.CacheGroups[0] = "g1"

		spare := &Metadata{
			Variants:    make([]string, 1, 16),
			CacheGroups: make([]string, 1, 16),
		}
		spare.Variants[0] = "k1"
		spare.CacheGroups[0] = "g1"

		if spare.HeapSize() <= tight.HeapSize() {
			t.Errorf("spare.HeapSize() (%d) should exceed tight.HeapSize() (%d)", spare.HeapSize(), tight.HeapSize())
		}
	})
}

func TestMetadata_HeapSizeAccuracy(t *testing.T) {
	tests := []struct {
		name      string
		threshold float64
		factory   func() *Metadata
	}{
		{
			name:      "Minimal / Empty Metadata",
			threshold: 0.15,
			factory: func() *Metadata {
				m := &Metadata{
					Date:    time.Now(),
					Expires: time.Now().Add(time.Minute),
					Evict:   time.Now().Add(time.Minute),
				}
				m.RefreshHeapSize()
				return m
			},
		},
		{
			name:      "Typical Metadata with CacheGroups",
			threshold: 0.15,
			factory: func() *Metadata {
				m := &Metadata{
					ETag:         dyn(`"meta-v1-hash-12345"`),
					Vary:         dynSlice([]string{"accept-encoding", "accept-language"}),
					CacheControl: dynSlice([]string{"public", "max-age=86400"}),
					CacheGroups:  dynSlice([]string{"tenant:42", "catalog:products"}),
					Date:         time.Now(),
					Expires:      time.Now().Add(24 * time.Hour),
					Evict:        time.Now().Add(24 * time.Hour),
				}
				m.RefreshHeapSize()
				return m
			},
		},
		{
			name:      "Variant and Group-Heavy Metadata",
			threshold: 0.15,
			factory: func() *Metadata {
				variants := make([]string, 20)
				for i := range variants {
					variants[i] = "/api/v2/items/variant/" + strconv.Itoa(i)
				}
				groups := make([]string, 12)
				for i := range groups {
					groups[i] = "tenant:42:group:segment:" + strconv.Itoa(i)
				}
				m := &Metadata{
					ETag:              dyn(`"heavy-meta-etag-v1"`),
					Vary:              dynSlice([]string{"accept", "accept-encoding", "accept-language", "origin"}),
					CacheControl:      dynSlice([]string{"public", "max-age=60", "stale-while-revalidate=30"}),
					Variants:          variants,
					CacheGroups:       groups,
					NeedsRevalidation: true,
					Date:              time.Now(),
					Expires:           time.Now().Add(time.Minute),
					Evict:             time.Now().Add(2 * time.Minute),
				}
				m.RefreshHeapSize()
				return m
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
