package memcached

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/metrics"
	"github.com/dotvezz/mak-cache/storage"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func counterVal(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		t.Fatalf("failed to read counter: %v", err)
	}
	return m.GetCounter().GetValue()
}

func gaugeVal(t *testing.T, g prometheus.GaugeFunc) float64 {
	t.Helper()
	var m dto.Metric
	if err := g.Write(&m); err != nil {
		t.Fatalf("failed to read gauge: %v", err)
	}
	return m.GetGauge().GetValue()
}

var (
	_ metrics.Provisioner = (*Provider[*cache.Entry])(nil)
	_ metrics.Provisioner = (*Provider[*cache.Metadata])(nil)
)

func gatherMap(t *testing.T, reg prometheus.Gatherer) map[string]*dto.MetricFamily {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("failed to gather metrics: %v", err)
	}
	res := make(map[string]*dto.MetricFamily, len(mfs))
	for _, mf := range mfs {
		res[mf.GetName()] = mf
	}
	return res
}

func TestProvider_ProvisionMetrics_Entry(t *testing.T) {
	p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	reg := prometheus.NewRegistry()
	if err := p.ProvisionMetrics("mak", reg); err != nil {
		t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
	}

	got := gatherMap(t, reg)
	want := map[string]dto.MetricType{
		"mak_entry_otter_in_memory_hits":        dto.MetricType_COUNTER,
		"mak_entry_otter_in_memory_gets":        dto.MetricType_COUNTER,
		"mak_entry_otter_in_memory_sets":        dto.MetricType_COUNTER,
		"mak_entry_otter_in_memory_get_seconds": dto.MetricType_HISTOGRAM,
		"mak_entry_otter_in_memory_set_seconds": dto.MetricType_HISTOGRAM,
		"mak_entry_otter_in_memory_item_count":  dto.MetricType_GAUGE,
		"mak_entry_otter_in_memory_bytes_used":  dto.MetricType_GAUGE,
	}

	if len(got) != len(want) {
		t.Errorf("registered %d metric families, want %d", len(got), len(want))
	}

	for name, wantType := range want {
		mf, ok := got[name]
		if !ok {
			t.Errorf("expected metric %q to be registered", name)
			continue
		}
		if mf.GetType() != wantType {
			t.Errorf("metric %q type = %v, want %v", name, mf.GetType(), wantType)
		}
		if !strings.Contains(mf.GetHelp(), "Entry") {
			t.Errorf("metric %q help %q expected to contain 'Entry'", name, mf.GetHelp())
		}
	}
}

func TestProvider_ProvisionMetrics_Metadata(t *testing.T) {
	p, err := NewProvider[*cache.Metadata](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	reg := prometheus.NewRegistry()
	if err := p.ProvisionMetrics("mak", reg); err != nil {
		t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
	}

	got := gatherMap(t, reg)
	want := map[string]dto.MetricType{
		"mak_metadata_otter_in_memory_hits":        dto.MetricType_COUNTER,
		"mak_metadata_otter_in_memory_gets":        dto.MetricType_COUNTER,
		"mak_metadata_otter_in_memory_sets":        dto.MetricType_COUNTER,
		"mak_metadata_otter_in_memory_get_seconds": dto.MetricType_HISTOGRAM,
		"mak_metadata_otter_in_memory_set_seconds": dto.MetricType_HISTOGRAM,
		"mak_metadata_otter_in_memory_item_count":  dto.MetricType_GAUGE,
		"mak_metadata_otter_in_memory_bytes_used":  dto.MetricType_GAUGE,
	}

	if len(got) != len(want) {
		t.Errorf("registered %d metric families, want %d", len(got), len(want))
	}

	for name, wantType := range want {
		mf, ok := got[name]
		if !ok {
			t.Errorf("expected metric %q to be registered", name)
			continue
		}
		if mf.GetType() != wantType {
			t.Errorf("metric %q type = %v, want %v", name, mf.GetType(), wantType)
		}
		if !strings.Contains(mf.GetHelp(), "Metadata") {
			t.Errorf("metric %q help %q expected to contain 'Metadata'", name, mf.GetHelp())
		}
	}
}

func TestProvider_ProvisionMetrics_DuplicateRegistrationError(t *testing.T) {
	p1, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}
	p2, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	reg := prometheus.NewRegistry()
	if err := p1.ProvisionMetrics("dup", reg); err != nil {
		t.Fatalf("first ProvisionMetrics() unexpected error: %v", err)
	}
	if err := p2.ProvisionMetrics("dup", reg); err == nil {
		t.Fatal("second ProvisionMetrics() expected error, got nil")
	}
}

