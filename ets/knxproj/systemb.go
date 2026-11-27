package knxproj

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/shabunin/tiny-knx-go/cemi"
)

// MaskSystemB is the mask version of System B devices.
const MaskSystemB = 0x07B0

// An Image is what ETS downloads into a System B or System 7 device.
type Image struct {
	Application *Application

	// Addresses is the group address table, sorted.
	Addresses []cemi.GroupAddr

	// Associations are the (TSAP, ASAP) pairs: the n-th group address and group object n.
	Associations []Association

	// Descriptors are the entries of the group object table, for group objects 1 to n.
	Descriptors []uint16

	// Segments holds the relative segments by load state machine: the parameters.
	Segments map[uint8][]byte

	// Memory holds the absolute segments of System 7, with the tables and parameters in them.
	Memory []Segment

	// Checks are the values that properties of the device must have for the download: a hidden
	// parameter in a property, such as the hardware type that the application is for.
	Checks []PropertyCheck

	// ParameterEnd is set for a segment with a Mask that leaves bytes out, parameters and the
	// firmware code together (Zennio "Parameters+APP"): the end of its parameters. Only they are
	// written, as ETS 6.3 does for a device that runs the application already (QUAD Plus 1.6:
	// 2100 of 410763 bytes; ETS read the program version first). Writing the code is not
	// supported: a check makes the download require the program version on the device.
	ParameterEnd map[uint8]int

	// Defined is the end of what the application defines in each segment, its parameters and its
	// data; a device may keep its own data after it (Ekinex EK-CG2-TP, from 1682 of 2694 bytes,
	// after a restart). Verify compares up to there.
	Defined map[uint8]int
}

// A PropertyCheck is the value a property must have.
type PropertyCheck struct {
	Object, Property uint8
	Data             []byte
	Name             string // of the parameter
}

// An Association links group address TSAP (1-based index in the address table) with group
// object ASAP (its ComObject number).
type Association struct {
	TSAP, ASAP uint16
}

// Table returns the content of a table object (1 address, 2 association, 3 group object table) as
// System B devices keep it: a 16-bit count, then the entries.
func (img *Image) Table(object uint8) []byte {
	var words []uint16

	switch object {
	case 1:
		for _, ga := range img.Addresses {
			words = append(words, uint16(ga))
		}

		return table(len(img.Addresses), words)

	case 2:
		for _, a := range img.Associations {
			words = append(words, a.TSAP, a.ASAP)
		}

		return table(len(img.Associations), words)

	case 3:
		return table(len(img.Descriptors), img.Descriptors)
	}

	return nil
}

func table(n int, words []uint16) []byte {
	data := []byte{byte(n >> 8), byte(n)}
	for _, w := range words {
		data = append(data, byte(w>>8), byte(w))
	}

	return data
}

// SystemB computes the image of a System B device from the project.
func (d *Device) SystemB() (*Image, error) {
	a, err := d.Application()
	if err != nil {
		return nil, err
	}

	if a.Mask != MaskSystemB {
		return nil, fmt.Errorf("knxproj: device %s: mask version %04X is not System B (07B0)", d, a.Mask)
	}

	if len(a.x.Static.AbsoluteSegments) > 0 {
		return nil, fmt.Errorf("knxproj: %s: absolute segments in a System B application are not supported", a.ID)
	}

	img := &Image{Application: a}
	u := d.usage(a)

	objects, err := d.groupObjects(a, u, img, 1)
	if err != nil {
		return nil, err
	}

	// Descriptors of all group objects; ETS writes 0000 for one not in use (checked on a kBerry).
	img.Descriptors = make([]uint16, len(objects))

	for i, o := range objects {
		if !o.active {
			continue
		}

		if img.Descriptors[i], err = descriptor(o.get); err != nil {
			return nil, fmt.Errorf("knxproj: %s: group object %d: %w", a.ID, i+1, err)
		}

		// ETS clears the communication flag of an object in use without a group address (QUAD
		// Plus 1.6, its input lock, compared with ETS 6.3's download).
		if !o.linked {
			img.Descriptors[i] &^= 1 << 10
		}
	}

	segs, err := d.segments(a)
	if err != nil {
		return nil, err
	}

	if img.Checks, err = d.parameters(a, u, segs); err != nil {
		return nil, err
	}

	img.Segments = make(map[uint8][]byte)

	for _, s := range a.x.Static.RelativeSegments {
		if _, ok := img.Segments[s.LoadStateMachine]; ok {
			return nil, fmt.Errorf("knxproj: %s: two segments for load state machine %d", a.ID, s.LoadStateMachine)
		}

		img.Segments[s.LoadStateMachine] = segs[s.ID]

		if img.Defined == nil {
			img.Defined = make(map[uint8]int)
		}

		img.Defined[s.LoadStateMachine] = max(parameterEnd(a, s.ID), len(bytes.TrimRight(segs[s.ID], "\x00")))

		partial, err := partialMask(s.Mask)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: mask of %s: %w", a.ID, s.ID, err)
		}

		if !partial {
			continue
		}

		if img.ParameterEnd == nil {
			img.ParameterEnd = make(map[uint8]int)
		}

		img.ParameterEnd[s.LoadStateMachine] = parameterEnd(a, s.ID)

		v := a.ProgramVersion()
		img.Checks = append(img.Checks, PropertyCheck{Object: 4, Property: 13, Data: v[:],
			Name: fmt.Sprintf("program version (the code in %s is not downloaded)", s.ID)})
	}

	return img, nil
}

