package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
)

const (
	// HeaderSize is the 8-byte Sixcube frame header: <H len, <H msgID, <I reserved.
	HeaderSize = 8
	// MaxFrameSize is the maximum single Sixcube frame size representable in uint16.
	MaxFrameSize = 65535
	// MaxStreamBuffer is the defensive upper bound for buffered partial frames (1 MiB).
	MaxStreamBuffer = 1024 * 1024
)

var (
	// ErrInvalidFrameLen indicates a Sixcube frame header length < 8.
	ErrInvalidFrameLen = errors.New("invalid Sixcube frame length")
	// ErrFrameTooLarge indicates a payload exceeds the 65535-byte Sixcube frame limit.
	ErrFrameTooLarge = errors.New("sixcube frame exceeds max size")
	// ErrStreamOverflow indicates unframed buffered bytes exceeded MaxStreamBuffer.
	ErrStreamOverflow = errors.New("sixcube stream buffer overflow")
)

// HandshakeBytes is the 2-byte Flash CNetConnection header expected by HTML5 SixcubeStream on open.
var HandshakeBytes = []byte{0x00, 0x00}

// Frame represents one decoded Sixcube protocol frame.
type Frame struct {
	MsgID   uint16
	Payload []byte
}

var framePool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 256)
		return &b
	},
}

// EncodeFrame serializes msgID and payload into a standalone Sixcube wire frame.
func EncodeFrame(msgID uint16, payload []byte) []byte {
	totalLen := HeaderSize + len(payload)
	if totalLen > MaxFrameSize {
		panic(fmt.Sprintf("sixcube frame too large: %d", totalLen))
	}
	buf := make([]byte, totalLen)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(totalLen))
	binary.LittleEndian.PutUint16(buf[2:4], msgID)
	binary.LittleEndian.PutUint32(buf[4:8], 0)
	copy(buf[8:], payload)
	return buf
}

// EncodeFrameSafe serializes msgID and payload into a standalone Sixcube wire frame,
// returning ErrFrameTooLarge instead of panicking when the frame exceeds MaxFrameSize.
func EncodeFrameSafe(msgID uint16, payload []byte) ([]byte, error) {
	return AppendFrame(nil, msgID, payload)
}

// AppendFrame appends a Sixcube wire frame to dst and returns the extended slice.
func AppendFrame(dst []byte, msgID uint16, payload []byte) ([]byte, error) {
	totalLen := HeaderSize + len(payload)
	if totalLen > MaxFrameSize {
		return dst, ErrFrameTooLarge
	}
	off := len(dst)
	if cap(dst)-off < totalLen {
		grown := make([]byte, off+totalLen)
		copy(grown, dst)
		dst = grown
	} else {
		dst = dst[:off+totalLen]
	}
	binary.LittleEndian.PutUint16(dst[off:off+2], uint16(totalLen))
	binary.LittleEndian.PutUint16(dst[off+2:off+4], msgID)
	binary.LittleEndian.PutUint32(dst[off+4:off+8], 0)
	copy(dst[off+8:], payload)
	return dst, nil
}

// EncodeBatch encodes multiple frames into one contiguous buffer using a pooled scratch buffer.
func EncodeBatch(frames []Frame) ([]byte, error) {
	ptr := framePool.Get().(*[]byte)
	buf := (*ptr)[:0]
	for _, f := range frames {
		var err error
		buf, err = AppendFrame(buf, f.MsgID, f.Payload)
		if err != nil {
			*ptr = buf[:0]
			framePool.Put(ptr)
			return nil, err
		}
	}
	out := make([]byte, len(buf))
	copy(out, buf)
	*ptr = buf[:0]
	framePool.Put(ptr)
	return out, nil
}

// StreamDecoder buffers incoming binary chunks and emits complete Sixcube frames.
type StreamDecoder struct {
	buf []byte
}

// Feed appends chunk and returns all complete Sixcube frames currently available.
func (d *StreamDecoder) Feed(chunk []byte) ([]Frame, error) {
	if len(d.buf)+len(chunk) > MaxStreamBuffer {
		return nil, ErrStreamOverflow
	}
	d.buf = append(d.buf, chunk...)

	var out []Frame
	offset := 0
	for len(d.buf)-offset >= 2 {
		size := int(binary.LittleEndian.Uint16(d.buf[offset : offset+2]))
		if size < HeaderSize {
			return nil, ErrInvalidFrameLen
		}
		if len(d.buf)-offset < size {
			break
		}
		msgID := binary.LittleEndian.Uint16(d.buf[offset+2 : offset+4])
		payload := make([]byte, size-HeaderSize)
		copy(payload, d.buf[offset+HeaderSize:offset+size])
		out = append(out, Frame{
			MsgID:   msgID,
			Payload: payload,
		})
		offset += size
	}
	if offset > 0 {
		remaining := len(d.buf) - offset
		copy(d.buf, d.buf[offset:])
		d.buf = d.buf[:remaining]
	}
	return out, nil
}
