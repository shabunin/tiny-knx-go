// Package load runs load procedures on a device, the steps of an ETS download (from an ETS project
// with go2knx/ets/knxproj), and compares a device with a download (Verify).
package load

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/transport"
)

// A LoadKind is the kind of a step of a load procedure: the LdCtrl… elements of the product
// database, from the mask version (knx_master.xml) and the application program merged into it.
type LoadKind uint8

const (
	LoadConnect     LoadKind = iota // LdCtrlConnect
	LoadDisconnect                  // LdCtrlDisconnect
	LoadUnload                      // LdCtrlUnload: load state machine event unload
	LoadLoad                        // LdCtrlLoad: event start loading
	LoadCompleted                   // LdCtrlLoadCompleted: event load completed
	LoadRelSegment                  // LdCtrlRelSegment: allocate a relative segment
	LoadWriteRelMem                 // LdCtrlWriteRelMem: write Data at the segment of Object
	LoadWriteProp                   // LdCtrlWriteProp: write Data to a property
	LoadImageProp                   // LdCtrlLoadImageProp: read a property and keep its value
	LoadCompareProp                 // LdCtrlCompareProp: compare a property with Data, or the kept value
	LoadMapError                    // LdCtrlMapError: ignore or restore an error in the next steps
	LoadDelay                       // LdCtrlDelay
	LoadRestart                     // LdCtrlRestart
	LoadSegment                     // LdCtrlAbsSegment, LdCtrlTaskSegment, …: an additional load control
	LoadWriteMem                    // write Data at Address, in an absolute segment
)

var loadKindNames = [...]string{"Connect", "Disconnect", "Unload", "Load", "LoadCompleted", "RelSegment",
	"WriteRelMem", "WriteProp", "LoadImageProp", "CompareProp", "MapError", "Delay", "Restart",
	"Segment", "WriteMem"}

func (k LoadKind) String() string {
	if int(k) < len(loadKindNames) {
		return loadKindNames[k]
	}

	return fmt.Sprintf("LoadKind(%d)", uint8(k))
}

// A LoadStep is one step of a load procedure, with its data already computed from the project.
type LoadStep struct {
	Kind LoadKind

	// Object is the interface object: LsmIdx or ObjIdx. With PropertyMappedLsms (System B) the
	// load state machine n is the one of interface object n.
	Object   uint8
	Property uint8

	// Start is the first element of a property (1 if 0), Count the number of elements that
	// LoadImageProp reads (1 if 0).
	Start uint16
	Count uint8

	// RelSegment: size, mode (1: fill) and fill byte. WriteRelMem: offset in the segment.
	Size   uint32
	Mode   uint8
	Fill   uint8
	Offset uint32

	// WriteMem: the address of Data.
	Address uint16

	// WriteRelMem, WriteMem: the bytes to write. WriteProp: the property value. CompareProp: the
	// expected value; nil compares with the value of the last LoadImageProp of the same property.
	// Segment: the additional load control after its event (3), as properties carry it: the type
	// of the segment control and its fields.
	Data   []byte
	Verify bool

	// MapError: errors with code Original are reported as Mapped in the steps that follow; 0
	// ignores them.
	Original, Mapped uint32

	Delay time.Duration

	// Optional marks a step for a load state machine that the application does not use, such as
	// the second application program: if it fails, the device does not have it, and the
	// procedure goes on.
	Optional bool
}