func TestProvider_Metrics_GetHitMissSetUpdate(t *testing.T) {
	p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	reg := prometheus.NewRegistry()
	if err := p.ProvisionMetrics("test", reg); err != nil {
		t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
	}

	ctx := context.Background()

	// 1. Miss
	_, err = p.Get(ctx, "missing")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
	if v := counterVal(t, p.gets); v != 1 {
		t.Errorf("gets after miss = %v, want 1", v)
	}
	if v := counterVal(t, p.hits); v != 0 {
		t.Errorf("hits after miss = %v, want 0", v)
	}
	if v := gaugeVal(t, p.items); v != 0 {
		t.Errorf("items after miss = %v, want 0", v)
	}
	if v := gaugeVal(t, p.bytes); v != 0 {
		t.Errorf("bytes after miss = %v, want 0", v)
	}

	// 2. Set
	entry := &cache.Entry{
		Status: 200,
		Body:   []byte("hello"),
		Metadata: cache.Metadata{
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		},
	}
	if err := p.Set(ctx, "k1", entry); err != nil {
		t.Fatalf("Set(k1) unexpected error: %v", err)
	}
	p.cache.CleanUp()
	if v := counterVal(t, p.sets); v != 1 {
		t.Errorf("sets after Set = %v, want 1", v)
	}
	wantWeight1 := float64(len("k1") + entry.HeapSize() + 8)
	if v := gaugeVal(t, p.items); v != 1 {
		t.Errorf("items after Set = %v, want 1", v)
	}
	if v := gaugeVal(t, p.bytes); v != wantWeight1 {
		t.Errorf("bytes after Set = %v, want %v", v, wantWeight1)
	}

	// 3. Hit
	got, err := p.Get(ctx, "k1")
	if err != nil {
		t.Fatalf("Get(k1) unexpected error: %v", err)
	}
	if string(got.Body) != "hello" {
		t.Errorf("Get(k1) body = %q, want %q", string(got.Body), "hello")
	}
	if v := counterVal(t, p.gets); v != 2 {
		t.Errorf("gets after hit = %v, want 2", v)
	}
	if v := counterVal(t, p.hits); v != 1 {
		t.Errorf("hits after hit = %v, want 1", v)
	}
	if v := gaugeVal(t, p.items); v != 1 {
		t.Errorf("items after hit = %v, want 1", v)
	}
	if v := gaugeVal(t, p.bytes); v != wantWeight1 {
		t.Errorf("bytes after hit = %v, want %v", v, wantWeight1)
	}

	// 4. Update
	entry2 := &cache.Entry{
		Status: 200,
		Body:   []byte("updated"),
		Metadata: cache.Metadata{
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		},
	}
	if err := p.Update(ctx, "k1", entry2); err != nil {
		t.Fatalf("Update(k1) unexpected error: %v", err)
	}
	p.cache.CleanUp()
	if v := counterVal(t, p.sets); v != 2 {
		t.Errorf("sets after Update = %v, want 2", v)
	}
	wantWeight2 := float64(len("k1") + entry2.HeapSize() + 8)
	if v := gaugeVal(t, p.items); v != 1 {
		t.Errorf("items after Update = %v, want 1", v)
	}
	if v := gaugeVal(t, p.bytes); v != wantWeight2 {
		t.Errorf("bytes after Update = %v, want %v", v, wantWeight2)
	}

	// Verify histogram sample counts and gathered gauge values
	mfs := gatherMap(t, reg)
	getHist := mfs["test_entry_otter_in_memory_get_seconds"].GetMetric()[0].GetHistogram()
	if getHist.GetSampleCount() != 2 {
		t.Errorf("get_seconds sample count = %d, want 2", getHist.GetSampleCount())
	}
	setHist := mfs["test_entry_otter_in_memory_set_seconds"].GetMetric()[0].GetHistogram()
	if setHist.GetSampleCount() != 2 {
		t.Errorf("set_seconds sample count = %d, want 2", setHist.GetSampleCount())
	}
	if v := mfs["test_entry_otter_in_memory_item_count"].GetMetric()[0].GetGauge().GetValue(); v != 1 {
		t.Errorf("gathered item_count = %v, want 1", v)
	}
	if v := mfs["test_entry_otter_in_memory_bytes_used"].GetMetric()[0].GetGauge().GetValue(); v != wantWeight2 {
		t.Errorf("gathered bytes_used = %v, want %v", v, wantWeight2)
	}
}

