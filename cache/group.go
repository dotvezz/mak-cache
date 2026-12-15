package cache

import (
	"encoding/binary"
	"sync/atomic"
	"time"
	"unsafe"
)

const groupBaseSize = int(unsafe.Sizeof(GroupData{}))

var endOfTime = time.Unix(1<<63-62135596801, 999999999)

type GroupData struct {
	heapSize atomic.Int64
	Name     string
	Origin   string
	Revision uint16
	Evict    time.Time
}

func (g *GroupData) RefreshHeapSize() {
	total := groupBaseSize
	total += sizeClass(len(g.Name))

	g.heapSize.Store(int64(total))
}

func (g *GroupData) HeapSize() (size int) {
	if size = int(g.heapSize.Load()); size > 0 {
		return size
	}

	g.RefreshHeapSize()

	return int(g.heapSize.Load())
}

func (g *GroupData) MarshalTo(buf Writer) (err error) {
	err = binary.Write(buf, binary.BigEndian, groupSignature)
	if err != nil {
		return err
	}
	err = buf.WriteByte(v1)
	if err != nil {
		return err
	}
	err = encodeString(buf, g.Name)
	if err != nil {
		return err
	}
	err = binary.Write(buf, binary.BigEndian, g.Revision)
	if err != nil {
		return err
	}
	return nil
}

func (g *GroupData) Unmarshal(r Reader) (err error) {
	if err = checkSignature(r, groupSignature); err != nil {
		return err
	}

	if err = checkVersion(r, v1); err != nil {
		return err
	}

	g.Name, err = decodeString(r)
	if err != nil {
		return err
	}
	return binary.Read(r, binary.BigEndian, &g.Revision)
}

func (g *GroupData) EvictAt() time.Time {
	if g.Evict.IsZero() {
		return endOfTime
	}
	return g.Evict
}
