package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"
)

var (
	basicEntry = Entry{
		Metadata: Metadata{
			ETag:         `"12345"`,
			Vary:         []string{"Accept-Encoding", "User-Agent"},
			CacheControl: []string{"max-age=3600", "public"},
			Expires:      time.Unix(1700000000, 0),
		},
		Status: 200,
		Body:   []byte("Hello, world!"),
		Headers: [][2]string{
			{"Content-Type", "text/plain"},
			{"X-Whatever", "Thing1"},
		},
	}

	bigEntry = Entry{
		Metadata: Metadata{
			ETag:         `"big-etag-67890"`,
			Vary:         []string{"Accept-Encoding"},
			CacheControl: []string{"max-age=600"},
			Expires:      time.Unix(1700003600, 0),
		},
		Status: 200,
		Body:   bigJSON,
		Headers: [][2]string{
			{"Content-Type", "application/json"},
			{"Cache-Control", "max-age=600"},
			{"X-Cache", "HIT"},
			{"Content-Length", strconv.Itoa(len(bigJSON))},
		},
	}

	basicGroupMetadata = GroupData{
		Name:     "tenant:42:products",
		Revision: 7,
	}
)

func assertMetadataFieldsEqual(t *testing.T, got, want *Metadata) {
	t.Helper()

	if got.ETag != want.ETag {
		t.Errorf("ETag mismatch: got %q, want %q", got.ETag, want.ETag)
	}
	if !slices.Equal(got.Vary, want.Vary) {
		t.Errorf("Vary mismatch: got %v, want %v", got.Vary, want.Vary)
	}
	if !slices.Equal(got.CacheControl, want.CacheControl) {
		t.Errorf("CacheControl mismatch: got %v, want %v", got.CacheControl, want.CacheControl)
	}
	if !got.Expires.Equal(want.Expires) {
		t.Errorf("Expires mismatch: got %v, want %v", got.Expires, want.Expires)
	}
	if !got.Date.Equal(want.Date) {
		t.Errorf("Date mismatch: got %v, want %v", got.Date, want.Date)
	}
	if got.NeedsRevalidation != want.NeedsRevalidation {
		t.Errorf("NeedsRevalidation mismatch: got %v, want %v", got.NeedsRevalidation, want.NeedsRevalidation)
	}
	if !slices.Equal(got.Variants, want.Variants) {
		t.Errorf("Variants mismatch: got %v, want %v", got.Variants, want.Variants)
	}
	if !slices.Equal(got.CacheGroups, want.CacheGroups) {
		t.Errorf("CacheGroups mismatch: got %v, want %v", got.CacheGroups, want.CacheGroups)
	}
}

