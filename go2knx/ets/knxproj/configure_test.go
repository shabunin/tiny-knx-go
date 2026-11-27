package knxproj

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/go2knx/load"
)

const quadPlus = "../../knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod"

// quadPlusProject returns realtinyknx with a QUAD Plus at 1.4.5.
func quadPlusProject(t *testing.T) *Editor {
	t.Helper()

	if _, err := os.Stat(quadPlus); err != nil {
		t.Skip(err)
	}

	e, err := EditBytes(readFile(t, realtinyknx))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.Import(quadPlus); err != nil {
		t.Fatal(err)
	}

	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(1, 4, 5), Product: "ZIO-QUADP"}); err != nil {
		t.Fatal(err)
	}

	return e
}

func TestSetParameters(t *testing.T) {
	e := quadPlusProject(t)
	ia := cemi.NewIndividualAddr3(1, 4, 5)

	view, err := e.Describe(ia)
	if err != nil {
		t.Fatal(err)
	}

	if len(view.Objects) != 0 {
		t.Errorf("A new QUAD Plus has %d objects in use", len(view.Objects))
	}

	// The heartbeat shows its period and its object.
	if _, err := e.SetParameters(ia, []Setting{{"Heartbeat (Periodic Alive Notification)", "1"}}, false); err != nil {
		t.Fatal(err)
	}

	view, _ = e.Describe(ia)
	if len(view.Objects) != 1 || view.Objects[0].Ref != "O-1_R-506" {
		t.Errorf("Objects with the heartbeat: %+v", view.Objects)
	}

	// The period is shown now, and its value is checked.
	if _, err := e.SetParameters(ia, []Setting{{"P-1894_R-2154", "100000"}}, false); err == nil {
		t.Error("Set a period out of range")
	}

	// A hidden parameter is not set without force.
	if _, err := e.SetParameters(ia, []Setting{{"P-16_R-83", "0"}}, false); err == nil {
		t.Error("Set a hidden parameter")
	}

	// An input of the calculation GnrBin needs its output too.
	if _, err := e.SetParameters(ia, []Setting{{"Input 1", "Binary Input"}}, false); err == nil || !strings.Contains(err.Error(), "GnrBin") {
		t.Errorf("Set an input of GnrBin without its output: %v", err)
	}

	changed, err := e.SetParameters(ia, []Setting{{"Input 1", "Binary Input"}, {"P-9_R-9", "1"}}, false)
	if err != nil {
		t.Fatal(err)
	}

	if changed[0].Value != "1" || changed[0].Calculation != "GnrBin" {
		t.Errorf("Changed %+v", changed)
	}

	d, _ := e.device(ia)
	values := d.values()

	for ref, want := range map[string]string{"P-1900_R-2163": "1", "P-1_R-7": "1", "P-9_R-9": "1"} {
		if got := values[d.app.full(ref)]; got != want {
			t.Errorf("%s = %q, want %q", ref, got, want)
		}
	}

	// Back to the default: the value is no longer stored.
	if _, err := e.SetParameters(ia, []Setting{{"P-1900_R-2163", "0"}}, false); err != nil {
		t.Fatal(err)
	}

	d, _ = e.device(ia)
	if _, ok := d.values()[d.app.full("P-1900_R-2163")]; ok {
		t.Error("The default is stored")
	}

	if d.elem.attr("ParametersLoaded") != "" {
		t.Error("ParametersLoaded is still set")
	}
}