func (s LoadStep) String() string {
	switch s.Kind {
	case LoadUnload, LoadLoad, LoadCompleted:
		return fmt.Sprintf("%v %d", s.Kind, s.Object)
	case LoadRelSegment:
		return fmt.Sprintf("%v %d size %d mode %d fill %#02x", s.Kind, s.Object, s.Size, s.Mode, s.Fill)
	case LoadWriteRelMem:
		return fmt.Sprintf("%v %d offset %d, %d bytes%s", s.Kind, s.Object, s.Offset, len(s.Data), verified(s.Verify))
	case LoadWriteProp:
		return fmt.Sprintf("%v %d/%d%s = % x%s", s.Kind, s.Object, s.Property, element(s.Start), s.Data, verified(s.Verify))
	case LoadImageProp:
		if s.Count > 1 {
			return fmt.Sprintf("%v %d/%d%s, %d elements", s.Kind, s.Object, s.Property, element(s.Start), s.Count)
		}

		return fmt.Sprintf("%v %d/%d%s", s.Kind, s.Object, s.Property, element(s.Start))
	case LoadSegment:
		return fmt.Sprintf("%v %d: %s", s.Kind, s.Object, segmentText(s.Data))
	case LoadWriteMem:
		return fmt.Sprintf("%v %#04x, %d bytes%s", s.Kind, s.Address, len(s.Data), verified(s.Verify))
	case LoadCompareProp:
		if s.Data == nil {
			return fmt.Sprintf("%v %d/%d with the loaded image", s.Kind, s.Object, s.Property)
		}

		return fmt.Sprintf("%v %d/%d = % x", s.Kind, s.Object, s.Property, s.Data)
	case LoadMapError:
		return fmt.Sprintf("%v %#08x → %#x", s.Kind, s.Original, s.Mapped)
	case LoadDelay:
		return fmt.Sprintf("%v %v", s.Kind, s.Delay)
	}

	return s.Kind.String()
}

func element(start uint16) string {
	if start > 1 {
		return fmt.Sprintf(" [%d]", start)
	}

	return ""
}

// segmentText describes an additional load control.
func segmentText(data []byte) string {
	if len(data) < 9 {
		return fmt.Sprintf("% x", data)
	}

	u16 := func(i int) uint16 { return uint16(data[i])<<8 | uint16(data[i+1]) }

	switch data[0] {
	case segmentAbsData, segmentAbsStack:
		return fmt.Sprintf("absolute segment %d at %#04x size %d access %#02x memory type %d attributes %#02x",
			data[0], u16(1), u16(3), data[5], data[6], data[7])
	case segmentTask:
		return fmt.Sprintf("task segment at %#04x PEI %d application %04x %04x v%02x", u16(1), data[3], u16(4), u16(6), data[8])
	case segmentTaskPtr:
		return fmt.Sprintf("task pointers %#04x %#04x %#04x", u16(1), u16(3), u16(5))
	case segmentTaskCtrl1:
		return fmt.Sprintf("task control 1 %#04x count %d", u16(1), data[3])
	case segmentTaskCtrl2:
		return fmt.Sprintf("task control 2 %#04x %#04x %#04x %#04x", u16(1), u16(3), u16(5), u16(7))
	}

	return fmt.Sprintf("% x", data)
}

func verified(v bool) string {
	if v {
		return ", verified"
	}

	return ""
}

// ErrorMissingObject is the code of the error that the System B procedures map to 0 around the
// unloading of a second application program, which most devices do not have. Taken to be the
// rejected write of a property of a missing interface object.
const ErrorMissingObject = 0xC0042B08

// A LoadError is a step that failed.
type LoadError struct {
	Step LoadStep
	Code uint32 // ErrorMissingObject for a rejected property write, otherwise 0
	Err  error
}

func (e *LoadError) Error() string { return fmt.Sprintf("%v: %v", e.Step, e.Err) }
func (e *LoadError) Unwrap() error { return e.Err }

// DownloadConfig configures Download.
type DownloadConfig struct {
	// Mask is the mask version that the device must report; 0 skips the check.
	Mask uint16

	// Key is the key that Download authorizes with before the procedure (BCUKey of the project,
	// 0xFFFFFFFF by default). A device that does not answer the authorization is loaded anyway.
	Key uint32

	// MaxData is the number of bytes per MemoryWrite and MemoryRead. 0 takes 12, what fits a
	// standard frame: EMI2 modules, TP-UARTs and most tunnels pass no extended frames, and a device
	// with a long MAX_APDU_LENGTH answers a long MemoryRead with one. A larger value, for a line that
	// passes extended frames, is limited to MAX_APDU_LENGTH of the device minus 3.
	MaxData int

	// Extended writes and reads memory with MemoryExtWrite and MemoryExtRead (24-bit addresses),
	// as ETS does for an application with SupportsExtendedMemoryServices (QUAD Plus 1.6). They
	// carry 2 bytes less than MemoryWrite. Memory above 64 KB needs them in any case.
	Extended bool

	// MemoryMapped is set for the load state machines of BIM M112 (mask version 0701,
	// PropertyMappedLsms 0): controlled at 0104h and read at B6EAh–B6EDh instead of by
	// PID_LOAD_STATE_CONTROL.
	MemoryMapped bool

	// Log, if set, is called before each step.
	Log func(step LoadStep)
}