// A groupObject is a group object of the application as the device uses it.
type groupObject struct {
	get func(attr string) string // the attribute, overridden by the reference and the device

	// active is unset for an object that the Dynamic section does not put in use.
	active bool

	// linked is set for an object with a group address.
	linked bool
}

// groupObjects computes the address and association tables, and the attributes of the group
// objects numbered first (0 or 1) to the highest.
func (d *Device) groupObjects(a *Application, u *usage, img *Image, first int) ([]groupObject, error) {
	st := &a.x.Static

	objects := make(map[string]*xComObject)
	for i := range st.ComObjectTable.ComObjects {
		objects[st.ComObjectTable.ComObjects[i].ID] = &st.ComObjectTable.ComObjects[i]
	}

	refs := make(map[string]*xComObject)
	firstRef := make(map[string]*xComObject) // by ComObject ID
	usedRef := make(map[string]*xComObject)  // by ComObject ID, as the Dynamic section has it

	for i := range st.ComObjectRefs {
		r := &st.ComObjectRefs[i]
		refs[r.ID] = r

		if firstRef[r.RefID] == nil {
			firstRef[r.RefID] = r
		}

		if u.objects[r.ID] && usedRef[r.RefID] == nil {
			usedRef[r.RefID] = r
		}
	}

	highest := first - 1
	for _, o := range st.ComObjectTable.ComObjects {
		if o.Number < first {
			return nil, fmt.Errorf("knxproj: %s: group object number %d", a.ID, o.Number)
		}

		highest = max(highest, o.Number)
	}

	// The instance of each object, by number.
	instances := make(map[int]*objectInstance)
	chosen := make(map[int]*xComObject)

	for i := range d.objects {
		in := &d.objects[i]

		id := in.ref
		if !strings.HasPrefix(id, "M-") {
			id = a.ID + "_" + id
		}

		ref, ok := refs[id]
		if !ok {
			return nil, fmt.Errorf("knxproj: device %s: unknown group object %s", d, in.ref)
		}

		o, ok := objects[ref.RefID]
		if !ok {
			return nil, fmt.Errorf("knxproj: device %s: %s refers to unknown %s", d, ref.ID, ref.RefID)
		}

		instances[o.Number] = in
		chosen[o.Number] = ref
	}

	result := make([]groupObject, highest-first+1)

	for i := range result {
		result[i].get = func(string) string { return "" }
	}

	for i := range st.ComObjectTable.ComObjects {
		o := &st.ComObjectTable.ComObjects[i]

		// The reference: the one the device has, else the one in use, else (without choices
		// in the Dynamic section) the first one.
		layers := []func(string) string{o.attr}
		ref := chosen[o.Number]

		if ref == nil {
			ref = usedRef[o.ID]
		}

		if ref == nil && !u.hasObjects {
			ref = firstRef[o.ID]
		}

		if ref != nil {
			layers = append(layers, ref.attr)
		}

		if in := instances[o.Number]; in != nil {
			layers = append(layers, func(name string) string { return in.attrs[name] })
		}

		in := instances[o.Number]

		result[o.Number-first] = groupObject{
			active: ref != nil,
			linked: in != nil && len(in.links) > 0,
			get: func(name string) string {
				v := ""
				for _, l := range layers {
					if s := l(name); s != "" {
						v = s
					}
				}

				return v
			},
		}
	}

	// The address table: all linked group addresses, sorted.
	seen := make(map[cemi.GroupAddr]bool)
	for _, in := range d.objects {
		for _, ga := range in.links {
			if !seen[ga] {
				seen[ga] = true
				img.Addresses = append(img.Addresses, ga)
			}
		}
	}

	sort.Slice(img.Addresses, func(i, j int) bool { return img.Addresses[i] < img.Addresses[j] })

	tsap := make(map[cemi.GroupAddr]uint16)
	for i, ga := range img.Addresses {
		tsap[ga] = uint16(i + 1)
	}

	// The association table as ETS writes it: first the sending address (the first link) of each
	// object by object number, then the other links by object number and address.
	numbers := make([]int, 0, len(instances))
	for n := range instances {
		numbers = append(numbers, n)
	}

	sort.Ints(numbers)

	var rest []Association

	for _, n := range numbers {
		links := instances[n].links
		if len(links) == 0 {
			continue
		}

		img.Associations = append(img.Associations, Association{tsap[links[0]], uint16(n)})

		for _, ga := range links[1:] {
			rest = append(rest, Association{tsap[ga], uint16(n)})
		}
	}

	sort.SliceStable(rest, func(i, j int) bool {
		if rest[i].ASAP != rest[j].ASAP {
			return rest[i].ASAP < rest[j].ASAP
		}

		return rest[i].TSAP < rest[j].TSAP
	})

	img.Associations = append(img.Associations, rest...)

	return result, nil
}