func TestEntry_MarshalUnmarshal(t *testing.T) {
	type test struct {
		name  string
		entry Entry
	}
	tests := []test{
		{
			name:  "Simple",
			entry: basicEntry,
		},
		{
			name:  "Big",
			entry: bigEntry,
		},
		{
			name: "Empty Body",
			entry: Entry{
				Status:  204,
				Body:    []byte{},
				Headers: [][2]string{},
			},
		},
		{
			name: "Zero",
			entry: Entry{
				Status:  200,
				Body:    []byte("0"),
				Headers: [][2]string{},
			},
		},
		{
			name: "Header with empty string",
			entry: Entry{
				Status: 200,
				Body:   []byte("0"),
				Headers: [][2]string{
					{"X-Whatever", ""},
				},
			},
		},
		{
			name: "Header with multiple values",
			entry: Entry{
				Status: 200,
				Body:   []byte("Hello, World"),
				Headers: [][2]string{
					{"X-Whatever", "Thing"},
					{"X-Whatever", "Thing2"},
				},
			},
		},
		{
			name: "Full Metadata fields",
			entry: Entry{
				Metadata: Metadata{
					ETag:              `"full-entry-etag"`,
					Vary:              []string{"Accept-Encoding", "Accept-Language"},
					CacheControl:      []string{"public", "max-age=120"},
					Date:              time.Unix(1700000000, 0),
					Expires:           time.Unix(1700000120, 0),
					Variants:          []string{"e:v1", "e:v2"},
					NeedsRevalidation: true,
					CacheGroups:       []string{"group:articles", "group:featured"},
				},
				Status: 200,
				Body:   []byte("article payload"),
				Headers: [][2]string{
					{"Content-Type", "text/html"},
					{"Cache-Groups", `"group:articles", "group:featured"`},
				},
			},
		},
	}

	for i := range tests {
		tt := &tests[i]
		buf := bytes.NewBuffer(make([]byte, 0, 1024))
		t.Run(tt.name, func(t *testing.T) {
			buf.Reset()
			err := tt.entry.MarshalTo(buf)
			if err != nil {
				t.Fatal(err)
			}

			var entry = Entry{}
			err = entry.Unmarshal(buf)
			if err != nil {
				t.Fatal(err)
			}

			if entry.Status != tt.entry.Status {
				t.Fatalf("Status mismatch: got %d, want %d", entry.Status, tt.entry.Status)
			}

			if !bytes.Equal(entry.Body, tt.entry.Body) {
				t.Fatal("Body mismatch")
			}

			if !slices.Equal(entry.Headers, tt.entry.Headers) {
				t.Fatalf("Headers mismatch: got %v, want %v", entry.Headers, tt.entry.Headers)
			}

			assertMetadataFieldsEqual(t, &entry.Metadata, &tt.entry.Metadata)
		})
	}

	t.Run("Unmarshal overwrites existing Entry fields", func(t *testing.T) {
		src := &Entry{
			Status:  204,
			Body:    []byte{},
			Headers: [][2]string{},
		}
		buf := bytes.NewBuffer(nil)
		if err := src.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}

		dst := Entry{
			Metadata: Metadata{
				ETag:              `"stale"`,
				Vary:              []string{"Accept"},
				CacheControl:      []string{"no-store"},
				Date:              time.Unix(1600000000, 0),
				Expires:           time.Unix(1600000060, 0),
				Variants:          []string{"old-variant"},
				NeedsRevalidation: true,
				CacheGroups:       []string{"stale-group-1", "stale-group-2"},
			},
			Status:  500,
			Body:    []byte("stale body"),
			Headers: [][2]string{{"X-Stale", "true"}},
		}

		if err := dst.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}
		if dst.Status != src.Status {
			t.Errorf("Status = %d, want %d", dst.Status, src.Status)
		}
		if !bytes.Equal(dst.Body, src.Body) {
			t.Errorf("Body = %q, want %q", dst.Body, src.Body)
		}
		if !slices.Equal(dst.Headers, src.Headers) {
			t.Errorf("Headers = %v, want %v", dst.Headers, src.Headers)
		}
		assertMetadataFieldsEqual(t, &dst.Metadata, &src.Metadata)
	})
}

func TestMetadata_MarshalUnmarshal(t *testing.T) {
	type test struct {
		name     string
		metadata Metadata
	}
	tests := []test{
		{
			name: "Basic Metadata",
			metadata: Metadata{
				ETag:         `"etag-xyz"`,
				Vary:         []string{"Accept-Encoding", "Accept-Language"},
				CacheControl: []string{"public", "max-age=86400"},
				Expires:      time.Unix(1700000000, 0),
			},
		},
		{
			name: "Full Metadata with Date, Variants, NeedsRevalidation, and CacheGroups",
			metadata: Metadata{
				ETag:              `"etag-full"`,
				Vary:              []string{"Accept-Encoding", "Origin"},
				CacheControl:      []string{"public", "max-age=600", "stale-if-error=60"},
				Date:              time.Unix(1700000000, 0),
				Expires:           time.Unix(1700000600, 0),
				Variants:          []string{"variant-gzip", "variant-br"},
				NeedsRevalidation: true,
				CacheGroups:       []string{"tenant:42", "catalog:items", "featured"},
			},
		},
		{
			name: "Metadata with only CacheGroups",
			metadata: Metadata{
				CacheGroups: []string{"single-group"},
			},
		},
		{
			name:     "Empty Metadata",
			metadata: Metadata{},
		},
	}

	for i := range tests {
		tt := &tests[i]
		buf := bytes.NewBuffer(make([]byte, 0, 1024))

		t.Run(tt.name, func(t *testing.T) {
			buf.Reset()
			err := tt.metadata.MarshalTo(buf)
			if err != nil {
				t.Fatal(err)
			}

			var meta Metadata
			err = meta.Unmarshal(buf)
			if err != nil {
				t.Fatal(err)
			}

			assertMetadataFieldsEqual(t, &meta, &tt.metadata)
		})
	}

	t.Run("Unmarshal overwrites existing Metadata fields", func(t *testing.T) {
		src := &Metadata{}
		buf := bytes.NewBuffer(nil)
		if err := src.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}

		dst := Metadata{
			ETag:              `"old-etag"`,
			Vary:              []string{"Accept-Encoding"},
			CacheControl:      []string{"max-age=60"},
			Date:              time.Unix(1700000000, 0),
			Expires:           time.Unix(1700000060, 0),
			Variants:          []string{"v1", "v2"},
			NeedsRevalidation: true,
			CacheGroups:       []string{"old-group-1", "old-group-2"},
		}
		if err := dst.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}
		assertMetadataFieldsEqual(t, &dst, src)
	})
}

