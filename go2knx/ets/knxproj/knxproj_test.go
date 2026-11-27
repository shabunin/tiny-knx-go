package knxproj

import (
	"bytes"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/device"
	"github.com/shabunin/tiny-knx-go/device/ets"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/vbus"
	"github.com/shabunin/tiny-knx-go/go2knx/load"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio/tkbio4"
	"github.com/shabunin/tiny-knx-go/link/mock"
	"github.com/shabunin/tiny-knx-go/mgmt"
	"github.com/shabunin/tiny-knx-go/transport"
)

// The projects exported by ETS 6 in knxprojects/: tinyknx has two knx-demo temperature sensors
// (cmd/knxvbus -ets), tinytinyknx the five simulated devices of knxvbus -sim.
const (
	tinyknx     = "../../knxprojects/tinyknx.knxproj"
	tinytinyknx = "../../knxprojects/tinytinyknx.knxproj"
)

var toolAddr = cemi.NewIndividualAddr3(1, 1, 250)

func open(t *testing.T, name string) *Project {
	t.Helper()

	if _, err := os.Stat(name); err != nil {
		t.Skipf("%s: %v", name, err)
	}

	p, err := Open(name)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { p.Close() })

	return p
}

func ga(s string) cemi.GroupAddr {
	g, err := cemi.NewGroupAddrString(s)
	if err != nil {
		panic(err)
	}

	return g
}

func TestImage(t *testing.T) {
	p := open(t, tinyknx)

	if p.Name != "tinyknx" || len(p.Devices) != 2 || p.Key != 0xFFFFFFFF {
		t.Fatalf("Project %q, %d devices, key %#x", p.Name, len(p.Devices), p.Key)
	}

	d := p.Device(cemi.NewIndividualAddr3(1, 1, 10))
	if d == nil || d.Serial == nil || *d.Serial != (apdu.SerialNumber{0x00, 0xFA, 0xDE, 0x30, 0x00, 0x02}) {
		t.Fatalf("Device 1.1.10: %+v", d)
	}

	img, err := d.SystemB()
	if err != nil {
		t.Fatal(err)
	}

	if v := img.Application.ProgramVersion(); v != [5]byte{0x00, 0xFA, 0xAB, 0xCE, 0x79} {
		t.Errorf("Program version % x", v)
	}

	// Object 2 links GA-6 GA-9 (0/0/6 sends), object 3 GA-7 GA-6 (0/0/7 sends).
	if want := []cemi.GroupAddr{ga("0/0/5"), ga("0/0/6"), ga("0/0/7"), ga("0/0/8"), ga("0/0/9")}; !slices.Equal(img.Addresses, want) {
		t.Errorf("Addresses %v", img.Addresses)
	}

	if want := []Association{{1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 2}, {2, 3}}; !slices.Equal(img.Associations, want) {
		t.Errorf("Associations %v", img.Associations)
	}

	// C R T, low priority, 2 bytes; the reset object C W, 1 bit.
	if want := []uint16{0x4F08, 0x4F08, 0x4F08, 0x1700}; !slices.Equal(img.Descriptors, want) {
		t.Errorf("Descriptors %04x", img.Descriptors)
	}

	// startup 4 s, change 0.1 K, cycle 1 min, min/max on, correction 28 (32-bit signed).
	if want := []byte{4, 1, 1, 1, 0, 0, 0, 28}; !bytes.Equal(img.Segments[4], want) {
		t.Errorf("Parameters % x", img.Segments[4])
	}

	if got := img.Table(2); !bytes.Equal(got, []byte{0, 6, 0, 1, 0, 1, 0, 2, 0, 2, 0, 3, 0, 3, 0, 4, 0, 4, 0, 5, 0, 2, 0, 2, 0, 3}) {
		t.Errorf("Association table % x", got)
	}

	// The device without a download gets the defaults.
	img, err = p.Device(cemi.NewIndividualAddr3(1, 1, 2)).SystemB()
	if err != nil || !bytes.Equal(img.Segments[4], make([]byte, 8)) {
		t.Errorf("Defaults % x, %v", img.Segments[4], err)
	}
}

