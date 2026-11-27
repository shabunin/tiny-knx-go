package mgmt

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/transport"
)

// A Region is something a download writes, to compare with what the device has.
type Region struct {
	Name string

	// Object and Property: a property value, if Property is not 0. Otherwise memory at Address,
	// or with Relative at offset Address in the segment of Object (PID_TABLE_REFERENCE).
	Object   uint8
	Property uint8
	Relative bool
	Address  uint32

	Data []byte
}

// A Mismatch is a region whose content in the device differs, or that could not be read.
type Mismatch struct {
	Region Region
	Got    []byte // what the device has, as far as it could be read
	Err    error
}

// Differences returns the offsets in the region where the device has other bytes.
func (m Mismatch) Differences() []int {
	var diff []int

	for i, b := range m.Region.Data {
		if i >= len(m.Got) || m.Got[i] != b {
			diff = append(diff, i)
		}
	}

	return diff
}

// Verify reads the regions from the device and returns those that differ, without writing
// anything: it checks that a computed download matches what ETS loaded into the device.
func Verify(c *transport.Client, addr cemi.IndividualAddr, regions []Region, config DownloadConfig) ([]Mismatch, error) {
	d := &download{c: c, addr: addr, config: config}
	defer c.Disconnect()

	if err := d.connect(); err != nil {
		return nil, err
	}

	var mismatches []Mismatch

	for _, r := range regions {
		got, err := d.read(r)
		if err != nil || !bytes.Equal(got, r.Data) {
			mismatches = append(mismatches, Mismatch{Region: r, Got: got, Err: err})
		}
	}

	return mismatches, nil
}

func (d *download) read(r Region) ([]byte, error) {
	if r.Property != 0 {
		return d.c.ReadProperty(r.Object, r.Property, 1, 1)
	}

	address := r.Address

	if r.Relative {
		ref, err := d.c.ReadProperty(r.Object, pidTableReference, 1, 1)
		if err != nil {
			return nil, fmt.Errorf("table reference of object %d: %w", r.Object, err)
		}

		if len(ref) != 4 && len(ref) != 2 {
			return nil, fmt.Errorf("table reference % x", ref)
		}

		var base uint32
		for _, b := range ref {
			base = base<<8 | uint32(b)
		}

		address += base
	}

	if address+uint32(len(r.Data)) > 1<<24 {
		return nil, errors.New("beyond 24-bit addresses")
	}

	ext, size := d.extended(address, len(r.Data))

	var got []byte

	for offset := 0; offset < len(r.Data); offset += size {
		chunk, err := d.readChunk(address+uint32(offset), min(size, len(r.Data)-offset), ext)
		if err != nil {
			return got, err
		}

		got = append(got, chunk...)
	}

	return got, nil
}
