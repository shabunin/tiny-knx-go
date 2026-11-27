package bio

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/knxproj"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio/tkbio4"
)

// tinytinyknx is an ETS 6.3 project with the manufacturer 0x00FA.
const tinytinyknx = "../../knxprojects/tinytinyknx.knxproj"

func TestProduct(t *testing.T) {
	p := Product

	if err := p.Check(); err != nil {
		t.Fatal(err)
	}

	// Each channel has the same layout, after the general parameters.
	const general, channel = 4, 9

	if p.ParamSize() != general+Channels*channel {
		t.Errorf("ParamSize %d", p.ParamSize())
	}

	for ch := 1; ch <= Channels; ch++ {
		for name, at := range map[string][2]int{"Function": {0, 0}, "Contact": {0, 2}, "Debounce": {1, 0}, "Relay": {6, 0}, "StaircaseTime": {7, 0}} {
			param := find(t, p, Param(ch, name))
			if param.Offset != general+(ch-1)*channel+at[0] || param.Bit != at[1] {
				t.Errorf("%s at %d.%d", param.Name, param.Offset, param.Bit)
			}
		}
	}

	// The heartbeat is object 1, then each channel has two input and two output objects.
	if Object(Heartbeat) != 0 || Object(InputSwitch(1)) != 1 || Object(OutputStatus(1)) != 4 || Object(OutputStatus(4)) != 16 {
		t.Errorf("Objects %d %d %d %d", Object(Heartbeat), Object(InputSwitch(1)), Object(OutputStatus(1)), Object(OutputStatus(4)))
	}

	d := p.Defaults()
	if p.Value(params(d), Param(3, "Closing")) != On || p.Value(params(d), Param(3, "Debounce")) != 30 {
		t.Errorf("Defaults % x", d)
	}
}

func find(t *testing.T, p *product.Product, name string) *product.Param {
	t.Helper()

	for _, param := range p.Params() {
		if param.Name == name {
			return param
		}
	}

	t.Fatalf("No parameter %s", name)

	return nil
}

type params []byte

func (p params) ParamBytes(offset, n int) []byte {
	if offset+n > len(p) {
		return nil
	}

	return p[offset : offset+n]
}

// knxprod returns the product database of the module, unsigned.
func knxprod(t *testing.T) []byte {
	t.Helper()

	var b bytes.Buffer
	if err := product.WriteZip(&b, nil, Product); err != nil {
		t.Fatal(err)
	}

	return b.Bytes()
}

// TestProject adds the module to a project, as ETS would after importing its product database, and
// configures a channel as an input and one as an output.
func TestProject(t *testing.T) {
	data, err := os.ReadFile(tinytinyknx)
	if err != nil {
		t.Skip(err)
	}

	e, err := knxproj.EditBytes(data)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.ImportBytes(knxprod(t)); err != nil {
		t.Fatal(err)
	}

	ia := cemi.NewIndividualAddr3(1, 1, 50)
	if _, err := e.AddDevice(knxproj.NewDevice{Address: ia, Product: "TKBIO4"}); err != nil {
		t.Fatal(err)
	}

	objects := func() []string {
		t.Helper()

		view, err := e.Describe(ia)
		if err != nil {
			t.Fatal(err)
		}

		var names []string
		for _, o := range view.Objects {
			names = append(names, o.Text)
		}

		return names
	}

	if got := objects(); len(got) != 0 {
		t.Errorf("Objects of a new module: %v", got)
	}

	settings := []knxproj.Setting{
		{Key: Param(1, "Function"), Value: "Input"},
		{Key: Param(2, "Function"), Value: "Output"},
		{Key: "HeartbeatEnabled", Value: "Enabled"},
	}
	if _, err := e.SetParameters(ia, settings, false); err != nil {
		t.Fatal(err)
	}

	want := []string{Heartbeat, InputSwitch(1), InputLock(1), OutputSwitch(2), OutputStatus(2)}
	if got := objects(); len(got) != len(want) {
		t.Errorf("Objects %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("Objects %v, want %v", got, want)
				break
			}
		}
	}

	// What depends on a parameter in a When is shown once it is in use.
	if _, err := e.SetParameters(ia, []knxproj.Setting{{Key: Param(2, "StaircaseTime"), Value: "90"}}, false); err == nil {
		t.Error("Set the staircase time without the staircase function")
	}

	if _, err := e.SetParameters(ia, []knxproj.Setting{{Key: Param(2, "Staircase"), Value: "Enabled"}, {Key: Param(2, "StaircaseTime"), Value: "90"}}, false); err != nil {
		t.Error(err)
	}

	if _, err := e.Bytes(); err != nil {
		t.Fatal(err)
	}
}