func TestProvider_Metrics_TimingObservation(t *testing.T) {
	p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	reg := prometheus.NewRegistry()
	if err := p.ProvisionMetrics("timing", reg); err != nil {
		t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	origNow := now
	now = func() time.Time {
		calls++
		// Each call advances by 5ms
		return base.Add(time.Duration(calls) * 5 * time.Millisecond)
	}
	defer func() { now = origNow }()

	_, _ = p.Get(context.Background(), "miss")

	mfs := gatherMap(t, reg)
	getHist := mfs["timing_entry_otter_in_memory_get_seconds"].GetMetric()[0].GetHistogram()
	if getHist.GetSampleCount() != 1 {
		t.Fatalf("get_seconds sample count = %d, want 1", getHist.GetSampleCount())
	}
	if getHist.GetSampleSum() < 0.004 || getHist.GetSampleSum() > 0.006 {
		t.Errorf("get_seconds sample sum = %v, want ~0.005s", getHist.GetSampleSum())
	}
}

func TestProvider_Metrics_WithoutProvisioning(t *testing.T) {
	p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
	if err != nil {
		t.Fatalf("NewProvider() unexpected error: %v", err)
	}

	ctx := context.Background()
	entry := &cache.Entry{
		Status: 200,
		Body:   []byte("no-metrics"),
		Metadata: cache.Metadata{
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		},
	}

	// None of these should panic when ProvisionMetrics has not been called
	if err := p.Set(ctx, "k", entry); err != nil {
		t.Fatalf("Set() unexpected error: %v", err)
	}
	if _, err := p.Get(ctx, "k"); err != nil {
		t.Fatalf("Get() unexpected error: %v", err)
	}
	if err := p.Update(ctx, "k", entry); err != nil {
		t.Fatalf("Update() unexpected error: %v", err)
	}
}

func TestProvider_Metrics_Gauges(t *testing.T) {
	t.Run("entry", func(t *testing.T) {
		p, err := NewProvider[*cache.Entry](config.OtterConfig{MemoryLimit: 10_000_000})
		if err != nil {
			t.Fatalf("NewProvider() unexpected error: %v", err)
		}

		reg := prometheus.NewRegistry()
		if err := p.ProvisionMetrics("gauges", reg); err != nil {
			t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
		}

		assertGauges := func(wantItems, wantBytes float64) {
			t.Helper()
			p.cache.CleanUp()
			mfs := gatherMap(t, reg)
			gotItems := mfs["gauges_entry_otter_in_memory_item_count"].GetMetric()[0].GetGauge().GetValue()
			if gotItems != wantItems {
				t.Errorf("item_count = %v, want %v", gotItems, wantItems)
			}
			gotBytes := mfs["gauges_entry_otter_in_memory_bytes_used"].GetMetric()[0].GetGauge().GetValue()
			if gotBytes != wantBytes {
				t.Errorf("bytes_used = %v, want %v", gotBytes, wantBytes)
			}
		}

		assertGauges(0, 0)

		ctx := context.Background()
		e1 := &cache.Entry{
			Status: 200,
			Body:   []byte("one"),
			Metadata: cache.Metadata{
				Expires: time.Now().Add(time.Minute),
				Evict:   time.Now().Add(2 * time.Minute),
			},
		}
		if err := p.Set(ctx, "k1", e1); err != nil {
			t.Fatalf("Set(k1) unexpected error: %v", err)
		}
		w1 := float64(len("k1") + e1.HeapSize() + 8)
		if w1 <= 0 {
			t.Fatalf("expected positive weight w1, got %v", w1)
		}
		assertGauges(1, w1)

		e2 := &cache.Entry{
			Status: 200,
			Body:   []byte("two"),
			Metadata: cache.Metadata{
				Expires: time.Now().Add(time.Minute),
				Evict:   time.Now().Add(2 * time.Minute),
			},
		}
		if err := p.Set(ctx, "k2", e2); err != nil {
			t.Fatalf("Set(k2) unexpected error: %v", err)
		}
		w2 := float64(len("k2") + e2.HeapSize() + 8)
		assertGauges(2, w1+w2)

		e1Large := &cache.Entry{
			Status: 200,
			Body:   make([]byte, 1024),
			Metadata: cache.Metadata{
				Expires: time.Now().Add(time.Minute),
				Evict:   time.Now().Add(2 * time.Minute),
			},
		}
		if err := p.Update(ctx, "k1", e1Large); err != nil {
			t.Fatalf("Update(k1) unexpected error: %v", err)
		}
		w1Large := float64(len("k1") + e1Large.HeapSize() + 8)
		if w1Large+w2 <= w1+w2 {
			t.Fatalf("expected updated total weight %v to exceed previous %v", w1Large+w2, w1+w2)
		}
		assertGauges(2, w1Large+w2)

		p.cache.Invalidate("k2")
		assertGauges(1, w1Large)
	})

	t.Run("metadata", func(t *testing.T) {
		p, err := NewProvider[*cache.Metadata](config.OtterConfig{MemoryLimit: 10_000_000})
		if err != nil {
			t.Fatalf("NewProvider() unexpected error: %v", err)
		}

		reg := prometheus.NewRegistry()
		if err := p.ProvisionMetrics("gauges", reg); err != nil {
			t.Fatalf("ProvisionMetrics() unexpected error: %v", err)
		}

		mfs := gatherMap(t, reg)
		if got := mfs["gauges_metadata_otter_in_memory_item_count"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
			t.Errorf("initial item_count = %v, want 0", got)
		}
		if got := mfs["gauges_metadata_otter_in_memory_bytes_used"].GetMetric()[0].GetGauge().GetValue(); got != 0 {
			t.Errorf("initial bytes_used = %v, want 0", got)
		}

		meta := &cache.Metadata{
			ETag:    "v1",
			Expires: time.Now().Add(time.Minute),
			Evict:   time.Now().Add(2 * time.Minute),
		}
		if err := p.Set(context.Background(), "mk1", meta); err != nil {
			t.Fatalf("Set(mk1) unexpected error: %v", err)
		}
		p.cache.CleanUp()
		wantWeight := float64(len("mk1") + meta.HeapSize() + 8)
		if wantWeight <= 0 {
			t.Fatalf("expected positive weight, got %v", wantWeight)
		}

		mfs = gatherMap(t, reg)
		if got := mfs["gauges_metadata_otter_in_memory_item_count"].GetMetric()[0].GetGauge().GetValue(); got != 1 {
			t.Errorf("item_count after Set = %v, want 1", got)
		}
		if got := mfs["gauges_metadata_otter_in_memory_bytes_used"].GetMetric()[0].GetGauge().GetValue(); got != wantWeight {
			t.Errorf("bytes_used after Set = %v, want %v", got, wantWeight)
		}
	})
}
