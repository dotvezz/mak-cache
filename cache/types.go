package cache

import (
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/dotvezz/mak-cache/responses"
)

const (
	entryBaseHeapSize  = int(unsafe.Sizeof(Entry{}))
	metaBaseHeapSize   = int(unsafe.Sizeof(Metadata{}))
	stringBaseHeapSize = int(unsafe.Sizeof(""))
)

type Entry struct {
	Metadata
	Status  int
	Body    []byte
	Headers [][2]string
}

func (e *Entry) RefreshHeapSize() {
	e.Metadata.RefreshHeapSize()

	total := entryBaseHeapSize + (e.Metadata.HeapSize() - metaBaseHeapSize)
	total += sizeClass(cap(e.Body))

	if e.Headers != nil {
		total += cap(e.Headers) * int(unsafe.Sizeof([2]string{}))

		for i := range e.Headers {
			total += sizeClass(len(e.Headers[i][0]))
			total += sizeClass(len(e.Headers[i][1]))
		}
	}

	e.heapSize.Store(int64(total))
}

func (e *Entry) HeapSize() int {
	if size := e.heapSize.Load(); size > 0 {
		return int(size)
	}

	total := entryBaseHeapSize + (e.Metadata.HeapSize() - metaBaseHeapSize)
	total += sizeClass(cap(e.Body))

	if e.Headers != nil {
		total += cap(e.Headers) * int(unsafe.Sizeof([2]string{}))

		for i := range e.Headers {
			total += sizeClass(len(e.Headers[i][0]))
			total += sizeClass(len(e.Headers[i][1]))
		}
	}

	return total
}

func (e *Entry) GetHeader(k string) (v []string) {
	k = http.CanonicalHeaderKey(k)
	for _, h := range e.Headers {
		if h[0] == k {
			v = append(v, h[1])
		}
	}

	return v
}

func (e *Entry) FromResponse(rec *responses.Recorder) {
	e.Status = rec.Status()
	e.Body = rec.Buf.Bytes()
	h := rec.Header()
	e.Headers = [][2]string{}
	for k := range h {
		for i := range h[k] {
			e.Headers = append(e.Headers, [2]string{k, h[k][i]})
		}
	}
}

func (e *Entry) Write(w http.ResponseWriter) {
	for _, kv := range e.Headers {
		w.Header().Add(kv[0], kv[1])
	}
	w.WriteHeader(e.Status)
	_, _ = w.Write(e.Body)
}

// Metadata is metadata associated with a cache key
type Metadata struct {
	heapSize          atomic.Int64
	ETag              string
	Vary              []string
	CacheControl      []string
	Date              time.Time
	Expires           time.Time
	Evict             time.Time
	Variants          []string
	NeedsRevalidation bool

	sync.Mutex
}

func (m *Metadata) EvictAt() time.Time {
	return m.Evict
}

func (m *Metadata) RefreshHeapSize() {
	total := metaBaseHeapSize

	total += sizeClass(len(m.ETag))
	total += stringsHeapSize(m.Vary)
	total += stringsHeapSize(m.CacheControl)
	total += stringsHeapSize(m.Variants)

	m.heapSize.Store(int64(total))
}

func (m *Metadata) HeapSize() int {
	return int(m.heapSize.Load())
}

func stringsHeapSize(s []string) int {
	if s == nil {
		return 0
	}

	total := cap(s) * stringBaseHeapSize

	for i := range s {
		total += sizeClass(len(s[i]))
	}

	return total
}
