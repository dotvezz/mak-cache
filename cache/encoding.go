package cache

import (
	"encoding/binary"
	"fmt"
	"io"
	"time"
	"unsafe"
)

var (
	entrySignature    = [4]byte{'e', 'n', 't', 'r'}
	metadataSignature = [4]byte{'m', 'e', 't', 'a'}
	groupSignature    = [4]byte{'g', 'r', 'u', 'p'}
)

var ErrVersionMismatch = fmt.Errorf("version mismatch")

const (
	v1 uint8 = 1
	v2 uint8 = 2
	v3 uint8 = 3
)

type Writer interface {
	io.Writer
	io.StringWriter
	io.ByteWriter
}

type Reader interface {
	io.Reader
	io.ByteReader
}

func checkSignature(r Reader, signature [4]byte) error {
	b4 := [4]byte{}
	err := binary.Read(r, binary.BigEndian, &b4)
	if err != nil {
		return fmt.Errorf("error reading signature byte: %w", err)
	}
	if b4 != signature {
		return fmt.Errorf("invalid signature byte: %v", b4)
	}

	return nil
}

func checkVersion(r Reader, v byte) (err error) {
	var b byte
	b, err = r.ReadByte()
	if err != nil {
		return err
	}
	if b != v {
		return ErrVersionMismatch
	}
	return nil
}

func encodeHeaders(buf Writer, headers [][2]string) (err error) {
	err = binary.Write(buf, binary.BigEndian, uint16(len(headers)))
	if err != nil {
		return err
	}

	for i := range headers {
		err = encodeString(buf, headers[i][0])
		if err != nil {
			return err
		}
		err = encodeString(buf, headers[i][1])
		if err != nil {
			return err
		}
	}
	return err
}

func encodeString(buf Writer, s string) (err error) {
	err = binary.Write(buf, binary.BigEndian, uint16(len(s)))
	if err != nil {
		return err
	}
	_, err = buf.WriteString(s)
	return err
}

func encodeStringSlice(buf Writer, ss []string) (err error) {
	err = binary.Write(buf, binary.BigEndian, uint16(len(ss)))
	if err != nil {
		return err
	}
	for i := range ss {
		err = encodeString(buf, ss[i])
		if err != nil {
			return err
		}
	}
	return err
}

func encodeBool(buf Writer, b bool) (err error) {
	var i uint8
	if b {
		i = 1
	}
	err = binary.Write(buf, binary.BigEndian, i)
	return err
}

func decodeHeaders(r Reader) (h [][2]string, err error) {
	var l uint16
	err = binary.Read(r, binary.BigEndian, &l)
	if err != nil {
		return h, err
	}
	h = make([][2]string, l)
	for i := range h {
		h[i][0], err = decodeString(r)
		if err != nil {
			return h, err
		}
		h[i][1], err = decodeString(r)
		if err != nil {
			return h, err
		}
	}
	return h, err
}

func decodeStringSlice(r Reader) (s []string, err error) {
	var l uint16
	err = binary.Read(r, binary.BigEndian, &l)
	if err != nil {
		return s, err
	}
	s = make([]string, l)
	for i := range l {
		s[i], err = decodeString(r)
		if err != nil {
			return s, err
		}
	}

	return s, err
}

func decodeString(r Reader) (_ string, err error) {
	var l uint16
	err = binary.Read(r, binary.BigEndian, &l)
	if err != nil {
		return "", err
	}
	v := make([]byte, l)
	_, err = io.ReadFull(r, v)
	return unsafe.String(unsafe.SliceData(v), len(v)), err
}

func decodeTime(r Reader) (_ time.Time, err error) {
	var i int64
	err = binary.Read(r, binary.BigEndian, &i)
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(i), nil
}

func decodeBool(r Reader) (_ bool, err error) {
	var i uint8
	err = binary.Read(r, binary.BigEndian, &i)
	if err != nil {
		return false, err
	}
	return i > 0, nil
}
