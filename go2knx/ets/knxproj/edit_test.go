package knxproj

import (
	"archive/zip"
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
)

func readFile(t *testing.T, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(name)
	if err != nil {
		t.Skipf("%s: %v", name, err)
	}

	return data
}

// files returns the files of an archive.
func files(t *testing.T, data []byte) map[string][]byte {
	t.Helper()

	entries, err := readZip(data)
	if err != nil {
		t.Fatal(err)
	}

	m := make(map[string][]byte)
	for _, en := range entries {
		m[en.header.Name] = en.data
	}

	return m
}

// knxprod packs the data of a manufacturer of a project as a product database.
func knxprod(t *testing.T, project []byte, m string) []byte {
	t.Helper()

	var b bytes.Buffer

	z := zip.NewWriter(&b)

	for name, data := range files(t, project) {
		if name == m+".signature" || strings.HasPrefix(name, m+"/") {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}

			w.Write(data)
		}
	}

	// A product database has a knx_master.xml of its own, which an import leaves out.
	w, _ := z.Create("knx_master.xml")
	w.Write([]byte("<KNX />"))

	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	return b.Bytes()
}

func TestXMLRoundTrip(t *testing.T) {
	for _, name := range []string{tinyknx, realtinyknx} {
		for f, data := range files(t, readFile(t, name)) {
			if !strings.HasSuffix(f, ".xml") || testing.Short() && len(data) > 2<<20 {
				continue
			}

			doc, err := parseXML(data)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}

			if got := doc.bytes(); !bytes.Equal(got, data) {
				i := 0
				for i < len(got) && i < len(data) && got[i] == data[i] {
					i++
				}

				t.Errorf("%s: written differently from byte %d: %q", f, i, got[i:min(i+60, len(got))])
			}
		}
	}
}

func TestEditAddDevice(t *testing.T) {
	product := knxprod(t, readFile(t, realtinyknx), "M-0071")
	original := readFile(t, tinyknx)

	e, err := EditBytes(original)
	if err != nil {
		t.Fatal(err)
	}

	products, err := e.ImportBytes(product)
	if err != nil {
		t.Fatal(err)
	}

	if len(products) != 1 || products[0].OrderNumber != "ZN1IO-4IAD" || len(products[0].Programs) != 1 {
		t.Fatalf("Products %+v", products)
	}

	serial := apdu.SerialNumber{0x00, 0x71, 0x00, 0x01, 0xaf, 0x9a}

	// In a line of the project, and in an area and line that it does not have.
	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(1, 1, 20), Product: "ZN1IO-4IAD",
		Name: "quad", Serial: &serial, AddressLoaded: true}); err != nil {
		t.Fatal(err)
	}

	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(2, 3, 4), Product: products[0].ID}); err != nil {
		t.Fatal(err)
	}

	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(1, 1, 2), Product: "ZN1IO-4IAD"}); err == nil {
		t.Error("1.1.2 is taken, but added")
	}

	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(1, 1, 21), Product: "EK-CG2-TP"}); err == nil {
		t.Error("A product that is not in the project was added")
	}

	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	p, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}

	if len(p.Devices) != 4 {
		t.Fatalf("%d devices", len(p.Devices))
	}

	d := p.Device(cemi.NewIndividualAddr3(1, 1, 20))
	if d == nil || d.Name != "quad" || d.Serial == nil || *d.Serial != serial || d.ProgramRef != products[0].Programs[0] {
		t.Fatalf("Device %+v", d)
	}

	if _, err := d.Download(Full); err != nil {
		t.Error(err)
	}

	if p.Device(cemi.NewIndividualAddr3(2, 3, 4)) == nil {
		t.Error("No 2.3.4")
	}

	// The files that were not changed are the same; the manufacturer data is as it came.
	before, after := files(t, original), files(t, data)

	for name, b := range before {
		if name != "P-0315/0.xml" && name != "P-0315/project.xml" && !bytes.Equal(after[name], b) {
			t.Errorf("%s changed", name)
		}
	}

	// Data that is in the form of the project already comes through unchanged, without the
	// signature of the product database.
	for name, b := range files(t, product) {
		switch {
		case name == "M-0071.signature":
			if after[name] != nil {
				t.Error("The signature of the product database was copied")
			}
		case name != "knx_master.xml" && !bytes.Equal(after[name], b):
			t.Errorf("%s is not as in the product database", name)
		}
	}

	if !bytes.Equal(after["knx_master.xml"], before["knx_master.xml"]) {
		t.Error("knx_master.xml of the product database replaced that of the project")
	}

	zero := string(after["P-0315/0.xml"])
	for _, s := range []string{`<Area Id="P-0315-0_A-3" Address="2" Puid="`, `<Line Id="P-0315-0_L-4" Address="3"`,
		`<DeviceInstance Id="P-0315-0_DI-3" Address="20" Name="quad"`, `SerialNumber="AHEAAa+a" IndividualAddressLoaded="true"`,
		"\r\n                <DeviceInstance Id=\"P-0315-0_DI-4\" Address=\"4\"",
		"Puid=\"", "\">\r\n                  <Security />\r\n                </DeviceInstance>"} {
		if !strings.Contains(zero, s) {
			t.Errorf("0.xml has no %q", s)
		}
	}

	// The Puids are new, and project.xml has the last one.
	if last := e.lastPuid(); !strings.Contains(string(after["P-0315/project.xml"]), `LastUsedPuid="`+strconv.Itoa(last)+`"`) ||
		strings.Count(zero, `Puid="`+strconv.Itoa(last)+`"`) != 1 {
		t.Errorf("LastUsedPuid is not %d", last)
	}
}