// Load state machine events and states (KNX 03_05_02).
const (
	lsmStartLoading = 1
	lsmCompleted    = 2
	lsmAdditional   = 3
	lsmUnload       = 4

	lsmUnloaded = 0
	lsmLoaded   = 1
	lsmLoading  = 2

	controlRelativeAllocation = 0x0B

	// The types of the additional load controls of absolute segments (BCU 2, BIM M112).
	segmentAbsData   = 0
	segmentAbsStack  = 1
	segmentTask      = 2
	segmentTaskPtr   = 3
	segmentTaskCtrl1 = 4
	segmentTaskCtrl2 = 5
)

// The memory-mapped load control of BIM M112: an 11-octet record at 0104h, the state machine in
// the high nibble of its first octet and the event in the low one; the states at B6EAh for the
// state machines 1 to 4 (address table, association table, application, PEI program).
const (
	m112Control       = 0x0104
	m112ControlLength = 11
	m112Status        = 0xB6EA
)

// Property IDs.
const (
	pidLoadStateControl = 5
	pidTableReference   = 7
	pidMaxAPDULength    = 56
)

// Download runs a load procedure on the device at addr over c: it connects, checks the mask
// version, authorizes, and runs the steps. The steps come from the product database
// (package ets/knxproj) and include their own Connect, Restart and Disconnect.
func Download(c *transport.Client, addr cemi.IndividualAddr, steps []LoadStep, config DownloadConfig) error {
	d := &download{c: c, addr: addr, config: config, images: make(map[[2]uint8][]byte), mapped: make(map[uint32]uint32)}
	defer c.Disconnect()

	for _, step := range steps {
		if config.Log != nil {
			config.Log(step)
		}

		if err := d.run(step); err != nil {
			var le *LoadError
			if !errors.As(err, &le) {
				le = &LoadError{Step: step, Err: err}
			}

			if mapped, ok := d.mapped[le.Code]; ok && le.Code != 0 && mapped == 0 || step.Optional {
				continue
			}

			return le
		}
	}

	return nil
}

type download struct {
	c         *transport.Client
	addr      cemi.IndividualAddr
	config    DownloadConfig
	connected bool
	maxData   int
	images    map[[2]uint8][]byte
	mapped    map[uint32]uint32
}

