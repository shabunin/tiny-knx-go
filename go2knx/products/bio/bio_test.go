package bio

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/knxproj"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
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

	dir := t.TempDir()
	if err := product.WriteFiles(dir, Product); err != nil {
		t.Fatal(err)
	}

	var b bytes.Buffer
	z := zip.NewWriter(&b)

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		name, _ := filepath.Rel(dir, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		w, err := z.Create(filepath.ToSlash(name))
		if err != nil {
			return err
		}

		_, err = w.Write(data)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := z.Close(); err != nil {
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
