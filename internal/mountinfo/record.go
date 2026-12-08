//go:build linux

// Package mountinfo decodes the Linux statmount response buffer.
package mountinfo

import (
	"bytes"
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// HeaderSize is the offset of statmount's variable-length string data.
const HeaderSize = 512

// Decode checks the reported size and excludes unused buffer capacity.
func Decode(buffer []byte) (Record, error) {
	if len(buffer) < HeaderSize {
		return nil, unix.EPROTO
	}

	size := binary.NativeEndian.Uint32(buffer)
	if size < HeaderSize || uint64(size) > uint64(len(buffer)) {
		return nil, unix.EPROTO
	}

	return Record(buffer[:size:size]), nil
}

// Record bounds access to a single statmount result. The field offsets are
// defined by the Linux 7.0 UAPI, include/uapi/linux/mount.h.
type Record []byte

// Uint32 reads a 32-bit scalar at a fixed header offset.
func (r Record) Uint32(offset int) uint32 {
	return binary.NativeEndian.Uint32(r[offset:])
}

// Uint64 reads a 64-bit scalar at a fixed header offset.
func (r Record) Uint64(offset int) uint64 {
	return binary.NativeEndian.Uint64(r[offset:])
}

// String reads a NUL-terminated string at the offset stored in a header field.
func (r Record) String(field int) (string, error) {
	value, _, terminated := bytes.Cut(r.text(field), []byte{0})
	if !terminated {
		return "", unix.EPROTO
	}

	return string(value), nil
}

// Strings reads count consecutive NUL-terminated strings starting at the
// offset stored in field. Zero entries do not require a string area.
func (r Record) Strings(field, countField int) ([]string, error) {
	count := r.Uint32(countField)
	if count == 0 {
		return nil, nil
	}

	text := r.text(field)
	if uint64(count) > uint64(len(text)) {
		return nil, unix.EPROTO
	}

	values := make([]string, count)
	for index := range values {
		value, rest, terminated := bytes.Cut(text, []byte{0})
		if !terminated {
			return nil, unix.EPROTO
		}

		values[index] = string(value)
		text = rest
	}
	return values, nil
}

func (r Record) text(field int) []byte {
	offset := uint64(r.Uint32(field)) + HeaderSize
	if offset >= uint64(len(r)) {
		return nil
	}
	return r[offset:]
}