func TestProcedure(t *testing.T) {
	p := open(t, tinyknx)
	d := p.Device(cemi.NewIndividualAddr3(1, 1, 10))

	dl, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	var kinds []load.Kind
	for _, s := range dl.Steps {
		kinds = append(kinds, s.Kind)
	}

	// The procedure ap1 of MV-07B0, with the segment of the parameters merged in.
	want := []load.Kind{load.Connect, load.MapError, load.Unload, load.MapError,
		load.Unload, load.Unload, load.Unload, load.Unload,
		load.Load, load.RelSegment, load.Load, load.RelSegment, load.Load, load.RelSegment,
		load.Load, load.RelSegment, load.WriteRelMem, load.WriteRelMem, load.WriteRelMem,
		load.WriteRelMem, load.WriteProp, load.LoadCompleted, load.LoadCompleted, load.LoadCompleted,
		load.LoadCompleted, load.Restart}
	if !slices.Equal(kinds, want) {
		t.Fatalf("Steps %v", kinds)
	}

	if s := dl.Steps[1]; s.Original != load.ErrorMissingObject || s.Mapped != 0 {
		t.Errorf("MapError %v", s)
	}

	if s := dl.Steps[2]; s.Object != 5 || !s.Optional {
		t.Errorf("Unload of the second application: %v, optional %v", s, s.Optional)
	}

	// The tables get their real size, the parameters the size of their segment.
	for i, size := range map[int]uint32{9: 8, 11: 10, 13: 12, 15: 26} {
		if s := dl.Steps[i]; s.Size != size {
			t.Errorf("Step %d: %v, expected size %d", i+1, s, size)
		}
	}

	if s := dl.Steps[20]; s.Object != 4 || s.Property != 13 || !bytes.Equal(s.Data, []byte{0x00, 0xFA, 0xAB, 0xCE, 0x79}) {
		t.Errorf("Program version step %v", s)
	}

	// A parameter download compares the reference of the segment with the one before.
	dl, err = d.Download(Parameters)
	if err != nil {
		t.Fatal(err)
	}

	compared := false
	for _, s := range dl.Steps {
		if s.Kind == load.RelSegment {
			t.Errorf("Parameter download allocates: %v", s)
		}

		if s.Kind == load.CompareProp && s.Object == 4 {
			compared = s.Data == nil
		}
	}

	if !compared {
		t.Error("Parameter download does not compare the segment reference with its image")
	}
}

// hosted is a device on the mock bus that the project describes.
type hosted struct {
	dev *device.Device
	ets *ets.Device
}