func (d *download) run(s LoadStep) error {
	if !d.connected && s.Kind != LoadConnect && s.Kind != LoadDisconnect && s.Kind != LoadMapError && s.Kind != LoadDelay {
		return errors.New("not connected")
	}

	switch s.Kind {
	case LoadConnect:
		return d.connect()

	case LoadDisconnect:
		d.c.Disconnect()
		d.connected = false

	case LoadSegment:
		return d.loadEvent(s, append([]byte{lsmAdditional}, s.Data...), lsmLoading)

	case LoadWriteMem:
		return d.writeMemory(uint32(s.Address), s.Data, s.Verify)

	case LoadUnload:
		return d.loadEvent(s, []byte{lsmUnload}, lsmUnloaded)

	case LoadLoad:
		return d.loadEvent(s, []byte{lsmStartLoading}, lsmLoading)

	case LoadCompleted:
		return d.loadEvent(s, []byte{lsmCompleted}, lsmLoaded)

	case LoadRelSegment:
		return d.loadEvent(s, []byte{lsmAdditional, controlRelativeAllocation,
			byte(s.Size >> 24), byte(s.Size >> 16), byte(s.Size >> 8), byte(s.Size), s.Mode, s.Fill}, lsmLoading)

	case LoadWriteRelMem:
		ref, err := d.readProperty(s, pidTableReference)
		if err != nil {
			return err
		}

		if len(ref) != 4 {
			return fmt.Errorf("table reference % x", ref)
		}

		base := uint32(ref[0])<<24 | uint32(ref[1])<<16 | uint32(ref[2])<<8 | uint32(ref[3])
		if base == 0 {
			return errors.New("no segment allocated")
		}

		return d.writeMemory(base+s.Offset, s.Data, s.Verify)

	case LoadWriteProp:
		got, err := d.writeProperty(s, s.Property, s.Data)

		// Without Verify, the answer is not checked: a kBerry (BAOS 83x) answers the writes of
		// its memory control blocks (PID_MCB_TABLE) with no elements, and ETS goes on.
		var rejected *LoadError
		if errors.As(err, &rejected) && rejected.Code == ErrorMissingObject && !s.Verify {
			break
		}

		if err != nil {
			return err
		}

		if s.Verify && !bytes.Equal(got, s.Data) {
			return fmt.Errorf("the device has % x", got)
		}

	case LoadImageProp:
		value, err := d.readProperty(s, s.Property)

		// The image is for later comparisons; a kBerry (BAOS 83x) has no PID_MCB_TABLE that
		// its application reads into one, and ETS goes on. A comparison with it would fail.
		if errors.Is(err, transport.ErrRejected) {
			break
		}

		if err != nil {
			return err
		}

		d.images[[2]uint8{s.Object, s.Property}] = value

	case LoadCompareProp:
		want := s.Data
		if want == nil {
			want = d.images[[2]uint8{s.Object, s.Property}]
		}

		got, err := d.readProperty(s, s.Property)
		if err != nil {
			return err
		}

		if !bytes.Equal(got, want) {
			return fmt.Errorf("the device has % x instead of % x; a full download is needed", got, want)
		}

	case LoadMapError:
		d.mapped[s.Original] = s.Mapped

	case LoadDelay:
		time.Sleep(s.Delay)

	case LoadRestart:
		// The device may restart before it acknowledges.
		_, _ = d.c.Request(apdu.Restart{}, nil)
		d.c.Disconnect()
		d.connected = false
	}

	return nil
}

func (d *download) connect() error {
	if err := d.c.Connect(d.addr); err != nil {
		return err
	}

	d.connected = true

	mask, err := d.c.DeviceDescriptor()
	if err != nil {
		return fmt.Errorf("reading the mask version: %w", err)
	}

	if d.config.Mask != 0 && mask != d.config.Mask {
		return fmt.Errorf("the device has mask version %04X, the application is for %04X", mask, d.config.Mask)
	}

	key := d.config.Key
	if key == 0 {
		key = 0xFFFFFFFF
	}

	if level, err := d.c.Authorize(key); err == nil && level > 3 {
		return fmt.Errorf("authorized at access level %d only", level)
	}

	d.maxData = 12

	if d.config.MaxData > 12 {
		if v, err := d.c.ReadProperty(0, pidMaxAPDULength, 1, 1); err == nil && len(v) == 2 {
			if n := int(v[0])<<8 | int(v[1]) - 3; n > 12 {
				d.maxData = min(n, d.config.MaxData, 251)
			}
		}
	}

	return nil
}

// loadEvent writes PID_LOAD_STATE_CONTROL, padded to 10 bytes like ETS, and checks the state.
func (d *download) loadEvent(s LoadStep, event []byte, state uint8) error {
	if d.config.MemoryMapped {
		return d.m112Event(s, event, state)
	}

	data := make([]byte, 10)
	copy(data, event)

	got, err := d.writeProperty(s, pidLoadStateControl, data)
	if err != nil {
		return err
	}

	if len(got) != 1 || got[0] != state {
		return fmt.Errorf("load state % x, expected %d", got, state)
	}

	return nil
}

