package cache

import (
	"encoding/binary"
	"io"
	"net/http"
	"sync/atomic"
	"unsafe"

	"github.com/dotvezz/mak-cache/responses"
)

const entryBaseHeapSize = int(unsafe.Sizeof(Entry{}))

type Entry struct {
	Metadata
	Status  int
	Body    []byte
	Headers [][2]string

	io.ReadCloser

	heapSize atomic.Int64
}

func (e *Entry) Close() error {
	if e.ReadCloser == nil {
		return nil
	}

	return e.ReadCloser.Close()
}

func (e *Entry) SetReader(rsc io.ReadCloser) {
	e.ReadCloser = rsc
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

func (e *Entry) HeapSize() (size int) {
	if size = int(e.heapSize.Load()); size >= entryBaseHeapSize {
		return size
	}

	e.RefreshHeapSize()

	return int(e.heapSize.Load())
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

func (e *Entry) MarshalTo(buf Writer) (err error) {
	err = binary.Write(buf, binary.BigEndian, entrySignature)
	if err != nil {
		return err
	}
	err = buf.WriteByte(v1)
	if err != nil {
		return err
	}

	err = e.Metadata.MarshalTo(buf)
	if err != nil {
		return err
	}

	err = encodeHeaders(buf, e.Headers)
	if err != nil {
		return err
	}

	err = binary.Write(buf, binary.BigEndian, uint16(e.Status))
	if err != nil {
		return err
	}
	err = binary.Write(buf, binary.BigEndian, uint64(len(e.Body)))
	if err != nil {
		return err
	}
	_, err = buf.Write(e.Body)
	return err
}

func (e *Entry) Unmarshal(r Reader) (err error) {
	if err = checkSignature(r, entrySignature); err != nil {
		return err
	}

	if err = checkVersion(r, v1); err != nil {
		return err
	}

	err = e.Metadata.Unmarshal(r)
	if err != nil {
		return err
	}

	e.Headers, err = decodeHeaders(r)
	if err != nil {
		return err
	}

	{
		var status uint16
		err = binary.Read(r, binary.BigEndian, &status)
		if err != nil {
			return err
		}
		e.Status = int(status)
	}

	{
		var lenBody uint64
		err = binary.Read(r, binary.BigEndian, &lenBody)
		if err != nil {
			return err
		}

		e.Body = make([]byte, lenBody)
		_, err = io.ReadFull(r, e.Body)
		if err != nil {
			return err
		}
	}

	return err
}

func (e *Entry) UnmarshalWithoutBody(r Reader) (err error) {
	if err = checkSignature(r, entrySignature); err != nil {
		return err
	}

	if err = checkVersion(r, v1); err != nil {
		return err
	}

	err = e.Metadata.Unmarshal(r)
	if err != nil {
		return err
	}

	e.Headers, err = decodeHeaders(r)
	if err != nil {
		return err
	}

	{
		var status uint16
		err = binary.Read(r, binary.BigEndian, &status)
		if err != nil {
			return err
		}
		e.Status = int(status)
	}

	{
		var lenBody uint64
		err = binary.Read(r, binary.BigEndian, &lenBody)
		if err != nil {
			return err
		}
	}

	return err
}
