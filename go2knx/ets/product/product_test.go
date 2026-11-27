package product

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shabunin/tiny-knx-go/device"
)

type params []byte

func (p params) ParamBytes(offset, n int) []byte {
	if offset+n > len(p) {
		return nil
	}

	return p[offset : offset+n]
}

var onOff = Enum("OnOff", 8, Option{0, "Off"}, Option{1, "On"})

// testProduct has a page with a byte and a 16-bit parameter, and a channel with packed bits and
// what depends on them.
func testProduct() *Product {
	p := &Product{Name: "Test <device>", OrderNumber: "TEST1", Application: 0x7a01, Version: 0x12}

	g := p.Block("General")
	g.Param("mode", "Mode", onOff, 1)
	g.Param("time", "Time & delay", Number("Seconds", 16, 1, 3600), 300)
	g.Object("Switch", "On/Off", "1.001", device.FlagCommunicate|device.FlagWrite)

	bit := Enum("Bit", 1, Option{0, "No"}, Option{1, "Yes"})
	ch := p.Channel("Channel 1")
	invert := ch.Param("invert", "Invert", bit, 0)
	ch.Param("mode3", "Three bits", Enum("Three", 3, Option{0, "A"}, Option{5, "B"}), 5)
	ch.When(invert, 1, func(b *Block) {
		b.Param("level", "Level", Number("Level", 4, 0, 15), 9)
		b.Object("Inverted", "On/Off", "1.001", device.FlagCommunicate|device.FlagRead|device.FlagTransmit)
	})
	ch.Param("count", "Count", Number("Count", 8, 0, 255), 7)
	ch.Object("Temperature", "Value", "9.001", device.FlagCommunicate|device.FlagRead|device.FlagTransmit)

	return p
}

func TestLayout(t *testing.T) {
	p := testProduct()

	// mode 0, time 1–2, then invert 3.0, mode3 3.1–3, level 3.4–7, count 4.
	want := map[string][2]int{"mode": {0, 0}, "time": {1, 0}, "invert": {3, 0}, "mode3": {3, 1}, "level": {3, 4}, "count": {4, 0}}

	for _, param := range p.Params() {
		if w := want[param.Name]; param.Offset != w[0] || param.Bit != w[1] {
			t.Errorf("%s at %d.%d, want %d.%d", param.Name, param.Offset, param.Bit, w[0], w[1])
		}
	}

	if p.ParamSize() != 5 {
		t.Errorf("ParamSize %d", p.ParamSize())
	}

	var numbers []string
	for _, o := range p.GroupObjects() {
		numbers = append(numbers, o.Name)
	}

	if strings.Join(numbers, ",") != "Switch,Inverted,Temperature" {
		t.Errorf("Objects by number: %v", numbers)
	}

	if err := p.Check(); err != nil {
		t.Error(err)
	}
}

func TestValue(t *testing.T) {
	p := testProduct()

	d := p.Defaults()
	if !bytes.Equal(d, []byte{0x01, 0x01, 0x2c, 0x59, 0x07}) {
		t.Errorf("Defaults % x", d)
	}

	for name, want := range map[string]int{"mode": 1, "time": 300, "invert": 0, "mode3": 5, "level": 9, "count": 7} {
		if got := p.Value(params(d), name); got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}

	p.Set(d, "level", 6)
	p.Set(d, "invert", 1)

	if d[3] != 0xd6 || p.Value(params(d), "mode3") != 5 {
		t.Errorf("After Set: % x", d)
	}

	// Parameters not (yet) downloaded have their defaults.
	if got := p.Value(params(nil), "time"); got != 300 {
		t.Errorf("time without parameters = %d", got)
	}
}

func TestObjects(t *testing.T) {
	objects := testProduct().Objects()

	if len(objects) != 3 || objects[0].Name != "Switch" || objects[2].DPT != "9.001" {
		t.Errorf("Objects %+v", objects)
	}
}