// TestGenerated checks that tkbio4 is generated from the description (go generate) and reads the
// parameters as the product does.
func TestGenerated(t *testing.T) {
	var b bytes.Buffer
	if err := Product.WriteGo(&b, "tkbio4"); err != nil {
		t.Fatal(err)
	}

	committed, err := os.ReadFile("tkbio4/tkbio4.go")
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(b.Bytes(), committed) {
		t.Error("tkbio4/tkbio4.go is not generated from the description: run go generate")
	}

	if len(tkbio4.Objects()) != len(Product.GroupObjects()) || tkbio4.ProgramVersion != Product.ProgramVersion() || tkbio4.ParamSize != Product.ParamSize() {
		t.Error("Objects, ProgramVersion or ParamSize differ")
	}

	for ch := 1; ch <= Channels; ch++ {
		if tkbio4.ObjInputSwitch(ch) != Object(InputSwitch(ch)) || tkbio4.ObjOutputStatus(ch) != Object(OutputStatus(ch)) {
			t.Errorf("Objects of channel %d", ch)
		}
	}

	r := rand.New(rand.NewSource(1))

	for i := 0; i < 100; i++ {
		segment := make(params, Product.ParamSize())
		r.Read(segment)

		g := tkbio4.Params{Segment: segment}
		got := map[string]int{"StartupDelay": g.StartupDelay(), "HeartbeatEnabled": int(g.HeartbeatEnabled()), "HeartbeatPeriod": g.HeartbeatPeriod()}

		for ch := 1; ch <= Channels; ch++ {
			for name, v := range map[string]int{
				"Function": int(g.Function(ch)), "Contact": int(g.Contact(ch)), "Closing": int(g.Closing(ch)),
				"Opening": int(g.Opening(ch)), "Debounce": g.Debounce(ch), "Cyclic": int(g.Cyclic(ch)), "Cycle": g.Cycle(ch),
				"Relay": int(g.Relay(ch)), "Recovery": int(g.Recovery(ch)), "Staircase": int(g.Staircase(ch)),
				"StaircaseTime": g.StaircaseTime(ch),
			} {
				got[Param(ch, name)] = v
			}
		}

		if len(got) != len(Product.Params()) {
			t.Fatalf("%d parameters read, the product has %d", len(got), len(Product.Params()))
		}

		for name, v := range got {
			if want := Product.Value(segment, name); v != want {
				t.Fatalf("%s = %d, the product reads %d from % x", name, v, want, segment)
			}
		}
	}

	// Without a download, the defaults.
	if g := (tkbio4.Params{Segment: params(nil)}); g.Debounce(2) != 30 || g.Closing(4) != tkbio4.ActionOn {
		t.Error("Defaults")
	}
}

// TestApplication guards the application program that ETS imported as M-00FA_A-7406-10-6663 and
// downloaded: its fingerprint is a hash of this file, and devices in projects refer to it. A
// change of the description needs a new application version (Version in bio.star).
func TestApplication(t *testing.T) {
	dir := t.TempDir()
	if err := product.WriteFiles(dir, Product); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "M-00FA", Product.AppID()+".xml"))
	if err != nil {
		t.Fatal(err)
	}

	const want = "3da676daf41c4b1f78585501eaab757efa8a74a3d4ab83b1cdc500de51720082"
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		t.Errorf("The application of version %02X changed (sha256 %s): give it a new version", Product.Version, got)
	}
}