func host(t *testing.T, bus *mock.Bus, d *Device, objects []device.ObjectConfig, addr cemi.IndividualAddr) *hosted {
	t.Helper()

	dev, err := device.New(device.Identity{SerialNumber: *d.Serial}, device.Config{Address: addr, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}

	e, err := ets.Attach(dev, nil)
	if err != nil {
		t.Fatal(err)
	}

	l := bus.Attach(addr)
	done := make(chan struct{})

	go func() {
		dev.Run(l)
		close(done)
	}()

	t.Cleanup(func() {
		l.Close()
		<-done
	})

	return &hosted{dev: dev, ets: e}
}

func download(t *testing.T, bus *mock.Bus, d *Device, part Part) {
	t.Helper()

	dl, err := d.Download(part)
	if err != nil {
		t.Fatal(err)
	}

	client := transport.NewClient(bus.Attach(toolAddr), transport.DefaultConfig)
	defer client.Close()

	if err := load.Download(client, d.Address, dl.Steps, dl.Config()); err != nil {
		t.Fatalf("%v %s: %v", d, part, err)
	}

	// The device has what a full download writes.
	full, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	mismatches, err := load.Verify(client, d.Address, full.Regions, full.Config())
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range mismatches {
		t.Errorf("%v %s: %s differs at %v (%v): % x", d, part, m.Region.Name, m.Differences(), m.Err, m.Got)
	}
}

// check compares the configuration of a hosted device with the project.
func check(t *testing.T, h *hosted, d *Device) {
	t.Helper()

	img, err := d.SystemB()
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(time.Second)
	for !h.ets.Configured() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if !h.ets.Configured() || h.ets.ProgramVersion() != img.Application.ProgramVersion() {
		t.Fatalf("%v: configured %v, program version % x", d, h.ets.Configured(), h.ets.ProgramVersion())
	}

	if seg := img.Segments[4]; !bytes.Equal(h.ets.ParamBytes(0, len(seg)), seg) {
		t.Errorf("%v: parameters % x, project % x", d, h.ets.ParamBytes(0, len(seg)), seg)
	}

	// Each object has the flags of the project, and its links with the sending one first.
	links := make(map[int][]cemi.GroupAddr)
	for _, a := range img.Associations {
		links[int(a.ASAP)] = append(links[int(a.ASAP)], img.Addresses[a.TSAP-1])
	}

	for i, o := range h.dev.Config().Objects {
		if want := ets.DescriptorFlags(img.Descriptors[i]); o.Flags != want {
			t.Errorf("%v object %d: flags %v, project %v", d, i+1, o.Flags, want)
		}

		if !slices.Equal(o.Addresses, links[i+1]) {
			t.Errorf("%v object %d: addresses %v, project %v", d, i+1, o.Addresses, links[i+1])
		}
	}
}

func TestDownloadKNXDemo(t *testing.T) {
	p := open(t, tinyknx)
	d := p.Device(cemi.NewIndividualAddr3(1, 1, 10))

	bus := mock.NewBus()
	h := host(t, bus, d, []device.ObjectConfig{
		{Name: "current", DPT: "9.001"},
		{Name: "max", DPT: "9.001"},
		{Name: "min", DPT: "9.001"},
		{Name: "reset", DPT: "1.017"},
	}, d.Address)
	h.dev.Objects() // the firmware's objects, in ComObject order

	download(t, bus, d, Full)
	check(t, h, d)

	// Object 3 sends on 0/0/7 and also listens to 0/0/6.
	if got := h.dev.Config().Objects[2].Addresses; !slices.Equal(got, []cemi.GroupAddr{ga("0/0/7"), ga("0/0/6")}) {
		t.Errorf("Object 3: %v", got)
	}

	// Partial downloads keep the segments where they are.
	for _, part := range []Part{Parameters, Groups, ParametersAndGroups} {
		download(t, bus, d, part)
		check(t, h, d)
	}
}

func TestDownloadSimulated(t *testing.T) {
	p := open(t, tinytinyknx)

	if len(p.Devices) != 5 {
		t.Fatalf("%d devices", len(p.Devices))
	}

	bus := mock.NewBus()
	devices := make(map[*Device]*hosted)

	for _, d := range p.Devices {
		a, err := d.Application()
		if err != nil {
			t.Fatal(err)
		}

		var objects []device.ObjectConfig

		for _, prod := range vbus.Products {
			if prod.Application == a.Number {
				objects = prod.Objects()
			}
		}

		if objects == nil {
			t.Fatalf("%v: no simulated product for application %04X", d, a.Number)
		}

		devices[d] = host(t, bus, d, objects, d.Address)
	}

	for _, d := range p.Devices {
		download(t, bus, d, Full)
		check(t, devices[d], d)
	}
}

// TestDownloadBIO puts the binary input/output module into a project as its product database
// describes it, configures it as the Parameters window of ETS does, downloads it into a device
// that reads its parameters with the generated firmware code, and checks what the device has.
func TestDownloadBIO(t *testing.T) {
	data, err := os.ReadFile(tinytinyknx)
	if err != nil {
		t.Skip(err)
	}

	e, err := EditBytes(data)
	if err != nil {
		t.Fatal(err)
	}

	var db bytes.Buffer
	if err := product.WriteZip(&db, nil, bio.Product); err != nil {
		t.Fatal(err)
	}

	if _, err := e.ImportBytes(db.Bytes()); err != nil {
		t.Fatal(err)
	}

	ia := cemi.NewIndividualAddr3(1, 1, 50)
	serial := apdu.SerialNumber{0x00, 0xfa, 0x74, 0x06, 0x00, 0x01}

	if _, err := e.AddDevice(NewDevice{Address: ia, Product: "TKBIO4", Serial: &serial, AddressLoaded: true}); err != nil {
		t.Fatal(err)
	}

	settings := []Setting{
		{bio.Param(1, "Function"), "Input"}, {bio.Param(1, "Closing"), "Toggle"}, {bio.Param(1, "Debounce"), "70"},
		{bio.Param(3, "Function"), "Output"}, {bio.Param(3, "Staircase"), "Enabled"}, {bio.Param(3, "StaircaseTime"), "90"},
		{"HeartbeatEnabled", "Enabled"},
	}
	if _, err := e.SetParameters(ia, settings, false); err != nil {
		t.Fatal(err)
	}

	if err := e.AddGroupAddress(ga("1/5/1"), "Input 1", "1.001"); err != nil {
		t.Fatal(err)
	}

	if err := e.AddGroupAddress(ga("1/5/2"), "Output 3", "1.001"); err != nil {
		t.Fatal(err)
	}

	links := []struct {
		object int
		ga     string
	}{{tkbio4.ObjInputSwitch(1), "1/5/1"}, {tkbio4.ObjOutputSwitch(3), "1/5/1"}, {tkbio4.ObjOutputStatus(3), "1/5/2"}}
	for _, l := range links {
		if err := e.Link(ia, strconv.Itoa(l.object+1), ga(l.ga), true); err != nil {
			t.Fatal(err)
		}
	}

	data, err = e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	p, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	var d *Device
	for _, candidate := range p.Devices {
		if candidate.Address == ia {
			d = candidate
		}
	}

	if d == nil {
		t.Fatal("No device 1.1.50 in the project")
	}

	bus := mock.NewBus()
	h := host(t, bus, d, tkbio4.Objects(), ia)

	download(t, bus, d, Full)
	check(t, h, d)

	params := tkbio4.Params{Segment: h.ets}
	if params.Function(1) != tkbio4.FunctionInput || params.Closing(1) != tkbio4.ActionToggle || params.Debounce(1) != 70 ||
		params.Function(3) != tkbio4.FunctionOutput || params.Staircase(3) != tkbio4.EnabledEnabled || params.StaircaseTime(3) != 90 ||
		params.HeartbeatEnabled() != tkbio4.EnabledEnabled || params.Function(2) != tkbio4.FunctionDisabled {
		t.Errorf("Parameters % x", h.ets.ParamBytes(0, tkbio4.ParamSize))
	}
}

// TestVbusLayout checks that the simulated products lay their parameters out as the applications
// that ETS converted from their earlier descriptions (tinytinyknx): the description changed, the
// devices it describes must not.
func TestVbusLayout(t *testing.T) {
	p := open(t, tinytinyknx)

	for _, d := range p.Devices {
		a, err := d.Application()
		if err != nil {
			t.Fatal(err)
		}

		var prod *product.Product
		for _, candidate := range vbus.Products {
			if candidate.Application == a.Number {
				prod = candidate
			}
		}

		if prod == nil {
			t.Fatalf("%v: no product for application %04X", d, a.Number)
		}

		at := map[string]*xMemory{}
		for i := range a.x.Static.Parameters {
			at[a.x.Static.Parameters[i].Name] = a.x.Static.Parameters[i].Memory
		}

		for _, param := range prod.Params() {
			m := at[param.Name]
			if m == nil || int(m.Offset) != param.Offset || int(m.BitOffset) != param.Bit {
				t.Errorf("%s %s: at %d.%d, the application has %+v", prod.OrderNumber, param.Name, param.Offset, param.Bit, m)
			}
		}

		if len(at) != len(prod.Params()) {
			t.Errorf("%s: %d parameters, the application has %d", prod.OrderNumber, len(prod.Params()), len(at))
		}
	}
}

// TestDownloadExtended downloads with MemoryExtWrite and verifies with MemoryExtRead.
func TestDownloadExtended(t *testing.T) {
	p := open(t, tinytinyknx)
	d := p.Devices[0]

	a, err := d.Application()
	if err != nil {
		t.Fatal(err)
	}

	var objects []device.ObjectConfig

	for _, prod := range vbus.Products {
		if prod.Application == a.Number {
			objects = prod.Objects()
		}
	}

	bus := mock.NewBus()
	h := host(t, bus, d, objects, d.Address)

	dl, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	config := dl.Config()
	config.Extended = true

	client := transport.NewClient(bus.Attach(toolAddr), transport.DefaultConfig)
	defer client.Close()

	if err := load.Download(client, d.Address, dl.Steps, config); err != nil {
		t.Fatal(err)
	}

	mismatches, err := load.Verify(client, d.Address, dl.Regions, config)
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range mismatches {
		t.Errorf("%s differs at %v (%v)", m.Region.Name, m.Differences(), m.Err)
	}

	check(t, h, d)
}

// An unprogrammed device gets its address in programming mode, or by its serial number.
func TestAssignAddress(t *testing.T) {
	p := open(t, tinyknx)
	d := p.Device(cemi.NewIndividualAddr3(1, 1, 10))

	bus := mock.NewBus()
	h := host(t, bus, d, []device.ObjectConfig{{Name: "a", DPT: "9.001"}, {Name: "b", DPT: "9.001"},
		{Name: "c", DPT: "9.001"}, {Name: "d", DPT: "1.017"}}, cemi.NewIndividualAddr3(15, 15, 255))

	tool := bus.Attach(toolAddr)
	defer tool.Close()

	config := mgmt.AssignConfig{Wait: 200 * time.Millisecond}

	if err := mgmt.AssignAddress(tool, d.Address, config); err == nil {
		t.Fatal("Assigned without a device in programming mode")
	}

	h.dev.SetProgMode(true)

	if err := mgmt.AssignAddress(tool, d.Address, config); err != nil {
		t.Fatal(err)
	}

	if h.dev.Address() != d.Address {
		t.Fatalf("Address %v", h.dev.Address())
	}

	h.dev.SetProgMode(false)

	config.Serial = d.Serial
	other := cemi.NewIndividualAddr3(1, 1, 11)

	if err := mgmt.AssignAddress(tool, other, config); err != nil || h.dev.Address() != other {
		t.Fatalf("By serial number: %v, address %v", err, h.dev.Address())
	}
}

func TestValueType(t *testing.T) {
	for size, code := range map[string]uint8{"1 Bit": 0, "4 Bit": 3, "7 Bit": 6, "1 Byte": 7, "2 Bytes": 8,
		"4 Bytes": 10, "5 Bytes": 15, "6 Bytes": 11, "14 Bytes": 14, "15 Bytes": 21} {
		if got, err := valueType(size); err != nil || got != code {
			t.Errorf("%s: %d, %v; expected %d", size, got, err, code)
		}
	}

	for _, size := range []string{"", "8 Bit", "0 Bytes", "2 Words"} {
		if _, err := valueType(size); err == nil {
			t.Errorf("%q accepted", size)
		}
	}
}

func TestPutBits(t *testing.T) {
	seg := []byte{0xFF, 0x00, 0x00}

	if err := putBits(seg, 2, 3, 0b010); err != nil || seg[0] != 0b11010111 {
		t.Errorf("% 08b, %v", seg, err)
	}

	if err := putBits(seg, 8, 16, 0xBEEF); err != nil || seg[1] != 0xBE || seg[2] != 0xEF {
		t.Errorf("% x, %v", seg, err)
	}

	if err := putBits(seg, 20, 8, 1); err == nil {
		t.Error("Wrote beyond the segment")
	}

	// A signed value in two's complement.
	num := &xParameterType{Number: &xTypeNumber{SizeInBit: 32, Type: "signedInt"}}

	seg = make([]byte, 4)
	if err := put(seg, 0, num, "-10", ""); err != nil || !bytes.Equal(seg, []byte{0xFF, 0xFF, 0xFF, 0xF6}) {
		t.Errorf("-10: % x, %v", seg, err)
	}
}

// realtinyknx has a kBerry (BAOS 83x, System B, 1.4.1), a BAOS 820 (1.4.2) and a Zennio QUAD
// (1.4.3), both BIM M112 (mask version 0701).
const realtinyknx = "../../knxprojects/realtinyknx.knxproj"

// The kBerry application has its parameters in unions and its group objects chosen by the
// datapoint type parameters of the Dynamic section.
func TestUnions(t *testing.T) {
	p := open(t, realtinyknx)
	d := p.Device(cemi.NewIndividualAddr3(1, 4, 1))

	dl, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	seg := dl.Image.Segments[4]

	// PAR_DEVICE_FRIENDLY_NAME, a text of 30 bytes at 91 in a union.
	if got := string(bytes.TrimRight(seg[91:121], "\x00")); got != "broberry" {
		t.Errorf("Device name %q", got)
	}

	// Datapoint 1 has type 1 (1 bit, ComObjectRef R-1), datapoint 2 type 2 (2 bits); datapoint
	// 12 is not in use: 0000, as ETS loaded the kBerry.
	desc := dl.Image.Descriptors
	if desc[0] != 0x5700 || desc[1] != 0x5701 || desc[11] != 0 {
		t.Errorf("Descriptors %04x %04x %04x", desc[0], desc[1], desc[11])
	}

	// The memory control blocks of the segment, element by element.
	var starts []uint16
	for _, s := range dl.Steps {
		if s.Kind == load.WriteProp && s.Property == 27 {
			starts = append(starts, s.Start)
		}

		if s.Kind == load.LoadImageProp && s.Object == 4 && s.Property == 27 && s.Count != 6 {
			t.Errorf("%v: count %d", s, s.Count)
		}
	}

	if !slices.Equal(starts, []uint16{0, 2, 3, 4, 5, 6}) {
		t.Errorf("PID_MCB_TABLE writes at %v", starts)
	}
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		test, value string
		ok          bool
	}{
		{"1", "1", true}, {"1 2 3", "2", true}, {"1 2 3", "4", false}, {">0", "0", false}, {">0", "3", true},
		{"<=5", "5", true}, {"!=0", "0", false}, {"!=0", "7", true}, {"abc", "abc", true}, {"01", "1", true},
	} {
		if got := matches(c.test, c.value); got != c.ok {
			t.Errorf("%q %q: %v", c.test, c.value, got)
		}
	}
}