// TestEditMerge imports manufacturer data that the project has: nothing is added.
func TestEditMerge(t *testing.T) {
	original := readFile(t, realtinyknx)

	e, err := EditBytes(original)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.ImportBytes(knxprod(t, original, "M-00C5")); err != nil {
		t.Fatal(err)
	}

	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	before, after := files(t, original), files(t, data)

	if len(before) != len(after) {
		t.Errorf("%d files, %d before", len(after), len(before))
	}

	for _, name := range []string{"M-00C5/Hardware.xml", "M-00C5/Catalog.xml"} {
		if !bytes.Equal(before[name], after[name]) {
			t.Errorf("%s changed", name)
		}
	}
}

func TestMergeElem(t *testing.T) {
	dst, _ := parseXML([]byte("<KNX>\r\n  <Hardware>\r\n    <H Id=\"1\">\r\n      <P Id=\"a\" />\r\n    </H>\r\n  </Hardware>\r\n</KNX>"))
	src, _ := parseXML([]byte("<KNX>\r\n  <Hardware>\r\n    <H Id=\"1\">\r\n      <P Id=\"b\" />\r\n    </H>\r\n    <H Id=\"2\" />\r\n  </Hardware>\r\n</KNX>"))

	mergeElem(dst.root, src.root, 0)

	want := "<KNX>\r\n  <Hardware>\r\n    <H Id=\"1\">\r\n      <P Id=\"a\" />\r\n      <P Id=\"b\" />\r\n    </H>\r\n    <H Id=\"2\" />\r\n  </Hardware>\r\n</KNX>"
	if got := string(dst.bytes()); got != want {
		t.Errorf("Merged\n%s", got)
	}
}

func TestFloat16(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want uint16
	}{{0, 0}, {0.29, 0x001D}, {21.5, 0x0C33}, {-30, 0x8A24}, {-0.01, 0x87FF}, {-20.48, 0x8000}, {670760.96, 0x7FFF}} {
		if got := float16(c.v); got != c.want {
			t.Errorf("%v: %04x, want %04x", c.v, got, c.want)
		}
	}
}