// descriptor encodes a group object descriptor of System B: flags in bits 15–10 (U T I W R C),
// the priority in bits 9–8 and the value type in the low byte.
func descriptor(get func(string) string) (uint16, error) {
	var d uint16

	flags := []struct {
		attr string
		bit  uint
	}{
		{"CommunicationFlag", 10}, {"ReadFlag", 11}, {"WriteFlag", 12},
		{"ReadOnInitFlag", 13}, {"TransmitFlag", 14}, {"UpdateFlag", 15},
	}

	for _, f := range flags {
		if get(f.attr) == "Enabled" {
			d |= 1 << f.bit
		}
	}

	switch get("Priority") {
	case "", "Low":
		d |= 3 << 8
	case "High":
		d |= 1 << 8
	case "Alert":
		d |= 2 << 8
	default:
		return 0, fmt.Errorf("priority %q", get("Priority"))
	}

	code, err := valueType(get("ObjectSize"))
	if err != nil {
		return 0, err
	}

	return d | uint16(code), nil
}

// valueType returns the code of an ObjectSize ("1 Bit", "2 Bytes", …): 0–6 for 1 to 7 bits, 7
// for 1 byte, then as the thelsing stack decodes them.
func valueType(size string) (uint8, error) {
	n, unit, _ := strings.Cut(size, " ")

	v, err := strconv.Atoi(n)
	if err != nil || v < 1 {
		return 0, fmt.Errorf("object size %q", size)
	}

	switch {
	case strings.HasPrefix(unit, "Bit") && v <= 7:
		return uint8(v - 1), nil
	case !strings.HasPrefix(unit, "Byte"):
		return 0, fmt.Errorf("object size %q", size)
	}

	codes := map[int]uint8{1: 7, 2: 8, 3: 9, 4: 10, 5: 15, 6: 11, 7: 16, 8: 12, 9: 17, 10: 13, 11: 18, 12: 19, 13: 20, 14: 14}
	if c, ok := codes[v]; ok {
		return c, nil
	}

	if v >= 15 && v <= 248 {
		return uint8(v + 6), nil
	}

	return 0, fmt.Errorf("object size %q", size)
}