func TestSystem7(t *testing.T) {
	p := open(t, realtinyknx)

	d := p.Device(cemi.NewIndividualAddr3(1, 4, 2))
	img, err := d.System7()
	if err != nil {
		t.Fatal(err)
	}

	mem := func(address uint16, n int) []byte {
		for _, s := range img.Memory {
			if address >= s.Address && int(address-s.Address)+n <= len(s.Data) {
				return s.Data[address-s.Address:][:n]
			}
		}

		t.Fatalf("%#04x is not in the image", address)

		return nil
	}

	// 10 group addresses after the individual address, which is not written.
	if got := mem(0x4000, 1); got[0] != 11 {
		t.Errorf("Address table length %d", got[0])
	}

	if got := mem(0x4003, 4); !bytes.Equal(got, []byte{0x00, 0x01, 0x00, 0x03}) {
		t.Errorf("Address table % x", got)
	}

	for _, s := range img.Memory {
		if s.Address <= 0x4001 && int(s.Address)+len(s.Data) > 0x4001 {
			t.Errorf("Segment %#04x covers the individual address", s.Address)
		}
	}

	// Object 61 on 0/0/1, the first group address.
	if got := mem(0x4200, 3); !bytes.Equal(got, []byte{10, 1, 61}) {
		t.Errorf("Association table % x", got)
	}

	// Group object 61 is in use (datapoint type set), 0 is not: it loses its communication flag.
	cfg := func(n int) byte { return mem(0x4400+5+4*uint16(n), 1)[0] }
	if cfg(61)&0x04 == 0 || cfg(0)&0x04 != 0 {
		t.Errorf("Configuration of object 61 %02x, 0 %02x", cfg(61), cfg(0))
	}

	dl, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	if !dl.MemoryMapped {
		t.Error("Not memory-mapped")
	}

	// The Zennio: no task segment, its application ID at B6E5h.
	z := p.Device(cemi.NewIndividualAddr3(1, 4, 3))

	zdl, err := z.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	for _, s := range zdl.Image.Memory {
		if s.Address == 0xB6E5 && !bytes.Equal(s.Data, []byte{0x00, 0x71, 0x42, 0x11, 0x53}) {
			t.Errorf("Application ID % x", s.Data)
		}
	}

	if _, err := z.Download(Parameters); err == nil {
		t.Error("A partial download of BIM M112")
	}
}

