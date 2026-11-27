package script

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shabunin/tiny-knx-go/device"
)

const header = `p = product(name = "Test", order_number = "TEST1", application = 0x7a01, version = 0x12)
`

func TestLoad(t *testing.T) {
	src := header + `
mode = enum("Mode", 2, {0: "Off", 1: "On", 2: "Auto"})
level = number("Level", 8, 0, 100)

g = p.page("General")
m = g.param("Mode", "Mode", mode, 2)
g.when(m, [1, 2], lambda b: b.param("Level", "Level (%)", level, default = 50))

def channel(ch, b):
    b.object("Output %d: Switch" % ch, "On/Off", "1.001", "CWT")

p.channels(2, "Output %d", channel)

# Loops at the top level.
for i in range(2):
    c = p.channel("Extra %d" % (i + 1))
    c.param("Extra%d" % (i + 1), "Extra", level, i)
`

	products, err := Load("test.star", src)
	if err != nil {
		t.Fatal(err)
	}

	if len(products) != 1 {
		t.Fatalf("%d products", len(products))
	}

	p := products[0]
	if p.Application != 0x7a01 || p.Version != 0x12 || p.OrderNumber != "TEST1" {
		t.Errorf("Product %+v", p)
	}

	var names []string
	for _, param := range p.Params() {
		names = append(names, param.Name)
	}

	if got := strings.Join(names, ","); got != "Mode,Level,Extra1,Extra2" {
		t.Errorf("Parameters %s", got)
	}

	if level := p.Params()[1]; level.Default != 50 || level.Offset != 1 {
		t.Errorf("Level %+v", level)
	}

	objects := p.GroupObjects()
	if len(objects) != 2 || objects[1].Name != "Output 2: Switch" ||
		objects[1].Flags != device.FlagCommunicate|device.FlagWrite|device.FlagTransmit {
		t.Errorf("Objects %+v", objects)
	}

	if mode := p.Params()[0].Type; len(mode.Options) != 3 || mode.Options[2].Text != "Auto" {
		t.Errorf("Mode %+v", mode)
	}

	if len(p.Templates()) != 1 || len(p.Templates()[0].Channels) != 2 {
		t.Errorf("Templates %+v", p.Templates())
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()

	types := `enabled = enum("Enabled", 1, [(0, "Disabled"), (1, "Enabled")])
`
	main := `load("types.star", "enabled")
` + header + `p.page("General").param("On", "On", enabled)
`

	for name, src := range map[string]string{"types.star": types, "main.star": main} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	products, err := LoadFile(filepath.Join(dir, "main.star"))
	if err != nil {
		t.Fatal(err)
	}

	if bits := products[0].Params()[0].Type.Bits; bits != 1 {
		t.Errorf("Loaded type of %d bits", bits)
	}
}

func TestErrors(t *testing.T) {
	for want, src := range map[string]string{
		"no product()":                  `x = 1`,
		"not one of CRWTUI":             header + `p.page("G").object("X", "On/Off", "1.001", "CQ")`,
		"test.star:2:18: in <toplevel>": header + `p.page("G").param("X", "X", number("N", 8, 0, 10), 11)`,
		"the default 11 is not a value": header + `p.page("G").param("X", "X", number("N", 8, 0, 10), 11)`,
		"has 12 bits":                   header + `number("N", 12, 0, 10)`,
		"3 is not a value of type": header + `g = p.page("G")
g.when(g.param("X", "X", enum("E", 1, [(0, "No"), (1, "Yes")])), 3, lambda b: None)`,
		"for parameter type":              header + `p.page("G").param("X", "X", 5)`,
		"needs one %d":                    header + `p.channels(2, "Channel", lambda ch, b: None)`,
		"(value, text) pair":              header + `enum("E", 1, [0, 1])`,
		"undefined: frobnicate":           header + `frobnicate()`,
		"other parameters":                header + `p.channels(2, "C %d", lambda ch, b: b.param("X", "X", number("N", 8, 0, 9)) if ch == 2 else None)`,
		"only scripts of the same folder": `load("../x.star", "y")`,
		"test.star:2":                     header + `p.page("G").param("X", "X", "not a type")`,
	} {
		_, err := Load("test.star", src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want one with %q", src, err, want)
		}
	}
}

func TestRaw(t *testing.T) {
	src := `ids("M-00FA_A-0001-01-0000_")
KNX, Parameter, Memory = tags("KNX", "Parameter", "Memory")

def param(n):
    return Parameter(Id = "@P-%d" % n, Name = "P%d" % n, Value = "0", _attrs = {"xmlns:x": "y"})(
        Memory(CodeSegment = "@RS-04-00000", Offset = str(n), BitOffset = "0"),
    )

output("M-00FA/App.xml", KNX(CreatedBy = "@@me")(
    [param(n) for n in range(2)],
    None,
    el("Script", _text = "a < b;\nc"),
    el("Languages")(el("Language", Identifier = "de-DE")(tr("@P-0", Text = "Eins", SuffixText = "s"))),
))
`

	r, err := Run("test.star", src)
	if err != nil {
		t.Fatal(err)
	}

	if len(r.Files) != 1 || r.Files[0].Path != "M-00FA/App.xml" {
		t.Fatalf("Files %+v", r.Files)
	}

	got := string(r.Files[0].Root.Bytes())
	for _, want := range []string{
		`<KNX CreatedBy="@me">`,
		`<Parameter Id="M-00FA_A-0001-01-0000_P-1" Name="P1" Value="0" xmlns:x="y">`,
		`<Memory CodeSegment="M-00FA_A-0001-01-0000_RS-04-00000" Offset="1" BitOffset="0" />`,
		"<Script>a &lt; b;\nc</Script>",
		`<TranslationElement RefId="M-00FA_A-0001-01-0000_P-0">`,
		`<Translation AttributeName="SuffixText" Text="s" />`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("No %s in\n%s", want, got)
		}
	}

	for want, src := range map[string]string{
		"needs ids() first":      `output("a.xml", el("a", Id = "@x"))`,
		"attributes are keyword": `el("a")(tags("b")(el("c")))`,
		"not an element":         `output("a.xml", el("a")(1))`,
		"a path in the database": `output("../a.xml", el("a"))`,
		"M-00FA/a.xml twice": `output("M-00FA/a.xml", el("a"))
output("M-00FA/a.xml", el("a"))`,
	} {
		if _, err := Run("test.star", src); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want one with %q", src, err, want)
		}
	}
}