// segments returns the data of the code segments of the application, relative and absolute, by
// ID: their Data, padded to their size.
func (d *Device) segments(a *Application) (map[string][]byte, error) {
	st := &a.x.Static
	segs := make(map[string][]byte)

	add := func(id string, size uint32, data string) error {
		seg := make([]byte, size)

		if data != "" {
			b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(data))
			if err != nil {
				return fmt.Errorf("knxproj: %s: data of %s: %w", a.ID, id, err)
			}

			if len(b) > len(seg) {
				return fmt.Errorf("knxproj: %s: %s has %d bytes of data for %d", a.ID, id, len(b), size)
			}

			copy(seg, b)
		}

		segs[id] = seg

		return nil
	}

	for _, s := range st.RelativeSegments {
		if err := add(s.ID, s.Size, s.Data); err != nil {
			return nil, err
		}
	}

	for _, s := range st.AbsoluteSegments {
		if uint32(s.Address)+s.Size > 0x10000 {
			return nil, fmt.Errorf("knxproj: %s: %s goes beyond 16-bit addresses", a.ID, s.ID)
		}

		if err := add(s.ID, s.Size, s.Data); err != nil {
			return nil, err
		}
	}

	return segs, nil
}

// parameters writes the parameter values of the device into the segments. Parameters out of
// unions are all written, those in use or not, like ETS with DownloadInvisibleParameters; of the
// parameters of a union, the one in use, else the default one.
func (d *Device) parameters(a *Application, u *usage, segs map[string][]byte) ([]PropertyCheck, error) {
	st := &a.x.Static
	a.index()

	types := make(map[string]*xParameterType)
	for i := range st.ParameterTypes {
		types[st.ParameterTypes[i].ID] = &st.ParameterTypes[i]
	}

	// The value of a parameter: from the device, else the default of a reference, else its own.
	values := make(map[string]string)
	defaults := make(map[string]string)
	inUse := make(map[string]bool)
	referenced := make(map[string]bool) // parameters that the Dynamic section shows somewhere

	var checks []PropertyCheck

	for _, r := range st.ParameterRefs {
		if v, ok := d.params[r.ID]; ok {
			values[r.RefID] = v
		} else if v, ok := d.params[strings.TrimPrefix(r.ID, a.ID+"_")]; ok {
			values[r.RefID] = v
		}

		if _, ok := defaults[r.RefID]; !ok && r.Value != nil {
			defaults[r.RefID] = *r.Value
		}

		if u.params[r.ID] {
			inUse[r.RefID] = true
		}

		if a.refCount[r.ID] > 0 {
			referenced[r.RefID] = true
		}
	}

	write := func(p *xParameter, m *xMemory, bit uint32) error {
		seg, ok := segs[m.CodeSegment]
		if !ok {
			return fmt.Errorf("knxproj: %s: parameter %s is in unknown segment %s", a.ID, p.ID, m.CodeSegment)
		}

		value, ok := values[p.ID]
		if !ok {
			value, ok = defaults[p.ID]
		}

		if !ok {
			value = p.Value
		}

		t, ok := types[p.Type]
		if !ok {
			return fmt.Errorf("knxproj: %s: parameter %s has unknown type %s", a.ID, p.ID, p.Type)
		}

		if err := put(seg, m.Offset*8+m.BitOffset+bit, t, value, st.Options.TextParameterEncoding); err != nil {
			return fmt.Errorf("knxproj: %s: parameter %s (%s) = %q: %w", a.ID, p.ID, p.Name, value, err)
		}

		return nil
	}

	for i := range st.Parameters {
		p := &st.Parameters[i]

		if p.Property != nil {
			c, err := propertyCheck(a, p, values, defaults)
			if err != nil {
				return nil, err
			}

			checks = append(checks, c)

			continue
		}

		// With DownloadInvisibleParameters="Background", a parameter that the Dynamic section shows,
		// but not with these values, is not written: the segment keeps its data (background) there,
		// as ETS 6.3 downloaded a QUAD Plus 1.6 (the parameters of the unused functions of an input,
		// in its MemoryExtWrites). Parameters it never shows (internal ones) are written. Without
		// the option all are written with their values (what ETS does then is not known; Ekinex
		// EK-CG2-TP, whose segment data is not its defaults, works so).
		background := st.Options.DownloadInvisibleParameters == "Background"

		if p.Memory != nil && (!background || inUse[p.ID] || !referenced[p.ID]) {
			if err := write(p, p.Memory, 0); err != nil {
				return nil, err
			}
		}
	}

	for i := range st.Unions {
		un := &st.Unions[i]
		if un.Memory == nil || len(un.Parameters) == 0 {
			continue
		}

		var chosen *xParameter

		for j := range un.Parameters {
			if p := &un.Parameters[j]; inUse[p.ID] {
				chosen = p
				break
			}
		}

		for j := range un.Parameters {
			if p := &un.Parameters[j]; chosen == nil && p.DefaultUnionParameter {
				chosen = p
			}
		}

		if chosen == nil && len(un.Parameters) == 1 {
			chosen = &un.Parameters[0]
		}

		if chosen == nil {
			continue
		}

		if chosen.Property != nil {
			return nil, fmt.Errorf("knxproj: %s: parameter %s is in a property, which is not supported", a.ID, chosen.ID)
		}

		if err := write(chosen, un.Memory, chosen.Offset*8+chosen.BitOffset); err != nil {
			return nil, err
		}
	}

	return checks, nil
}

