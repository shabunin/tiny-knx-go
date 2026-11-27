package ets

import (
	"encoding/binary"
	"hash/crc32"
)

// The image saved in Storage:
//
//	'E' 2                  magic, version
//	[5]                    PID_PROG_VERSION
//	4 × state, error code, segment address (2), size (2), data
//	[4]                    CRC32-IEEE (big-endian)
//
// A table without a segment has address and size 0. Version 1 is the same without the checksum; it
// is still read, and written as version 2 at the next save.
const (
	imageVersion  = 2
	imageVersion1 = 1
)

// encode returns the image of the tables. e.mu is held.
func (e *Device) encode() []byte {
	image := append([]byte{'E', imageVersion}, e.progVersion[:]...)

	for i := range e.tables {
		t := &e.tables[i]
		image = append(image, t.state, t.errorCode)

		if s := t.segment; s != nil {
			image = append(image, byte(s.address>>8), byte(s.address), byte(len(s.data)>>8), byte(len(s.data)))
			image = append(image, s.data...)
		} else {
			image = append(image, 0, 0, 0, 0)
		}
	}

	return binary.BigEndian.AppendUint32(image, crc32.ChecksumIEEE(image))
}

// decode restores the tables from an image. e.mu is held or not needed.
func (e *Device) decode(image []byte) bool {
	if len(image) < 7 || image[0] != 'E' {
		return false
	}

	payload := image

	switch image[1] {
	case imageVersion1:
	case imageVersion:
		if len(image) < 7+4 {
			return false
		}

		payload = image[:len(image)-4]
		if binary.BigEndian.Uint32(image[len(image)-4:]) != crc32.ChecksumIEEE(payload) {
			return false
		}

	default:
		return false
	}

	strict := image[1] != imageVersion1

	copy(e.progVersion[:], payload[2:7])
	rest := payload[7:]

	for i := range e.tables {
		if len(rest) < 6 {
			return false
		}

		t := &e.tables[i]
		t.state, t.errorCode = rest[0], rest[1]
		address := uint16(rest[2])<<8 | uint16(rest[3])
		size := int(rest[4])<<8 | int(rest[5])
		rest = rest[6:]

		if t.state > stateError || len(rest) < size {
			return false
		}

		if strict && size == 0 && (address != 0 || (i == groupObjectTable && t.state == stateLoaded)) {
			return false
		}

		if size > 0 {
			t.segment = &segment{address: address, data: append([]byte(nil), rest[:size]...)}
			if !e.memory.add(t.segment) {
				return false
			}
		}

		rest = rest[size:]
	}

	return len(rest) == 0
}