func TestGroupMetadata_MarshalUnmarshal(t *testing.T) {
	tests := []struct {
		name string
		gm   GroupData
	}{
		{
			name: "Basic GroupMetadata",
			gm:   basicGroupMetadata,
		},
		{
			name: "Empty GroupMetadata",
			gm:   GroupData{},
		},
		{
			name: "Max Revision and special characters in Key",
			gm: GroupData{
				Name:     "org:99/catalog:items\x00utf8:✓",
				Revision: math.MaxUint16,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf := bytes.NewBuffer(make([]byte, 0, 128))
			if err := tt.gm.MarshalTo(buf); err != nil {
				t.Fatalf("MarshalTo() unexpected error: %v", err)
			}

			var got GroupData
			if err := got.Unmarshal(buf); err != nil {
				t.Fatalf("Unmarshal() unexpected error: %v", err)
			}

			if got.Name != tt.gm.Name {
				t.Errorf("Key = %q, want %q", got.Name, tt.gm.Name)
			}
			if got.Revision != tt.gm.Revision {
				t.Errorf("Revision = %d, want %d", got.Revision, tt.gm.Revision)
			}
		})
	}

	t.Run("Unmarshal overwrites existing GroupMetadata fields", func(t *testing.T) {
		src := GroupData{}
		buf := bytes.NewBuffer(nil)
		if err := src.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}

		dst := GroupData{
			Name:     "stale-group-key",
			Revision: 42,
		}
		if err := dst.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}
		if dst.Name != "" || dst.Revision != 0 {
			t.Errorf("got Key=%q Revision=%d, want empty Key and Revision 0", dst.Name, dst.Revision)
		}
	})
}