// propertyCheck returns the check of a parameter in a property. ETS compares a hidden one with the
// device before it downloads (the hardware type the application is for: coil-claude-skills, on
// Ekinex devices); one that the user sets would be written, which is not supported.
func propertyCheck(a *Application, p *xParameter, values, defaults map[string]string) (PropertyCheck, error) {
	t := a.types[p.Type]
	if p.Access != "None" || t == nil || t.Restriction == nil || t.Restriction.Base != "BinaryValue" ||
		p.Property.Offset != 0 || p.Property.BitOffset != 0 {
		return PropertyCheck{}, fmt.Errorf("knxproj: %s: parameter %s is in a property, which is not supported", a.ID, p.ID)
	}

	value, ok := values[p.ID]
	if !ok {
		if value, ok = defaults[p.ID]; !ok {
			value = p.Value
		}
	}

	for _, en := range t.Restriction.Enumerations {
		if en.Value != value {
			continue
		}

		data, err := base64.StdEncoding.DecodeString(en.BinaryValue)
		if err != nil || len(data)*8 != t.Restriction.SizeInBit {
			return PropertyCheck{}, fmt.Errorf("knxproj: %s: parameter %s: bad binary value %q", a.ID, p.ID, en.BinaryValue)
		}

		return PropertyCheck{Object: p.Property.Object, Property: p.Property.ID, Data: data, Name: p.Name}, nil
	}

	return PropertyCheck{}, fmt.Errorf("knxproj: %s: parameter %s: no binary value for %q", a.ID, p.ID, value)
}

// put writes a parameter value at a bit position of a segment, most significant bit first.
func put(seg []byte, bit uint32, t *xParameterType, value, encoding string) error {
	switch {
	case t.Number != nil:
		size := t.Number.SizeInBit

		if t.Number.Type == "unsignedInt" {
			v, err := strconv.ParseUint(value, 10, 64)
			if err != nil || size < 64 && v >= 1<<size {
				return fmt.Errorf("not an unsigned %d-bit number", size)
			}

			return putBits(seg, bit, size, v)
		}

		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil || size < 64 && (v < -(1<<(size-1)) || v >= 1<<(size-1)) {
			return fmt.Errorf("not a signed %d-bit number", size)
		}

		return putBits(seg, bit, size, uint64(v))

	case t.Restriction != nil:
		if t.Restriction.Base != "Value" {
			return fmt.Errorf("restriction base %q is not supported", t.Restriction.Base)
		}

		size := t.Restriction.SizeInBit

		v, err := strconv.ParseUint(value, 10, 64)
		if err != nil || size < 64 && v >= 1<<size {
			return fmt.Errorf("not a %d-bit enumeration value", size)
		}

		return putBits(seg, bit, size, v)

	case t.Text != nil:
		n := t.Text.SizeInBit / 8
		if bit%8 != 0 || int(bit/8)+n > len(seg) {
			return fmt.Errorf("text of %d bytes at bit %d does not fit the segment", n, bit)
		}

		text := []byte(value)

		switch strings.ToLower(encoding) {
		case "", "utf-8":
		case "iso-8859-1", "latin1":
			text = text[:0]

			for _, r := range value {
				if r > 0xFF {
					return fmt.Errorf("%q is not in %s", r, encoding)
				}

				text = append(text, byte(r))
			}
		default:
			return fmt.Errorf("text encoding %s is not supported", encoding)
		}

		if len(text) > n {
			return fmt.Errorf("longer than %d bytes", n)
		}

		field := seg[bit/8 : int(bit/8)+n]
		clear(field)
		copy(field, text)

		return nil

	case t.Float != nil:
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return err
		}

		switch t.Float.Encoding {
		case "DPT 9":
			if v < -671088.64 || v > 670760.96 {
				return fmt.Errorf("%v is out of the range of DPT 9", v)
			}

			return putBits(seg, bit, 16, uint64(float16(v)))
		case "IEEE-754 Single":
			return putBits(seg, bit, 32, uint64(math.Float32bits(float32(v))))
		case "IEEE-754 Double":
			return putBits(seg, bit, 64, math.Float64bits(v))
		}

		return fmt.Errorf("float encoding %q is not supported", t.Float.Encoding)

	case t.Time != nil:
		// The number of units (Unit: seconds, TenMilliseconds, …), as ETS keeps the value.
		size := t.Time.SizeInBit

		v, err := strconv.ParseUint(value, 10, 64)
		if err != nil || size < 64 && v >= 1<<size {
			return fmt.Errorf("not a %d-bit time", size)
		}

		return putBits(seg, bit, size, v)

	case t.None != nil:
		return nil
	}

	return fmt.Errorf("parameter type %s is not supported", t.ID)
}