// TestImportConvert imports manufacturer data as a product database has it: another schema, more
// languages, CRLF in scripts and VisibleDescription of the products.
func TestImportConvert(t *testing.T) {
	project := readFile(t, tinyknx)

	hw := "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n" +
		"<KNX xmlns=\"http://knx.org/xml/project/11\" CreatedBy=\"MT\" ToolVersion=\"5.7\">\r\n" +
		"  <ManufacturerData>\r\n    <Manufacturer RefId=\"M-0071\">\r\n      <Hardware>\r\n" +
		"        <Hardware Id=\"M-0071_H-1\" Name=\"x\">\r\n          <Products>\r\n" +
		"            <Product Id=\"M-0071_H-1_P-X\" Text=\"X\" OrderNumber=\"X-1\" VisibleDescription=\"Thing\" />\r\n" +
		"          </Products>\r\n          <Hardware2Programs>\r\n" +
		"            <Hardware2Program Id=\"M-0071_H-1_HP-0001-01-0000\">\r\n" +
		"              <ApplicationProgramRef RefId=\"M-0071_A-0001-01-0000\" />\r\n" +
		"            </Hardware2Program>\r\n          </Hardware2Programs>\r\n        </Hardware>\r\n" +
		"      </Hardware>\r\n      <Languages>\r\n" +
		"        <Language Identifier=\"de-DE\">\r\n          <TranslationUnit RefId=\"M-0071_H-1_P-X\" />\r\n        </Language>\r\n" +
		"        <Language Identifier=\"en-US\">\r\n          <TranslationUnit RefId=\"M-0071_H-1_P-X\">\r\n" +
		"            <TranslationElement RefId=\"M-0071_H-1_P-X\">\r\n" +
		"              <Translation AttributeName=\"Text\" Text=\"X\" />\r\n" +
		"              <Translation AttributeName=\"VisibleDescription\" Text=\"Thing\" />\r\n" +
		"            </TranslationElement>\r\n          </TranslationUnit>\r\n        </Language>\r\n" +
		"      </Languages>\r\n    </Manufacturer>\r\n  </ManufacturerData>\r\n</KNX>"
	app := "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n" +
		"<KNX xmlns=\"http://knx.org/xml/project/11\" CreatedBy=\"MT\" ToolVersion=\"5.7\">\r\n" +
		"  <Script>a = 1;\r\nb = 2;</Script>\r\n</KNX>"

	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range map[string]string{"M-0071.signature": "sig", "M-0071/Hardware.xml": hw,
		"M-0071/M-0071_A-0001-01-0000.xml": app, "knx_master.xml": "<KNX />"} {
		w, _ := z.Create(name)
		w.Write([]byte(data))
	}
	z.Close()

	e, err := EditBytes(project)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.ImportBytes(b.Bytes()); err != nil {
		t.Fatal(err)
	}

	data, err := e.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	after := files(t, data)
	root := regexp.MustCompile(`<KNX [^>]*>`).Find(after["P-0315/0.xml"])

	got := string(after["M-0071/Hardware.xml"])
	for _, s := range []string{string(root), `OrderNumber="X-1" />`, `<Translation AttributeName="Text" Text="X" />` + "\r\n            </TranslationElement>"} {
		if !strings.Contains(got, s) {
			t.Errorf("Hardware.xml has no %q:\n%s", s, got)
		}
	}

	for _, s := range []string{"project/11", "de-DE", "VisibleDescription"} {
		if strings.Contains(got, s) {
			t.Errorf("Hardware.xml has %q", s)
		}
	}

	if got := string(after["M-0071/M-0071_A-0001-01-0000.xml"]); !strings.Contains(got, "<Script>a = 1;\nb = 2;</Script>\r\n</KNX>") ||
		!strings.Contains(got, string(root)) {
		t.Errorf("Application:\n%q", got)
	}

	if after["M-0071.signature"] != nil {
		t.Error("The signature of the product database was copied")
	}
}

// TestEditMergeProduct imports a product of a manufacturer that the project has: its hardware is
// merged into the project's and the product can be added.
func TestEditMergeProduct(t *testing.T) {
	const quadPlus = "../../knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod"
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

	products, err := e.Products()
	if err != nil {
		t.Fatal(err)
	}

	var quad, plus bool
	for _, p := range products {
		quad = quad || p.OrderNumber == "ZN1IO-2D4IAD" || strings.HasPrefix(p.ID, "M-0071_H-4211")
		plus = plus || p.OrderNumber == "ZIO-QUADP"
	}

	if !quad || !plus {
		t.Fatalf("products %v: want both QUAD devices", products)
	}

	if _, err := e.AddDevice(NewDevice{Address: cemi.NewIndividualAddr3(1, 4, 5), Product: "ZIO-QUADP"}); err != nil {
		t.Fatal(err)
	}
}
