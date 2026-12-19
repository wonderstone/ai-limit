// Package crypto implements bounded read-only storage codecs and cookie policy.
// Snappy and LevelDB are adapted from CCL Forensics (see LICENSE.ccl).
package crypto

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"math/bits"
)

const MaxBlockSize = 16 << 20

var ErrSnappy = errors.New("invalid or oversized snappy block")

// SnappyBlock decodes raw (unframed) Snappy including overlapping copies.
func SnappyBlock(src []byte) ([]byte, error) {
	n, k := binary.Uvarint(src)
	if k <= 0 || n > MaxBlockSize {
		return nil, ErrSnappy
	}
	src = src[k:]
	out := make([]byte, 0, n)
	for len(src) > 0 {
		tag := src[0]
		src = src[1:]
		length := int(tag>>2) + 1
		if tag&3 == 0 {
			if length > 60 {
				width := length - 60
				if len(src) < width {
					return nil, ErrSnappy
				}
				var tmp [4]byte
				copy(tmp[:], src[:width])
				src = src[width:]
				l := binary.LittleEndian.Uint32(tmp[:])
				if l >= MaxBlockSize {
					return nil, ErrSnappy
				}
				length = int(l) + 1
			}
			if length > len(src) || length > cap(out)-len(out) {
				return nil, ErrSnappy
			}
			out = append(out, src[:length]...)
			src = src[length:]
			continue
		}
		var offset uint32
		switch tag & 3 {
		case 1:
			if len(src) < 1 {
				return nil, ErrSnappy
			}
			length = int(tag>>2&7) + 4
			offset = uint32(tag&224)<<3 | uint32(src[0])
			src = src[1:]
		case 2:
			if len(src) < 2 {
				return nil, ErrSnappy
			}
			offset = uint32(binary.LittleEndian.Uint16(src))
			src = src[2:]
		case 3:
			if len(src) < 4 {
				return nil, ErrSnappy
			}
			offset = binary.LittleEndian.Uint32(src)
			src = src[4:]
		}
		if offset == 0 || offset > uint32(len(out)) || length > cap(out)-len(out) {
			return nil, ErrSnappy
		}
		start := len(out) - int(offset)
		for length > 0 {
			take := min(length, len(out)-start)
			out = append(out, out[start:start+take]...)
			length -= take
		}
	}
	if len(out) != int(n) {
		return nil, ErrSnappy
	}
	return out, nil
}

var crcTable = crc32.MakeTable(crc32.Castagnoli)

func maskedCRC(b []byte, mozilla bool) uint32 {
	crc := crc32.Checksum(b, crcTable)
	if mozilla {
		crc = ^crc
	}
	return bits.RotateLeft32(crc, 17) + 0xa282ead8
}

// SnappyFramed verifies each data frame before writing its payload.
func SnappyFramed(r io.Reader, w io.Writer, mozilla bool) error {
	var h [4]byte
	for first := true; ; first = false {
		_, e := io.ReadFull(r, h[:])
		if !first && e == io.EOF {
			return nil
		}
		if e != nil {
			return ErrSnappy
		}
		n := binary.LittleEndian.Uint32(h[:]) >> 8
		if first && (h[0] != 255 || n != 6) {
			return ErrSnappy
		}
		if !first && h[0] >= 128 && h[0] < 255 {
			if _, e = io.CopyN(io.Discard, r, int64(n)); e != nil {
				return ErrSnappy
			}
			continue
		}
		b := make([]byte, n)
		if _, e = io.ReadFull(r, b); e != nil {
			return ErrSnappy
		}
		if first {
			if string(b) != "sNaPpY" {
				return ErrSnappy
			}
			continue
		}
		if h[0] > 1 || n < 4 {
			return ErrSnappy
		}
		data := b[4:]
		if h[0] == 0 {
			data, e = SnappyBlock(data)
			if e != nil {
				return e
			}
		}
		if maskedCRC(data, mozilla) != binary.LittleEndian.Uint32(b) {
			return ErrSnappy
		}
		if written, e := w.Write(data); e != nil {
			return e
		} else if written != len(data) {
			return io.ErrShortWrite
		}
	}
}