// m112Event writes the load control record of BIM M112 and waits for the state. An additional
// load control has a reserved octet after its type.
func (d *download) m112Event(s LoadStep, event []byte, state uint8) error {
	if s.Object < 1 || s.Object > 4 {
		return fmt.Errorf("load state machine %d of BIM M112", s.Object)
	}

	record := make([]byte, m112ControlLength)
	record[0] = s.Object<<4 | event[0]&0x0F

	if len(event) > 1 {
		if len(event) > m112ControlLength-1 {
			return fmt.Errorf("load control % x is too long", event)
		}

		record[1] = event[1]
		copy(record[3:], event[2:])
	}

	if _, err := d.c.Request(apdu.MemoryWrite{Address: m112Control, Data: record}, nil); err != nil {
		return fmt.Errorf("load control % x: %w", record, err)
	}

	// The state, read up to three times while the device is busy (unloading, completing).
	var got []byte

	for i := 0; i < 3; i++ {
		var err error

		got, err = d.c.ReadMemory(m112Status+uint16(s.Object)-1, 1)
		if err != nil {
			return fmt.Errorf("load state: %w", err)
		}

		if len(got) == 1 && got[0] == state {
			return nil
		}

		time.Sleep(100 * time.Millisecond)
	}

	return fmt.Errorf("load state % x, expected %d", got, state)
}

func (d *download) writeProperty(s LoadStep, pid uint8, data []byte) ([]byte, error) {
	start := s.Start
	if start == 0 || pid == pidLoadStateControl {
		start = 1
	}

	write := apdu.PropertyValueWrite{
		PropertyRef: apdu.PropertyRef{Object: s.Object, PropertyID: pid, Count: 1, Start: start},
		Data:        data,
	}

	response, err := d.c.Request(write, func(a apdu.APDU) bool {
		r, ok := a.(apdu.PropertyValueResponse)
		return ok && r.Object == s.Object && r.PropertyID == pid
	})
	if err != nil {
		return nil, err
	}

	r := response.(apdu.PropertyValueResponse)
	if r.Count == 0 {
		return nil, &LoadError{Step: s, Code: ErrorMissingObject, Err: fmt.Errorf("property %d/%d: write rejected", s.Object, pid)}
	}

	return r.Data, nil
}

func (d *download) readProperty(s LoadStep, pid uint8) ([]byte, error) {
	count, start := s.Count, s.Start
	if count == 0 || pid == pidTableReference {
		count = 1
	}

	if start == 0 || pid == pidTableReference {
		start = 1
	}

	value, err := d.c.ReadProperty(s.Object, pid, start, count)
	if err != nil {
		return nil, fmt.Errorf("property %d/%d: %w", s.Object, pid, err)
	}

	return value, nil
}

// extended reports whether memory from address on is accessed with MemoryExtWrite and
// MemoryExtRead, and the number of bytes per request.
func (d *download) extended(address uint32, n int) (bool, int) {
	if d.config.Extended || address+uint32(n) > 0x10000 {
		return true, max(d.maxData-2, 1)
	}

	return false, d.maxData
}

// writeMemory writes data in chunks of maxData bytes; with verify it reads each chunk back.
func (d *download) writeMemory(address uint32, data []byte, verify bool) error {
	ext, size := d.extended(address, len(data))
	if address+uint32(len(data)) > 1<<24 {
		return fmt.Errorf("address %#x is beyond 24 bits", address)
	}

	for offset := 0; offset < len(data); offset += size {
		chunk := data[offset:min(offset+size, len(data))]
		at := address + uint32(offset)

		if ext {
			if err := d.c.WriteMemoryExt(at, chunk); err != nil {
				return fmt.Errorf("MemoryExtWrite at %#06x: %w", at, err)
			}
		} else if _, err := d.c.Request(apdu.MemoryWrite{Address: uint16(at), Data: chunk}, nil); err != nil {
			return fmt.Errorf("MemoryWrite at %#04x: %w", at, err)
		}

		if verify {
			got, err := d.readChunk(at, len(chunk), ext)
			if err != nil {
				return err
			}

			if !bytes.Equal(got, chunk) {
				return fmt.Errorf("memory at %#04x is % x, written % x", at, got, chunk)
			}
		}
	}

	return nil
}

// readChunk reads n bytes, with MemoryExtRead if ext is set.
func (d *download) readChunk(at uint32, n int, ext bool) ([]byte, error) {
	if ext {
		got, err := d.c.ReadMemoryExt(at, uint8(n))
		if err != nil {
			return nil, fmt.Errorf("MemoryExtRead at %#06x: %w", at, err)
		}

		return got, nil
	}

	got, err := d.c.ReadMemory(uint16(at), uint8(n))
	if err != nil {
		return nil, fmt.Errorf("MemoryRead at %#04x: %w", at, err)
	}

	return got, nil
}