// m112 is the memory of a BIM M112 device with its memory-mapped load state machines.
type m112 struct {
	mu      sync.Mutex
	mem     [0x10000]byte
	records [][]byte
}

func (m *m112) ReadMemory(address uint32, data []byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if int(address)+len(data) > len(m.mem) {
		return false
	}

	copy(data, m.mem[address:])

	return true
}

func (m *m112) WriteMemory(address uint32, data []byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	if address == 0x0104 {
		if len(data) != 11 {
			return false
		}

		m.records = append(m.records, slices.Clone(data))
		lsm, event := data[0]>>4, data[0]&0x0F

		if lsm < 1 || lsm > 4 {
			return false
		}

		m.mem[0xB6EA+uint16(lsm)-1] = map[byte]byte{1: 2, 2: 1, 3: 2, 4: 0}[event]

		return true
	}

	if int(address)+len(data) > len(m.mem) {
		return false
	}

	copy(m.mem[address:], data)

	return true
}

func TestDownloadM112(t *testing.T) {
	p := open(t, realtinyknx)
	d := p.Device(cemi.NewIndividualAddr3(1, 4, 2))

	dl, err := d.Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	bus := mock.NewBus()

	dev, err := device.New(device.Identity{MaskVersion: 0x0701, SerialNumber: *d.Serial}, device.Config{Address: d.Address})
	if err != nil {
		t.Fatal(err)
	}

	m := &m112{}
	m.mem[0x4001], m.mem[0x4002] = byte(d.Address>>8), byte(d.Address)
	dev.SetMemory(m)

	l := bus.Attach(d.Address)
	done := make(chan struct{})

	go func() {
		dev.Run(l)
		close(done)
	}()

	t.Cleanup(func() {
		l.Close()
		<-done
	})

	client := transport.NewClient(bus.Attach(toolAddr), transport.DefaultConfig)
	defer client.Close()

	// Before the download, the device differs.
	mismatches, err := load.Verify(client, d.Address, dl.Regions, dl.Config())
	if err != nil || len(mismatches) == 0 {
		t.Fatalf("Verify before the download: %v, %v", mismatches, err)
	}

	if err := load.Download(client, d.Address, dl.Steps, dl.Config()); err != nil {
		t.Fatal(err)
	}

	// The first record unloads the address table; the third application segment is the group
	// object table at 4400h, 1032 bytes.
	if r := m.records[0]; !bytes.Equal(r, []byte{0x14, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}) {
		t.Errorf("First record % x", r)
	}

	want := []byte{0x33, 0, 0, 0x44, 0x00, 0x04, 0x08, 0xF1, 3, 0x80, 0}
	if !slices.ContainsFunc(m.records, func(r []byte) bool { return bytes.Equal(r, want) }) {
		t.Errorf("No record % x", want)
	}

	task := []byte{0x33, 2, 0, 0x48, 0x00, 0, 0x00, 0xC5, 0x08, 0x02, 0x30}
	if !slices.ContainsFunc(m.records, func(r []byte) bool { return bytes.Equal(r, task) }) {
		t.Errorf("No task segment % x", task)
	}

	if m.mem[0xB6EA] != 1 || m.mem[0xB6EB] != 1 || m.mem[0xB6EC] != 1 {
		t.Errorf("Load states % x", m.mem[0xB6EA:0xB6ED])
	}

	if a := cemi.IndividualAddr(m.mem[0x4001])<<8 | cemi.IndividualAddr(m.mem[0x4002]); a != d.Address {
		t.Errorf("Individual address in the table %v", a)
	}

	mismatches, err = load.Verify(client, d.Address, dl.Regions, dl.Config())
	if err != nil || len(mismatches) != 0 {
		t.Fatalf("Verify after the download: %v, %v", mismatches, err)
	}

	// A changed parameter is found.
	m.mu.Lock()
	m.mem[0x4E05] ^= 0xFF
	m.mu.Unlock()

	mismatches, err = load.Verify(client, d.Address, dl.Regions, dl.Config())
	if err != nil || len(mismatches) != 1 || !slices.Equal(mismatches[0].Differences(), []int{5}) {
		t.Errorf("Verify of a changed byte: %+v, %v", mismatches, err)
	}
}