// float16 encodes a KNX 2-octet float (DPT 9): 0.01·M·2^E, M of 12 bits in two's complement
// with the sign in the top bit, E of 4 bits; the smallest exponent that fits, rounded.
func float16(v float64) uint16 {
	e := 0
	m := math.Round(v * 100)

	for m > 2047 || m < -2048 {
		e++
		m = math.Round(v * 100 / float64(int(1)<<e))
	}

	return uint16(e)<<11 | uint16(int16(m))&0x87FF
}

func putBits(seg []byte, bit uint32, size int, v uint64) error {
	if size < 1 || size > 64 || int(bit)+size > 8*len(seg) {
		return fmt.Errorf("%d bits at bit %d do not fit the segment of %d bytes", size, bit, len(seg))
	}

	for i := 0; i < size; i++ {
		pos := int(bit) + i
		mask := byte(0x80) >> (pos % 8)

		if v>>(size-1-i)&1 != 0 {
			seg[pos/8] |= mask
		} else {
			seg[pos/8] &^= mask
		}
	}

	return nil
}

// partialMask reports whether the Mask of a segment (base64, a byte per byte of the segment)
// leaves bytes out.
func partialMask(mask string) (bool, error) {
	if mask = strings.TrimSpace(mask); mask == "" {
		return false, nil
	}

	b, err := base64.StdEncoding.DecodeString(mask)
	if err != nil {
		return false, err
	}

	return bytes.IndexByte(b, 0) >= 0, nil
}

// parameterEnd returns the end of the parameters in a segment: the byte after the last one that a
// parameter, or a union of parameters, occupies.
func parameterEnd(a *Application, segment string) int {
	st := &a.x.Static
	end := 0

	extend := func(m *xMemory, bit uint32, typ string) {
		if m == nil || m.CodeSegment != segment {
			return
		}

		size := 8
		if t := a.types[typ]; t != nil {
			size = t.bits()
		}

		end = max(end, int((m.Offset*8+m.BitOffset+bit+uint32(size)+7)/8))
	}

	for i := range st.Parameters {
		extend(st.Parameters[i].Memory, 0, st.Parameters[i].Type)
	}

	for i := range st.Unions {
		un := &st.Unions[i]
		for j := range un.Parameters {
			p := &un.Parameters[j]
			extend(un.Memory, p.Offset*8+p.BitOffset, p.Type)
		}
	}

	return end
}

// bits returns the size of a parameter type in bits.
func (t *xParameterType) bits() int {
	switch {
	case t.Number != nil:
		return t.Number.SizeInBit
	case t.Restriction != nil:
		return t.Restriction.SizeInBit
	case t.Text != nil:
		return t.Text.SizeInBit
	case t.Time != nil:
		return t.Time.SizeInBit
	case t.Float != nil:
		switch t.Float.Encoding {
		case "IEEE-754 Single":
			return 32
		case "IEEE-754 Double":
			return 64
		}

		return 16
	}

	return 0
}