func TestUnmarshal_ErrorPaths(t *testing.T) {
	t.Run("Entry invalid signature", func(t *testing.T) {
		r := bytes.NewReader([]byte("bad_signature"))
		var e Entry
		err := e.Unmarshal(r)
		if err == nil {
			t.Error("expected error for invalid signature, got nil")
		}
	})

	t.Run("Entry invalid version", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		buf.Write(entrySignature[:])
		buf.WriteByte(99) // unsupported version 99
		var e Entry
		err := e.Unmarshal(buf)
		if err == nil {
			t.Error("expected error for invalid version, got nil")
		}
	})

	t.Run("Metadata invalid signature", func(t *testing.T) {
		r := bytes.NewReader([]byte("bad_signature"))
		var m Metadata
		err := m.Unmarshal(r)
		if err == nil {
			t.Error("expected error for invalid signature, got nil")
		}
	})

	t.Run("Metadata invalid version", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		buf.Write(metadataSignature[:])
		buf.WriteByte(99) // unsupported version 99
		var m Metadata
		err := m.Unmarshal(buf)
		if err == nil {
			t.Error("expected error for invalid version, got nil")
		}
	})

	t.Run("GroupMetadata invalid signature", func(t *testing.T) {
		r := bytes.NewReader([]byte("bad_signature"))
		var gm GroupData
		if err := gm.Unmarshal(r); err == nil {
			t.Error("expected error for invalid signature, got nil")
		}
	})

	t.Run("GroupMetadata invalid version", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		buf.Write(groupSignature[:])
		buf.WriteByte(99)
		var gm GroupData
		if err := gm.Unmarshal(buf); err == nil {
			t.Error("expected error for invalid version, got nil")
		}
	})

	t.Run("Cross-type signature rejection", func(t *testing.T) {
		entryBuf := bytes.NewBuffer(nil)
		_ = basicEntry.MarshalTo(entryBuf)

		metaBuf := bytes.NewBuffer(nil)
		_ = basicEntry.Metadata.MarshalTo(metaBuf)

		groupBuf := bytes.NewBuffer(nil)
		_ = basicGroupMetadata.MarshalTo(groupBuf)

		var e Entry
		if err := e.Unmarshal(bytes.NewReader(metaBuf.Bytes())); err == nil {
			t.Error("Entry.Unmarshal accepted Metadata payload")
		}
		if err := e.Unmarshal(bytes.NewReader(groupBuf.Bytes())); err == nil {
			t.Error("Entry.Unmarshal accepted GroupMetadata payload")
		}

		var m Metadata
		if err := m.Unmarshal(bytes.NewReader(entryBuf.Bytes())); err == nil {
			t.Error("Metadata.Unmarshal accepted Entry payload")
		}
		if err := m.Unmarshal(bytes.NewReader(groupBuf.Bytes())); err == nil {
			t.Error("Metadata.Unmarshal accepted GroupMetadata payload")
		}

		var gm GroupData
		if err := gm.Unmarshal(bytes.NewReader(entryBuf.Bytes())); err == nil {
			t.Error("GroupMetadata.Unmarshal accepted Entry payload")
		}
		if err := gm.Unmarshal(bytes.NewReader(metaBuf.Bytes())); err == nil {
			t.Error("GroupMetadata.Unmarshal accepted Metadata payload")
		}
	})

	t.Run("Truncated Entry unmarshaling", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		_ = basicEntry.MarshalTo(buf)
		fullBytes := buf.Bytes()

		for i := 0; i < len(fullBytes); i++ {
			var e Entry
			r := bytes.NewReader(fullBytes[:i])
			err := e.Unmarshal(r)
			if err == nil {
				t.Errorf("expected error when unmarshaling truncated entry slice of length %d/%d", i, len(fullBytes))
			}
		}
	})

	t.Run("Truncated Metadata unmarshaling", func(t *testing.T) {
		fullMeta := Metadata{
			ETag:              `"etag-123"`,
			Vary:              []string{"Accept-Encoding"},
			CacheControl:      []string{"public", "max-age=60"},
			Date:              time.Unix(1700000000, 0),
			Expires:           time.Unix(1700000060, 0),
			Variants:          []string{"variant-alpha", "variant-beta"},
			NeedsRevalidation: true,
			CacheGroups:       []string{"group-alpha", "group-beta"},
		}
		buf := bytes.NewBuffer(nil)
		_ = fullMeta.MarshalTo(buf)
		fullBytes := buf.Bytes()

		for i := 0; i < len(fullBytes); i++ {
			var m Metadata
			r := bytes.NewReader(fullBytes[:i])
			err := m.Unmarshal(r)
			if err == nil {
				t.Errorf("expected error when unmarshaling truncated metadata slice of length %d/%d", i, len(fullBytes))
			}
		}
	})

	t.Run("Truncated GroupMetadata unmarshaling", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		_ = basicGroupMetadata.MarshalTo(buf)
		fullBytes := buf.Bytes()

		for i := 0; i < len(fullBytes); i++ {
			var gm GroupData
			r := bytes.NewReader(fullBytes[:i])
			err := gm.Unmarshal(r)
			if err == nil {
				t.Errorf("expected error when unmarshaling truncated GroupMetadata slice of length %d/%d", i, len(fullBytes))
			}
		}
	})

	t.Run("Chunked Reader unmarshaling", func(t *testing.T) {
		t.Run("GroupMetadata", func(t *testing.T) {
			buf := bytes.NewBuffer(nil)
			if err := basicGroupMetadata.MarshalTo(buf); err != nil {
				t.Fatal(err)
			}
			var got GroupData
			if err := got.Unmarshal(&chunkedReader{data: buf.Bytes(), maxChunk: 2}); err != nil {
				t.Fatalf("GroupMetadata.Unmarshal from chunked Reader failed: %v", err)
			}
			if got.Name != basicGroupMetadata.Name || got.Revision != basicGroupMetadata.Revision {
				t.Errorf("GroupMetadata from chunked Reader = %+v, want %+v", got, basicGroupMetadata)
			}
		})

		t.Run("Metadata", func(t *testing.T) {
			src := Metadata{
				ETag:              `"chunked-etag"`,
				Vary:              []string{"Accept-Encoding", "Accept-Language"},
				CacheControl:      []string{"public", "max-age=300"},
				Date:              time.Unix(1700000000, 0),
				Expires:           time.Unix(1700000300, 0),
				Variants:          []string{"variant-1"},
				NeedsRevalidation: true,
				CacheGroups:       []string{"group:users", "group:roles"},
			}
			buf := bytes.NewBuffer(nil)
			if err := src.MarshalTo(buf); err != nil {
				t.Fatal(err)
			}
			var got Metadata
			if err := got.Unmarshal(&chunkedReader{data: buf.Bytes(), maxChunk: 2}); err != nil {
				t.Fatalf("Metadata.Unmarshal from chunked Reader failed: %v", err)
			}
			assertMetadataFieldsEqual(t, &got, &src)
		})

		t.Run("Entry", func(t *testing.T) {
			buf := bytes.NewBuffer(nil)
			if err := basicEntry.MarshalTo(buf); err != nil {
				t.Fatal(err)
			}
			var got Entry
			if err := got.Unmarshal(&chunkedReader{data: buf.Bytes(), maxChunk: 2}); err != nil {
				t.Fatalf("Entry.Unmarshal from chunked Reader failed: %v", err)
			}
			if got.Status != basicEntry.Status || !bytes.Equal(got.Body, basicEntry.Body) || !slices.Equal(got.Headers, basicEntry.Headers) {
				t.Errorf("Entry from chunked Reader mismatched")
			}
		})
	})
}