func TestCheck(t *testing.T) {
	for name, change := range map[string]func(p *Product){
		"order number": func(p *Product) { p.OrderNumber = "TEST-1" },
		"default":      func(p *Product) { p.Params()[0].Default = 2 },
		"duplicate":    func(p *Product) { p.Pages()[0].Param("mode", "Again", onOff, 0) },
		"DPT":          func(p *Product) { p.Pages()[0].Object("Odd", "Value", "99.001", 0) },
		"bits":         func(p *Product) { p.Pages()[0].Param("wide", "Wide", Number("Wide", 12, 0, 1), 0) },
		"range":        func(p *Product) { p.Pages()[0].Param("big", "Big", Number("Big", 8, 0, 256), 0) },
		"type name":    func(p *Product) { p.Pages()[0].Param("odd", "Odd", Enum("On Off", 8, Option{0, "Off"}), 0) },
		"two types":    func(p *Product) { p.Pages()[0].Param("other", "Other", Enum("OnOff", 8, Option{0, "Off"}), 0) },
		"when value": func(p *Product) {
			p.Pages()[0].When(p.Params()[0], 3, func(*Block) {})
		},
		"when parameter": func(p *Product) {
			p.Pages()[0].When(&Param{Name: "elsewhere", Type: onOff}, 1, func(*Block) {})
		},
	} {
		p := testProduct()
		change(p)

		if err := p.Check(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// parse returns the elements of a document by name, each with its attributes, and fails on
// invalid XML.
func parse(t *testing.T, data []byte) map[string][]map[string]string {
	t.Helper()

	elements := map[string][]map[string]string{}
	decoder := xml.NewDecoder(bytes.NewReader(data))

	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("Invalid XML: %v\n%s", err, data)
		}

		if start, ok := token.(xml.StartElement); ok {
			attrs := map[string]string{}
			for _, a := range start.Attr {
				attrs[a.Name.Local] = a.Value
			}

			elements[start.Name.Local] = append(elements[start.Name.Local], attrs)
		}
	}

	return elements
}

func TestWriteXML(t *testing.T) {
	var b bytes.Buffer
	if err := testProduct().WriteXML(&b); err != nil {
		t.Fatalf("WriteXML: %v", err)
	}

	el := parse(t, b.Bytes())

	checks := []struct {
		element string
		i       int
		attr    string
		want    string
	}{
		{"KNX", 0, "xmlns", Namespace},
		{"ApplicationProgram", 0, "Id", "M-00FA_A-7A01-12-0000"},
		{"ApplicationProgram", 0, "ApplicationNumber", "31233"},
		{"ApplicationProgram", 0, "ApplicationVersion", "18"},
		{"ApplicationProgram", 0, "Name", "Test <device>"},
		{"RelativeSegment", 0, "Size", "5"},
		{"Hardware", 1, "Id", "M-00FA_H-7A01-1"},
		{"Product", 0, "OrderNumber", "TEST1"},
		{"ComObject", 1, "Number", "2"},
		{"ComObject", 1, "Name", "Inverted"},
		{"ComObject", 0, "WriteFlag", "Enabled"},
		{"ComObject", 0, "ReadFlag", "Disabled"},
		{"ComObject", 2, "ObjectSize", "2 Bytes"},
		{"ComObject", 2, "DatapointType", "DPST-9-1"},
		{"Parameter", 1, "Text", "Time & delay"},
		{"Parameter", 4, "Name", "level"},
		{"Memory", 4, "Offset", "3"},
		{"Memory", 4, "BitOffset", "4"},
		{"TypeRestriction", 1, "SizeInBit", "1"},
		{"Channel", 0, "Text", "Channel 1"},
		{"Channel", 0, "Number", "1"},
		{"choose", 0, "ParamRefId", "M-00FA_A-7A01-12-0000_P-3_R-3"},
		{"when", 0, "test", "1"},
		{"ParameterRefRef", 4, "RefId", "M-00FA_A-7A01-12-0000_P-5_R-5"},
		{"ComObjectRefRef", 1, "RefId", "M-00FA_A-7A01-12-0000_O-2_R-2"},
	}

	for _, c := range checks {
		if len(el[c.element]) <= c.i {
			t.Errorf("%d %s elements", len(el[c.element]), c.element)
			continue
		}

		if got := el[c.element][c.i][c.attr]; got != c.want {
			t.Errorf("%s %d %s = %q, want %q", c.element, c.i, c.attr, got, c.want)
		}
	}

	// One ParameterType per type, shared or not.
	for element, want := range map[string]int{"ParameterType": 6, "Parameter": 6, "ComObject": 3, "ParameterBlock": 2} {
		if len(el[element]) != want {
			t.Errorf("%d %s elements, want %d", len(el[element]), element, want)
		}
	}

	if !strings.Contains(b.String(), `Text="Time &amp; delay"`) {
		t.Error("Parameter text is not escaped")
	}

	for in, want := range map[string]string{"1.000": "DPST-1-0", "9.001": "DPST-9-1", "5": "DPT-5"} {
		if got := dpst(in); got != want {
			t.Errorf("dpst(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteFiles(t *testing.T) {
	dir := t.TempDir()
	a, b := testProduct(), testProduct()
	b.Application, b.OrderNumber = 0x7a02, "TEST2"

	if err := WriteFiles(dir, a, b); err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(dir, "M-00FA")
	for name, want := range map[string]map[string]int{
		"Catalog.xml":               {"CatalogItem": 2, "ApplicationProgram": 0},
		"Hardware.xml":              {"Product": 2, "Hardware2Program": 2, "ApplicationProgram": 0},
		"M-00FA_A-7A01-12-0000.xml": {"ApplicationProgram": 1, "Hardware2Program": 0},
		"M-00FA_A-7A02-12-0000.xml": {"ApplicationProgram": 1},
	} {
		data, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}

		el := parse(t, data)
		for element, n := range want {
			if len(el[element]) != n {
				t.Errorf("%s: %d %s elements, want %d", name, len(el[element]), element, n)
			}
		}
	}
}

// TestWriteGo type-checks the generated code of a product with a channel and one with a template.
func TestWriteGo(t *testing.T) {
	templated := &Product{Name: "Templated", OrderNumber: "TEST3", Application: 0x7a03, Version: 0x10}
	g := templated.Block("General")
	g.Param("Version2", "A name the generated code has too", Number("Count", 8, 0, 255), 0)
	level := Number("Level", 4, 0, 15)
	templated.Channels(3, "Output %d", func(ch int, b *Block) {
		on := b.Param("Mode", "Mode", onOff, 0)
		b.When(on, 1, func(b *Block) {
			b.Param("Level", "Level", level, 9)
			b.Object(fmt.Sprintf("Output %d: Value", ch), "Value", "5.001", device.FlagCommunicate)
		})
		b.Object(fmt.Sprintf("Output %d: Switch", ch), "On/Off", "1.001", device.FlagCommunicate|device.FlagWrite)
	})

	for _, p := range []*Product{testProduct(), templated} {
		var b bytes.Buffer
		if err := p.WriteGo(&b, "generated"); err != nil {
			t.Fatal(err)
		}

		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "generated.go", b.Bytes(), 0)
		if err != nil {
			t.Fatal(err)
		}

		conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil)}
		if _, err := conf.Check("generated", fset, []*ast.File{f}, nil); err != nil {
			t.Errorf("%s: %v\n%s", p.OrderNumber, err, b.Bytes())
		}
	}

	if !strings.Contains(func() string {
		var b bytes.Buffer
		_ = templated.WriteGo(&b, "generated")
		return b.String()
	}(), "func ObjOutputValue(ch int) int") {
		t.Error("No ObjOutputValue")
	}

	// A channel of a template that differs from the others.
	odd := &Product{Name: "Odd", OrderNumber: "TEST4", Application: 0x7a04, Version: 0x10}
	odd.Channels(2, "Channel %d", func(ch int, b *Block) {
		if ch == 2 {
			b.Param("Extra", "Extra", onOff, 0)
		}
	})

	if err := odd.Check(); err == nil {
		t.Error("Channels of a template that differ")
	}
}
