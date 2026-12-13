package cache

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const metaBaseHeapSize = int(unsafe.Sizeof(Metadata{}))
const stringBaseHeapSize = int(unsafe.Sizeof(""))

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
	CacheGroups       []string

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
	total += stringsHeapSize(m.CacheGroups)

	m.heapSize.Store(int64(total))
}

func (m *Metadata) HeapSize() int {
	if size := int(m.heapSize.Load()); size >= metaBaseHeapSize {
		return size
	}

	m.RefreshHeapSize()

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

func (m *Metadata) MarshalTo(buf Writer) (err error) {
	err = binary.Write(buf, binary.BigEndian, metadataSignature)
	if err != nil {
		return err
	}
	err = buf.WriteByte(v1)
	if err != nil {
		return err
	}

	err = encodeString(buf, m.ETag)
	if err != nil {
		return err
	}
	err = encodeStringSlice(buf, m.Vary)
	if err != nil {
		return err
	}
	err = encodeStringSlice(buf, m.CacheControl)
	if err != nil {
		return err
	}

	err = binary.Write(buf, binary.BigEndian, m.Expires.UnixMilli())
	if err != nil {
		return err
	}
	err = binary.Write(buf, binary.BigEndian, m.Date.UnixMilli())
	if err != nil {
		return err
	}
	err = encodeBool(buf, m.NeedsRevalidation)
	if err != nil {
		return err
	}
	err = encodeStringSlice(buf, m.Variants)
	if err != nil {
		return err
	}
	err = encodeStringSlice(buf, m.CacheGroups)
	if err != nil {
		return err
	}

	return err
}

func (m *Metadata) Unmarshal(r Reader) (err error) {
	if err = checkSignature(r, metadataSignature); err != nil {
		return err
	}

	if err = checkVersion(r, v1); err != nil {
		return err
	}

	m.ETag, err = decodeString(r)
	if err != nil {
		return err
	}
	m.Vary, err = decodeStringSlice(r)
	if err != nil {
		return err
	}
	m.CacheControl, err = decodeStringSlice(r)
	if err != nil {
		return err
	}
	m.Expires, err = decodeTime(r)
	if err != nil {
		return err
	}
	m.Date, err = decodeTime(r)
	if err != nil {
		return err
	}
	m.NeedsRevalidation, err = decodeBool(r)
	if err != nil {
		return err
	}
	m.Variants, err = decodeStringSlice(r)
	if err != nil {
		return err
	}
	m.CacheGroups, err = decodeStringSlice(r)
	if err != nil {
		return err
	}

	return err
}