type chunkedReader struct {
	data     []byte
	pos      int
	maxChunk int
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.pos >= len(c.data) {
		return 0, io.EOF
	}
	n := len(p)
	if n > c.maxChunk {
		n = c.maxChunk
	}
	if rem := len(c.data) - c.pos; n > rem {
		n = rem
	}
	copy(p, c.data[c.pos:c.pos+n])
	c.pos += n
	return n, nil
}

func (c *chunkedReader) ReadByte() (byte, error) {
	if c.pos >= len(c.data) {
		return 0, io.EOF
	}
	b := c.data[c.pos]
	c.pos++
	return b, nil
}

var errSimulatedWrite = errors.New("simulated write failure")

type limitedFailWriter struct {
	remaining int
}

func (w *limitedFailWriter) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		n := w.remaining
		w.remaining = 0
		return n, errSimulatedWrite
	}
	w.remaining -= len(p)
	return len(p), nil
}

func (w *limitedFailWriter) WriteString(s string) (int, error) {
	if len(s) > w.remaining {
		n := w.remaining
		w.remaining = 0
		return n, errSimulatedWrite
	}
	w.remaining -= len(s)
	return len(s), nil
}

func (w *limitedFailWriter) WriteByte(b byte) error {
	if w.remaining <= 0 {
		return errSimulatedWrite
	}
	w.remaining--
	return nil
}

func TestMarshalTo_ErrorPaths(t *testing.T) {
	t.Run("GroupMetadata", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		if err := basicGroupMetadata.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}
		total := buf.Len()

		for limit := 0; limit < total; limit++ {
			err := basicGroupMetadata.MarshalTo(&limitedFailWriter{remaining: limit})
			if !errors.Is(err, errSimulatedWrite) {
				t.Errorf("MarshalTo with limit %d/%d returned %v, want %v", limit, total, err, errSimulatedWrite)
			}
		}
	})

	t.Run("Metadata", func(t *testing.T) {
		meta := &Metadata{
			ETag:              `"etag"`,
			Vary:              []string{"Accept-Encoding"},
			CacheControl:      []string{"max-age=60"},
			Date:              time.Unix(1700000000, 0),
			Expires:           time.Unix(1700000060, 0),
			Variants:          []string{"v1"},
			NeedsRevalidation: true,
			CacheGroups:       []string{"group-1", "group-2"},
		}
		buf := bytes.NewBuffer(nil)
		if err := meta.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}
		total := buf.Len()

		for limit := 0; limit < total; limit++ {
			err := meta.MarshalTo(&limitedFailWriter{remaining: limit})
			if !errors.Is(err, errSimulatedWrite) {
				t.Errorf("MarshalTo with limit %d/%d returned %v, want %v", limit, total, err, errSimulatedWrite)
			}
		}
	})

	t.Run("Entry", func(t *testing.T) {
		buf := bytes.NewBuffer(nil)
		if err := basicEntry.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}
		total := buf.Len()

		for limit := 0; limit < total; limit++ {
			err := basicEntry.MarshalTo(&limitedFailWriter{remaining: limit})
			if !errors.Is(err, errSimulatedWrite) {
				t.Errorf("MarshalTo with limit %d/%d returned %v, want %v", limit, total, err, errSimulatedWrite)
			}
		}
	})
}

