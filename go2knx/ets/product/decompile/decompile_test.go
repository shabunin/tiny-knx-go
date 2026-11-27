package decompile

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/script"
)

// The product databases of other manufacturers in knxprojects/, which the repository does not have.
var databases = []string{
	"../../../knxprojects/APEKCG2TP01.knxprod",
	"../../../knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod",
}

// TestRoundTrip decompiles each database, compiles the script and compares each file with the
// original.
func TestRoundTrip(t *testing.T) {
	for _, db := range databases {
		data, err := os.ReadFile(db)
		if err != nil {
			t.Skip(err)
		}

		out, err := Knxprod(data, filepath.Base(db))
		if err != nil {
			t.Fatal(err)
		}

		dir := t.TempDir()
		name := filepath.Join(dir, "product.star")

		if err := os.WriteFile(name, out.Script, 0o644); err != nil {
			t.Fatal(err)
		}

		for blob, b := range out.Blobs {
			if err := os.WriteFile(filepath.Join(dir, blob), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		r, err := script.Run(name, nil)
		if err != nil {
			t.Fatalf("%s: %v", db, err)
		}

		compiled := map[string]*raw.Element{}
		for _, f := range r.Files {
			compiled[f.Path] = f.Root
		}

		z, err := zip.NewReader(strings.NewReader(string(data)), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}

		n := 0

		for _, f := range z.File {
			if !strings.HasPrefix(f.Name, "M-") || !strings.HasSuffix(f.Name, ".xml") {
				continue
			}

			rc, _ := f.Open()
			original, _ := io.ReadAll(rc)
			rc.Close()

			want, err := raw.Parse(original)
			if err != nil {
				t.Fatal(err)
			}

			got := compiled[f.Name]
			if got == nil {
				t.Errorf("%s: the script has no %s", db, f.Name)
				continue
			}

			if d := raw.Diff(want, got); d != "" {
				t.Errorf("%s %s: %s", db, f.Name, d)
			}

			if !bytes.Equal(got.Bytes(), original) {
				t.Errorf("%s %s: the bytes differ", db, f.Name)
			}

			n++
		}

		if out.Plain != "" {
			t.Errorf("%s: plain: %s", db, out.Plain)
		}

		t.Logf("%s: %d files, script of %d lines, %d functions, %d blobs, skipped %v", filepath.Base(db), n,
			strings.Count(string(out.Script), "\n"), strings.Count(string(out.Script), "\ndef "), len(out.Blobs), out.Skipped)
	}
}

// TestFold decompiles an application of four channels alike: the parameters and objects are runs
// of a function, the channels a function of their index referring to parameters by name.
func TestFold(t *testing.T) {
	const app = "M-00FA_A-0001-01-0000"

	var params, refs, objects, objectRefs, channels strings.Builder

	for ch := 1; ch <= 4; ch++ {
		for k, name := range []string{"Mode", "Delay", "Lock"} {
			n := 10*ch + k
			fmt.Fprintf(&params, `<Parameter Id="%[1]s_P-%[2]d" Name="In%[3]d%[4]s" ParameterType="%[1]s_PT-Mode" Text="%[4]s" Value="0"><Memory CodeSegment="%[1]s_RS-04-00000" Offset="%[5]d" BitOffset="0" /></Parameter>`,
				app, n, ch, name, 3*ch+k)
			fmt.Fprintf(&refs, `<ParameterRef Id="%[1]s_P-%[2]d_R-%[3]d" RefId="%[1]s_P-%[2]d" />`, app, n, 100+n)
		}

		fmt.Fprintf(&objects, `<ComObject Id="%[1]s_O-%[2]d" Name="In%[2]dSwitch" Text="Input %[2]d" Number="%[2]d" FunctionText="Switch" ObjectSize="1 Bit" />`, app, ch)
		fmt.Fprintf(&objectRefs, `<ComObjectRef Id="%[1]s_O-%[2]d_R-%[2]d" RefId="%[1]s_O-%[2]d" />`, app, ch)
		fmt.Fprintf(&channels, `<Channel Id="%[1]s_CH-%[2]d" Name="Input %[2]d" Text="Input %[2]d" Number="%[2]d">`+
			`<ParameterBlock Id="%[1]s_PB-%[2]d" Text="Input %[2]d"><ParameterRefRef RefId="%[1]s_P-%[3]d_R-%[4]d" />`+
			`<choose ParamRefId="%[1]s_P-%[3]d_R-%[4]d"><when test="1"><ParameterRefRef RefId="%[1]s_P-%[5]d_R-%[6]d" />`+
			`<ParameterRefRef RefId="%[1]s_P-%[7]d_R-%[8]d" /><ComObjectRefRef RefId="%[1]s_O-%[2]d_R-%[2]d" /></when></choose>`+
			`</ParameterBlock></Channel>`, app, ch, 10*ch, 100+10*ch, 10*ch+1, 101+10*ch, 10*ch+2, 102+10*ch)
	}

	xml := `<?xml version="1.0" encoding="utf-8"?><KNX xmlns="http://knx.org/xml/project/20"><ManufacturerData><Manufacturer RefId="M-00FA">` +
		`<ApplicationPrograms><ApplicationProgram Id="` + app + `" Name="Test"><Static>` +
		`<ParameterTypes><ParameterType Id="` + app + `_PT-Mode" Name="Mode"><TypeRestriction Base="Value" SizeInBit="1">` +
		`<Enumeration Text="Off" Value="0" Id="` + app + `_PT-Mode_EN-0" /><Enumeration Text="On" Value="1" Id="` + app + `_PT-Mode_EN-1" />` +
		`</TypeRestriction></ParameterType></ParameterTypes>` +
		`<Parameters>` + params.String() + `</Parameters><ParameterRefs>` + refs.String() + `</ParameterRefs>` +
		`<ComObjectTable>` + objects.String() + `</ComObjectTable><ComObjectRefs>` + objectRefs.String() + `</ComObjectRefs>` +
		`</Static><Dynamic>` + channels.String() + `</Dynamic></ApplicationProgram></ApplicationPrograms></Manufacturer></ManufacturerData></KNX>`

	root, err := raw.Parse([]byte(xml))
	if err != nil {
		t.Fatal(err)
	}

	out, err := Files(map[string][]byte{"M-00FA/" + app + ".xml": root.Bytes()}, "test.knxprod")
	if err != nil {
		t.Fatal(err)
	}

	if out.Plain != "" {
		t.Fatalf("Plain: %s", out.Plain)
	}

	got := string(out.Script)
	for _, want := range []string{
		`def channel_input(i):`,
		`Channel(Id = "@CH-%d" % (1 + i), Name = "Input %d" % (1 + i)`,
		`choose(ParamRefId = ref("In%dMode" % (1 + i)))(  # Mode`,
		`when(test = "1")(  # On`,
		`ParameterRefRef(RefId = ref("In%dDelay" % (1 + i))),  # Delay`,
		"ComObjectRefRef(RefId = oref(1 + i)),\n",
		`[channel_input(i) for i in range(4)],`,
		`[parameter_in(i) for i in range(4)],`,
		`Parameter(Id = "@P-%d" % (10 + 10 * i), Name = "In%dMode" % (1 + i)`,
		`Memory(CodeSegment = "@RS-04-00000", Offset = 3 + 3 * i, BitOffset = "0")`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("No %s in\n%s", want, got)
		}
	}
}
