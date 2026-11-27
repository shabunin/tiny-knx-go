package knxproj

import (
	"fmt"
)

// MaskSystem7 is the mask version of BIM M112 devices (System 7) with memory-mapped load state
// machines.
const MaskSystem7 = 0x0701

// A Segment is memory that a download writes at an absolute address.
type Segment struct {
	Name    string
	Address uint16
	Data    []byte
}

// The flags of the configuration octet of a group object descriptor of BIM M112, which keeps the
// memory type of the value in bit 5 and the priority in bits 1–0.
var system7Flags = []struct {
	attr string
	bit  uint
}{
	{"CommunicationFlag", 2}, {"ReadFlag", 3}, {"WriteFlag", 4}, {"TransmitFlag", 6}, {"UpdateFlag", 7},
}

// System7 computes the image of a BIM M112 device (mask version 0701): the absolute segments of
// the application with its parameters and the address, association and group object tables in
// them. The application data of the segments is the "seed" that the tables and parameters
// overwrite.
//
// The layouts, as ETS writes them (checked against what ETS loaded, see docs/ARCHITECTURE.md):
//
//   - address table: the number of entries with the individual address, the individual address
//     (2 octets, which a download leaves alone), then the group addresses, sorted;
//   - association table: the number of associations, then (TSAP, ASAP) octet pairs, the TSAP
//     being the number of the group address in the address table;
//   - group object table: the number of objects, the RAM flags pointer (2 octets), then 4 octets
//     per object: value pointer (2), configuration (flags and priority), value type. Only the
//     configuration comes from the project; an object that the Dynamic section does not put in
//     use loses its communication flag.
func (d *Device) System7() (*Image, error) {
	a, err := d.Application()
	if err != nil {
		return nil, err
	}

	if a.Mask != MaskSystem7 {
		return nil, fmt.Errorf("knxproj: device %s: mask version %04X is not BIM M112 (0701)", d, a.Mask)
	}

	st := &a.x.Static

	if len(st.RelativeSegments) > 0 {
		return nil, fmt.Errorf("knxproj: %s: relative segments in a BIM M112 application are not supported", a.ID)
	}

	img := &Image{Application: a}
	u := d.usage(a)

	objects, err := d.groupObjects(a, u, img, 0)
	if err != nil {
		return nil, err
	}

	segs, err := d.segments(a)
	if err != nil {
		return nil, err
	}

	if img.Checks, err = d.parameters(a, u, segs); err != nil {
		return nil, err
	}

	at := func(t xTable, name string, size int) ([]byte, error) {
		seg, ok := segs[t.CodeSegment]
		if !ok {
			return nil, fmt.Errorf("knxproj: %s: the %s is in unknown segment %q", a.ID, name, t.CodeSegment)
		}

		if int(t.Offset)+size > len(seg) {
			return nil, fmt.Errorf("knxproj: device %s: the %s of %d bytes does not fit its segment", d, name, size)
		}

		return seg[t.Offset:], nil
	}

	// The address table.
	n := len(img.Addresses)
	if n > 254 || st.AddressTable.MaxEntries > 0 && n > st.AddressTable.MaxEntries {
		return nil, fmt.Errorf("knxproj: device %s: %d group addresses, at most %d", d, n, st.AddressTable.MaxEntries)
	}

	t, err := at(st.AddressTable, "address table", 3+2*n)
	if err != nil {
		return nil, err
	}

	t[0] = byte(n + 1)

	for i, ga := range img.Addresses {
		t[3+2*i], t[4+2*i] = byte(ga>>8), byte(ga)
	}

	// The association table.
	n = len(img.Associations)
	if n > 255 || st.AssociationTable.MaxEntries > 0 && n > st.AssociationTable.MaxEntries {
		return nil, fmt.Errorf("knxproj: device %s: %d associations, at most %d", d, n, st.AssociationTable.MaxEntries)
	}

	if t, err = at(st.AssociationTable, "association table", 1+2*n); err != nil {
		return nil, err
	}

	t[0] = byte(n)

	for i, as := range img.Associations {
		if as.TSAP > 255 || as.ASAP > 255 {
			return nil, fmt.Errorf("knxproj: device %s: association %d → %d does not fit octets", d, as.TSAP, as.ASAP)
		}

		t[1+2*i], t[2+2*i] = byte(as.TSAP), byte(as.ASAP)
	}

	// The configuration octets of the group object table.
	if t, err = at(st.ComObjectTable.xTable, "group object table", 3+4*len(objects)); err != nil {
		return nil, err
	}

	if int(t[0]) != len(objects) {
		return nil, fmt.Errorf("knxproj: %s: the group object table has %d objects, the application %d", a.ID, t[0], len(objects))
	}

	for i, o := range objects {
		c := &t[5+4*i]

		if !o.active {
			*c &^= 1 << 2
			continue
		}

		desc, err := descriptor(o.get)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: group object %d: %w", a.ID, i, err)
		}

		v := *c & (1 << 5)
		v |= uint8(desc>>8) & 3 // the priority, as in System B

		for _, f := range system7Flags {
			if o.get(f.attr) == "Enabled" {
				v |= 1 << f.bit
			}
		}

		*c = v
	}

	// The segments, without the individual address of the address table.
	ia := -1
	if s := st.AddressTable.CodeSegment; s != "" {
		ia = int(st.AddressTable.Offset) + 1
	}

	// Segments without data, parameters or tables are only allocated (RAM for the values).
	used := map[string]bool{st.AddressTable.CodeSegment: true, st.AssociationTable.CodeSegment: true,
		st.ComObjectTable.CodeSegment: true}

	for _, p := range st.Parameters {
		if p.Memory != nil {
			used[p.Memory.CodeSegment] = true
		}
	}

	for _, un := range st.Unions {
		if un.Memory != nil {
			used[un.Memory.CodeSegment] = true
		}
	}

	for _, s := range st.AbsoluteSegments {
		data := segs[s.ID]

		if s.Data == "" && !used[s.ID] {
			continue
		}

		if s.ID == st.AddressTable.CodeSegment {
			if ia > 0 {
				img.Memory = append(img.Memory, Segment{s.ID, s.Address, data[:ia]})
			}

			img.Memory = append(img.Memory, Segment{s.ID, s.Address + uint16(ia) + 2, data[ia+2:]})

			continue
		}

		img.Memory = append(img.Memory, Segment{s.ID, s.Address, data})
	}

	return img, nil
}