func Benchmark_SmallEntry_Marshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 1024))
	for b.Loop() {
		buf.Reset()
		err := basicEntry.MarshalTo(buf)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_SmallEntry_Unmarshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 1024))

	err := basicEntry.MarshalTo(buf)
	if err != nil {
		b.Fatal(err)
	}
	bs := buf.Bytes()

	for b.Loop() {
		buf.Reset()
		rsp := Entry{}
		r := bytes.NewReader(bs)
		err = rsp.Unmarshal(r)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_SmallEntry_JSON_Marshal(b *testing.B) {
	for b.Loop() {
		_, err := json.Marshal(basicEntry)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_LargeEntry_Marshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 1024))

	for b.Loop() {
		buf.Reset()
		err := bigEntry.MarshalTo(buf)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_LargeEntry_Unmarshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 1024))

	err := bigEntry.MarshalTo(buf)
	if err != nil {
		b.Fatal(err)
	}
	bs := buf.Bytes()

	for b.Loop() {
		buf.Reset()
		rsp := Entry{}
		r := bytes.NewReader(bs)
		err = rsp.Unmarshal(r)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_Metadata_Marshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 256))
	for b.Loop() {
		buf.Reset()
		if err := basicEntry.Metadata.MarshalTo(buf); err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_Metadata_Unmarshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 256))
	if err := basicEntry.Metadata.MarshalTo(buf); err != nil {
		b.Fatal(err)
	}
	bs := buf.Bytes()

	for b.Loop() {
		var m Metadata
		if err := m.Unmarshal(bytes.NewReader(bs)); err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_GroupMetadata_Marshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 128))
	for b.Loop() {
		buf.Reset()
		if err := basicGroupMetadata.MarshalTo(buf); err != nil {
			b.Fatal(err)
		}
	}
}

func Benchmark_GroupMetadata_Unmarshal(b *testing.B) {
	buf := bytes.NewBuffer(make([]byte, 0, 128))
	if err := basicGroupMetadata.MarshalTo(buf); err != nil {
		b.Fatal(err)
	}
	bs := buf.Bytes()

	for b.Loop() {
		var gm GroupData
		if err := gm.Unmarshal(bytes.NewReader(bs)); err != nil {
			b.Fatal(err)
		}
	}
}

func FuzzEntry_All(f *testing.F) {
	f.Add(bigJSON, "Test-Header", "Test Header Value", uint16(200), 1)
	buf := bytes.NewBuffer(make([]byte, 0, 1024))

	f.Fuzz(func(t *testing.T, body []byte, headerName, headerVal string, status uint16, headerCount int) {
		buf.Reset()
		if headerCount < 0 || headerCount > 100 {
			return
		}
		r := Entry{
			Body:    body,
			Status:  int(status),
			Headers: make([][2]string, 0, headerCount),
		}

		for range headerCount {
			r.Headers = append(r.Headers, [2]string{headerName, headerVal})
		}

		err := r.MarshalTo(buf)
		if err != nil {
			t.Fatal(err)
		}

		var entry = Entry{}
		err = entry.Unmarshal(buf)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Status != r.Status {
			t.Fatal("Status mismatch")
		}

		if !bytes.Equal(entry.Body, r.Body) {
			t.Fatal("Body mismatch")
		}

		if !slices.Equal(entry.Headers, r.Headers) {
			t.Fatalf("Headers mismatch")
		}
	})
}

func FuzzEntry_Body(f *testing.F) {
	f.Add([]byte("Test Body"))
	buf := bytes.NewBuffer(make([]byte, 0, 1024))
	f.Fuzz(func(t *testing.T, body []byte) {
		buf.Reset()
		r := basicEntry
		r.Body = body
		err := r.MarshalTo(buf)
		if err != nil {
			t.Fatal(err)
		}

		var entry = Entry{}
		err = entry.Unmarshal(buf)
		if err != nil {
			t.Fatal(err)
		}
		if entry.Status != r.Status {
			t.Fatal("Status mismatch")
		}

		if !bytes.Equal(entry.Body, r.Body) {
			t.Fatal("Body mismatch")
		}

		if !slices.Equal(entry.Headers, r.Headers) {
			t.Fatalf("Headers mismatch")
		}
	})
}

