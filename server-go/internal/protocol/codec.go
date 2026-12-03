package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

// ErrTruncated indicates a Sixcube binary payload ended before an expected field completed.
var ErrTruncated = errors.New("truncated Sixcube binary payload")

// Reader decodes sequential little-endian binary values safely without panicking.
type Reader struct {
	data []byte
	pos  int
}

// NewReader wraps data for sequential binary decoding.
func NewReader(data []byte) *Reader {
	return &Reader{data: data}
}

// Remaining returns the number of unread bytes.
func (r *Reader) Remaining() int {
	return len(r.data) - r.pos
}

// RemainingBytes returns the unread slice of data.
func (r *Reader) RemainingBytes() []byte {
	return r.data[r.pos:]
}

// AllZeroBytes reports whether every byte in b is 0.
func AllZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// Offset returns the current byte offset within the buffer.
func (r *Reader) Offset() int {
	return r.pos
}

// ReadU8 reads an unsigned 8-bit integer.
func (r *Reader) ReadU8() (uint8, error) {
	if r.Remaining() < 1 {
		return 0, ErrTruncated
	}
	v := r.data[r.pos]
	r.pos++
	return v, nil
}

// ReadU16 reads a little-endian uint16.
func (r *Reader) ReadU16() (uint16, error) {
	if r.Remaining() < 2 {
		return 0, ErrTruncated
	}
	v := binary.LittleEndian.Uint16(r.data[r.pos : r.pos+2])
	r.pos += 2
	return v, nil
}

// ReadI16 reads a little-endian int16.
func (r *Reader) ReadI16() (int16, error) {
	v, err := r.ReadU16()
	return int16(v), err
}

// ReadU32 reads a little-endian uint32.
func (r *Reader) ReadU32() (uint32, error) {
	if r.Remaining() < 4 {
		return 0, ErrTruncated
	}
	v := binary.LittleEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

// ReadI32 reads a little-endian int32.
func (r *Reader) ReadI32() (int32, error) {
	v, err := r.ReadU32()
	return int32(v), err
}

// ReadU64 reads a little-endian uint64.
func (r *Reader) ReadU64() (uint64, error) {
	if r.Remaining() < 8 {
		return 0, ErrTruncated
	}
	v := binary.LittleEndian.Uint64(r.data[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

// ReadBytes returns a copy of the next n bytes.
func (r *Reader) ReadBytes(n int) ([]byte, error) {
	if n < 0 || r.Remaining() < n {
		return nil, ErrTruncated
	}
	out := make([]byte, n)
	copy(out, r.data[r.pos:r.pos+n])
	r.pos += n
	return out, nil
}

// ReadPString reads a uint16-length-prefixed UTF-8 string.
func (r *Reader) ReadPString() (string, error) {
	size, err := r.ReadU16()
	if err != nil {
		return "", err
	}
	if r.Remaining() < int(size) {
		return "", ErrTruncated
	}
	raw := r.data[r.pos : r.pos+int(size)]
	r.pos += int(size)
	if !utf8.Valid(raw) {
		return "", errors.New("invalid UTF-8 string in Sixcube payload")
	}
	return string(raw), nil
}

// ReadString reads a uint16-length-prefixed string with byte length validated against limit.
func (r *Reader) ReadString(limit int, allowEmpty bool) (string, error) {
	size, err := r.ReadU16()
	if err != nil {
		return "", err
	}
	if int(size) > limit || (!allowEmpty && size == 0) || r.Remaining() < int(size) {
		return "", fmt.Errorf("invalid string size %d (limit=%d)", size, limit)
	}
	raw := r.data[r.pos : r.pos+int(size)]
	r.pos += int(size)
	if !utf8.Valid(raw) {
		return "", errors.New("invalid UTF-8 string in Sixcube payload")
	}
	return string(raw), nil
}

// Writer encodes sequential little-endian binary values.
type Writer struct {
	buf []byte
}

// NewWriter creates a binary Writer with initial capacity capHint.
func NewWriter(capHint int) *Writer {
	return &Writer{buf: make([]byte, 0, capHint)}
}

// Bytes returns the encoded payload slice.
func (w *Writer) Bytes() []byte {
	return w.buf
}

// WriteU8 appends an unsigned 8-bit integer.
func (w *Writer) WriteU8(v uint8) {
	w.buf = append(w.buf, v)
}

// WriteU16 appends a little-endian uint16.
func (w *Writer) WriteU16(v uint16) {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

// WriteI16 appends a little-endian int16.
func (w *Writer) WriteI16(v int16) {
	w.WriteU16(uint16(v))
}

// WriteU32 appends a little-endian uint32.
func (w *Writer) WriteU32(v uint32) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

// WriteI32 appends a little-endian int32.
func (w *Writer) WriteI32(v int32) {
	w.WriteU32(uint32(v))
}

// WriteU64 appends a little-endian uint64.
func (w *Writer) WriteU64(v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	w.buf = append(w.buf, b[:]...)
}

// WriteBytes appends raw bytes directly.
func (w *Writer) WriteBytes(b []byte) {
	w.buf = append(w.buf, b...)
}

// WritePString appends a uint16 length prefix followed by the UTF-8 bytes of s.
func (w *Writer) WritePString(s string) {
	w.WriteU16(uint16(len(s)))
	w.buf = append(w.buf, s...)
}