func TestGroupAddressesAndLinks(t *testing.T) {
	e := quadPlusProject(t)
	ia := cemi.NewIndividualAddr3(1, 4, 5)

	if _, err := e.SetParameters(ia, []Setting{{"P-1900_R-2163", "1"}}, false); err != nil {
		t.Fatal(err)
	}

	ga, _ := cemi.NewGroupAddrString("1/1/1")

	if err := e.AddGroupAddress(ga, "Heartbeat", "1.001"); err == nil {
		t.Error("Added a group address without a range")
	}

	if err := e.AddGroupRange(1, 1, "QUAD Plus"); err == nil {
		t.Error("Added a middle group without its main group")
	}

	for _, r := range []struct {
		main, middle int
	}{{1, -1}, {1, 1}} {
		if err := e.AddGroupRange(r.main, r.middle, "Test"); err != nil {
			t.Fatal(err)
		}
	}

	if err := e.AddGroupRange(1, 1, "Test"); err == nil {
		t.Error("Added a group range twice")
	}

	if err := e.AddGroupAddress(ga, "Heartbeat", "1.001"); err != nil {
		t.Fatal(err)
	}

	if err := e.AddGroupAddress(ga, "Heartbeat", "1.001"); err == nil {
		t.Error("Added a group address twice")
	}

	if err := e.Link(ia, "2", ga, true); err == nil {
		t.Error("Linked an object not in use")
	}

	if err := e.Link(ia, "1", ga, true); err != nil {
		t.Fatal(err)
	}

	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	p, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	if p.GroupAddresses[ga] != "Heartbeat" {
		t.Errorf("Group addresses %v", p.GroupAddresses)
	}

	d := p.Device(ia)
	if d == nil || len(d.objects) != 1 || len(d.objects[0].links) != 1 || d.objects[0].links[0] != ga {
		t.Fatalf("Links of %s: %+v", ia, d)
	}

	zero := string(files(t, data)["P-04B9/0.xml"])

	for _, want := range []string{
		`<GroupRange Id="P-04B9-0_GR-3" RangeStart="2048" RangeEnd="4095" Name="Test"`,
		`RangeStart="2304" RangeEnd="2559" Name="Test"`,
		`Address="2305" Name="Heartbeat" DatapointType="DPST-1-1"`,
		`<ComObjectInstanceRef RefId="O-1_R-506" Links="GA-23" />`,
		`<GroupObjectTree GroupObjectInstances="O-1_R-506" />`,
	} {
		if !strings.Contains(zero, want) {
			t.Errorf("0.xml has no %s", want)
		}
	}

	if strings.Contains(zero, "\n") && !strings.Contains(zero, "\r\n") {
		t.Error("0.xml lost its CRLF")
	}

	if err := e.Unlink(ia, "1", ga); err != nil {
		t.Fatal(err)
	}

	if err := e.Unlink(ia, "1", ga); err == nil {
		t.Error("Unlinked twice")
	}
}

func TestDatapointType(t *testing.T) {
	for in, want := range map[string]string{"1.001": "DPST-1-1", "9": "DPT-9", "DPST-5-1": "DPST-5-1", "": "", "9.001": "DPST-9-1"} {
		if got, err := datapointType(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}

	if _, err := datapointType("one"); err == nil {
		t.Error("Took a bad datapoint type")
	}
}

// TestQuadPlusImage checks what ETS 6.3 downloaded into a QUAD Plus 1.6 (MemoryExtWrites through
// knxgw, 2026-11-27): the parameters of the segment "Parameters+APP" only, the unused functions
// of an input left as the segment's data, no communication flag for an object without a group
// address.
func TestQuadPlusImage(t *testing.T) {
	e := quadPlusProject(t)
	ia := cemi.NewIndividualAddr3(1, 4, 5)

	if _, err := e.SetParameters(ia, []Setting{{"P-1900_R-2163", "1"}, {"Input 1", "Binary Input"}, {"P-9_R-9", "1"}, {"UP-3545_R-4231", "1"}}, false); err != nil {
		t.Fatal(err)
	}

	for _, ga := range []string{"1/1/1", "1/1/2"} {
		_ = e.AddGroupRange(1, -1, "Test")
		_ = e.AddGroupRange(1, 1, "QUAD Plus")

		g, _ := cemi.NewGroupAddrString(ga)
		if err := e.AddGroupAddress(g, ga, "1.001"); err != nil {
			t.Fatal(err)
		}
	}

	g1, _ := cemi.NewGroupAddrString("1/1/1")
	g2, _ := cemi.NewGroupAddrString("1/1/2")

	if err := e.Link(ia, "1", g1, true); err != nil {
		t.Fatal(err)
	}

	if err := e.Link(ia, "172", g2, true); err != nil {
		t.Fatal(err)
	}

	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	p, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	dl, err := p.Device(ia).Download(Full)
	if err != nil {
		t.Fatal(err)
	}

	img := dl.Image

	if img.ParameterEnd[4] != 2100 || !dl.Extended {
		t.Errorf("Parameter end %v, extended %v", img.ParameterEnd, dl.Extended)
	}

	var written, version bool

	for _, s := range dl.Steps {
		if s.Kind == load.LoadWriteRelMem && s.Object == 4 {
			written = len(s.Data) == 2100
		}

		if s.Kind == load.LoadCompareProp && s.Object == 4 && s.Property == 13 {
			version = bytes.Equal(s.Data, []byte{0x00, 0x71, 0x42, 0x41, 0x16})
		}
	}

	if !written || !version {
		t.Errorf("Steps: parameters written %v, program version checked %v", written, version)
	}

	// bin[0].sensor.eRisingAction and eFallingAction (defaults 2 and 1): input 1 is no sensor.
	if seg := img.Segments[4]; seg[28] != 0 || seg[29] != 0 {
		t.Errorf("Sensor parameters of input 1: % x", seg[28:30])
	}

	// Object 171, the input lock: in use, without a group address.
	if d := img.Descriptors[170]; d != 0x1300 {
		t.Errorf("Descriptor of the input lock %04x, ETS writes 1300", d)
	}

	if d := img.Descriptors[171]; d != 0x5700 {
		t.Errorf("Descriptor of object 172 %04x, ETS writes 5700", d)
	}
}