func FuzzEntry_HeaderName(f *testing.F) {
	f.Add("Test-Header")
	buf := bytes.NewBuffer(make([]byte, 0, 1024))
	f.Fuzz(func(t *testing.T, headerName string) {
		buf.Reset()
		r := basicEntry
		r.Headers = make([][2]string, 1)
		r.Headers[0] = [2]string{headerName, "test"}

		err := r.MarshalTo(buf)
		if err != nil {
			t.Fatal(err)
		}

		var entry = Entry{}
		err = entry.Unmarshal(buf)
		if err != nil {
			t.Fatal(err)
		}

		if entry.Status != r.Status {
			t.Fatal("Status mismatch")
		}

		if !bytes.Equal(entry.Body, r.Body) {
			t.Fatal("Body mismatch")
		}

		if !slices.Equal(entry.Headers, r.Headers) {
			t.Fatalf("Headers mismatch")
		}
	})
}

func FuzzEntry_HeaderVal(f *testing.F) {
	buf := bytes.NewBuffer(make([]byte, 0, 1024))
	f.Add("Test Header Value")
	f.Fuzz(func(t *testing.T, val string) {
		buf.Reset()

		r := basicEntry
		r.Headers = make([][2]string, 1)
		r.Headers[0] = [2]string{"X-Test", val}

		err := r.MarshalTo(buf)
		if err != nil {
			t.Fatal(err)
		}

		var entry = Entry{}
		err = entry.Unmarshal(buf)
		if err != nil {
			t.Fatal(err)
		}

		if entry.Status != r.Status {
			t.Fatal("Status mismatch")
		}

		if !bytes.Equal(entry.Body, r.Body) {
			t.Fatal("Body mismatch")
		}

		if !slices.Equal(entry.Headers, r.Headers) {
			t.Fatalf("Headers mismatch")
		}
	})
}

func FuzzMetadata(f *testing.F) {
	f.Add(`"etag-1"`, "Accept-Encoding", "max-age=60", "variant-1", "group:users", int64(1700000000000), int64(1700000060000), true)
	f.Add("", "", "", "", "", int64(0), int64(0), false)

	buf := bytes.NewBuffer(make([]byte, 0, 512))
	f.Fuzz(func(t *testing.T, etag, vary, cc, variant, cacheGroup string, dateMs, expiresMs int64, needsReval bool) {
		if len(etag) > math.MaxUint16 || len(vary) > math.MaxUint16 || len(cc) > math.MaxUint16 || len(variant) > math.MaxUint16 || len(cacheGroup) > math.MaxUint16 {
			return
		}
		buf.Reset()

		src := Metadata{
			ETag:              etag,
			Vary:              []string{vary},
			CacheControl:      []string{cc},
			Date:              time.UnixMilli(dateMs),
			Expires:           time.UnixMilli(expiresMs),
			Variants:          []string{variant},
			NeedsRevalidation: needsReval,
			CacheGroups:       []string{cacheGroup},
		}
		if err := src.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}

		var got Metadata
		if err := got.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}

		assertMetadataFieldsEqual(t, &got, &src)
	})
}

func FuzzGroupMetadata(f *testing.F) {
	f.Add("tenant:42:products", uint16(1))
	f.Add("", uint16(0))
	f.Add("org/group\x00key", uint16(math.MaxUint16))

	buf := bytes.NewBuffer(make([]byte, 0, 256))
	f.Fuzz(func(t *testing.T, key string, revision uint16) {
		if len(key) > math.MaxUint16 {
			return
		}
		buf.Reset()

		src := GroupData{
			Name:     key,
			Revision: revision,
		}
		if err := src.MarshalTo(buf); err != nil {
			t.Fatal(err)
		}

		var got GroupData
		if err := got.Unmarshal(buf); err != nil {
			t.Fatal(err)
		}

		if got.Name != src.Name {
			t.Fatalf("Key mismatch: got %q, want %q", got.Name, src.Name)
		}
		if got.Revision != src.Revision {
			t.Fatalf("Revision mismatch: got %d, want %d", got.Revision, src.Revision)
		}
	})
}
