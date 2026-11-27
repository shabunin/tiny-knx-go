package product

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shabunin/tiny-knx-go/device"
)

// Namespace is the schema of the written XML: version 20, which ETS 5.7 and ETS 6 import and
// convert (OpenKNXproducer writes it too).
const Namespace = "http://knx.org/xml/project/20"

// Sizes of the group objects by DPT main number.
var objectSizes = map[string]string{
	"1":  "1 Bit",
	"2":  "2 Bit",
	"3":  "4 Bit",
	"5":  "1 Byte",
	"6":  "1 Byte",
	"7":  "2 Bytes",
	"8":  "2 Bytes",
	"9":  "2 Bytes",
	"12": "4 Bytes",
	"13": "4 Bytes",
	"14": "4 Bytes",
	"17": "1 Byte",
	"20": "1 Byte",
}

func mainType(dpt string) string {
	main, _, _ := strings.Cut(dpt, ".")
	return main
}

// The IDs follow the scheme of ETS: M-00FA_A-<application>-<version>-0000 for the application,
// with the parts below it appended. 0000 is the fingerprint, which signing replaces with one of
// the application's hash (ApplicationProgramHasher of ETS), as in M-00FA_A-7401-10-E0B2.

// AppID returns the ID of the application program, before signing.
func (p *Product) AppID() string {
	return fmt.Sprintf("M-%04X_A-%04X-%02X-0000", Manufacturer, p.Application, p.Version)
}

func (p *Product) hardwareID() string {
	return fmt.Sprintf("M-%04X_H-%04X-1", Manufacturer, p.Application)
}

func (p *Product) productID() string { return p.hardwareID() + "_P-" + p.OrderNumber }

func (p *Product) h2pID() string {
	return fmt.Sprintf("%s_HP-%04X-%02X-0000", p.hardwareID(), p.Application, p.Version)
}

// WriteXML writes the product database as one file, for OpenKNXproducer on a computer with ETS:
//
//	OpenKNXproducer knxprod -o product.knxprod product.xml
func (p *Product) WriteXML(w io.Writer) error {
	if err := p.Check(); err != nil {
		return err
	}

	m := manufacturer(catalog(p), elem("ApplicationPrograms").add(p.application()), elem("Hardware").add(p.hardware()))

	return writeDoc(w, m)
}

// WriteFiles writes the manufacturer folder of a .knxprod into dir: M-00FA/Catalog.xml,
// M-00FA/Hardware.xml and a file for each application program, named by its ID. knxprod-sign.ps1
// signs it with the installed ETS and packs it with knx_master.xml.
func WriteFiles(dir string, products ...*Product) error {
	files, err := databaseFiles(products)
	if err != nil {
		return err
	}

	for _, f := range files {
		name := filepath.Join(dir, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}

		if err := os.WriteFile(name, f.data, 0o644); err != nil {
			return err
		}
	}

	return nil
}

// WriteZip writes the product database unsigned, with master as knx_master.xml (if not nil):
// what knxproj.Editor imports, which does not check signatures. ETS needs it signed.
func WriteZip(w io.Writer, master []byte, products ...*Product) error {
	files, err := databaseFiles(products)
	if err != nil {
		return err
	}

	if master != nil {
		files = append([]file{{"knx_master.xml", master}}, files...)
	}

	z := zip.NewWriter(w)

	for _, f := range files {
		fw, err := z.Create(f.name)
		if err != nil {
			return err
		}

		if _, err := fw.Write(f.data); err != nil {
			return err
		}
	}

	return z.Close()
}

type file struct {
	name string // with slashes
	data []byte
}

// databaseFiles returns the files of the manufacturer folder.
func databaseFiles(products []*Product) ([]file, error) {
	folder := fmt.Sprintf("M-%04X/", Manufacturer)
	hardware := elem("Hardware")

	var files []file

	add := func(name string, m *element) error {
		var b bytes.Buffer
		if err := writeDoc(&b, m); err != nil {
			return err
		}

		files = append(files, file{folder + name, b.Bytes()})

		return nil
	}

	for _, p := range products {
		if err := p.Check(); err != nil {
			return nil, err
		}

		if err := add(p.AppID()+".xml", manufacturer(elem("ApplicationPrograms").add(p.application()))); err != nil {
			return nil, err
		}

		hardware.add(p.hardware())
	}

	if err := add("Hardware.xml", manufacturer(hardware)); err != nil {
		return nil, err
	}

	if err := add("Catalog.xml", manufacturer(catalog(products...))); err != nil {
		return nil, err
	}

	return files, nil
}

func writeDoc(w io.Writer, m *element) error {
	var b bytes.Buffer

	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	elem("KNX", "xmlns", Namespace, "CreatedBy", "tiny-knx-go", "ToolVersion", "1.0").add(elem("ManufacturerData").add(m)).write(&b, 0)

	_, err := w.Write(b.Bytes())

	return err
}

func manufacturer(content ...*element) *element {
	return elem("Manufacturer", "RefId", fmt.Sprintf("M-%04X", Manufacturer)).add(content...)
}

func catalog(products ...*Product) *element {
	section := elem("CatalogSection", "Id", fmt.Sprintf("M-%04X_CS-1", Manufacturer), "Name", "tiny-knx-go", "Number", "1",
		"DefaultLanguage", "en-US")

	for _, p := range products {
		section.add(elem("CatalogItem", "Id", p.h2pID()+"_CI-"+p.OrderNumber+"-1", "Name", p.Name, "Number", "1",
			"ProductRefId", p.productID(), "Hardware2ProgramRefId", p.h2pID(), "DefaultLanguage", "en-US"))
	}

	return elem("Catalog").add(section)
}

func (p *Product) hardware() *element {
	return elem("Hardware", "Id", p.hardwareID(), "Name", p.Name, "SerialNumber", fmt.Sprintf("%04X", p.Application),
		"VersionNumber", "1", "BusCurrent", "10", "HasIndividualAddress", "true", "HasApplicationProgram", "true").add(
		elem("Products").add(
			elem("Product", "Id", p.productID(), "Text", p.Name, "OrderNumber", p.OrderNumber, "IsRailMounted", "false",
				"DefaultLanguage", "en-US").add(elem("RegistrationInfo", "RegistrationStatus", "Registered"))),
		elem("Hardware2Programs").add(
			elem("Hardware2Program", "Id", p.h2pID(), "MediumTypes", "MT-0").add(
				elem("ApplicationProgramRef", "RefId", p.AppID()),
				elem("RegistrationInfo", "RegistrationStatus", "Registered", "RegistrationNumber", fmt.Sprintf("0001/1%d", p.Version)))))
}

// application returns the ApplicationProgram element.
func (p *Product) application() *element {
	id := p.AppID()
	segment := id + "_RS-04-00000"
	size := strconv.Itoa(p.ParamSize())

	typeID := func(t *Type) string { return id + "_PT-" + t.Name }
	paramID := func(i int) string { return fmt.Sprintf("%s_P-%d", id, i+1) }
	refID := func(i int) string { return fmt.Sprintf("%s_R-%d", paramID(i), i+1) }
	objectID := func(o *Object) string { return fmt.Sprintf("%s_O-%d", id, o.Number) }
	objectRefID := func(o *Object) string { return fmt.Sprintf("%s_R-%d", objectID(o), o.Number) }

	index := map[*Param]int{}
	for i, param := range p.params {
		index[param] = i
	}

	types := elem("ParameterTypes")
	for _, t := range p.types {
		pt := elem("ParameterType", "Id", typeID(t), "Name", t.Name)

		if len(t.Options) > 0 {
			r := elem("TypeRestriction", "Base", "Value", "SizeInBit", strconv.Itoa(t.Bits))
			for _, o := range t.Options {
				r.add(elem("Enumeration", "Text", o.Text, "Value", strconv.Itoa(o.Value), "Id", fmt.Sprintf("%s_EN-%d", typeID(t), o.Value)))
			}

			pt.add(r)
		} else {
			pt.add(elem("TypeNumber", "SizeInBit", strconv.Itoa(t.Bits), "Type", "unsignedInt",
				"minInclusive", strconv.Itoa(t.Min), "maxInclusive", strconv.Itoa(t.Max)))
		}

		types.add(pt)
	}

	params := elem("Parameters")
	refs := elem("ParameterRefs")

	for i, param := range p.params {
		params.add(elem("Parameter", "Id", paramID(i), "Name", param.Name, "ParameterType", typeID(param.Type), "Text", param.Text,
			"Value", strconv.Itoa(param.Default)).add(
			elem("Memory", "CodeSegment", segment, "Offset", strconv.Itoa(param.Offset), "BitOffset", strconv.Itoa(param.Bit))))
		refs.add(elem("ParameterRef", "Id", refID(i), "RefId", paramID(i)))
	}

	objects := elem("ComObjectTable")
	objectRefs := elem("ComObjectRefs")

	for _, o := range p.objects {
		objects.add(elem("ComObject", "Id", objectID(o), "Name", o.Name, "Text", o.Name, "Number", strconv.Itoa(o.Number),
			"FunctionText", o.Function, "ObjectSize", objectSizes[mainType(o.DPT)],
			"ReadFlag", flag(o.Flags, device.FlagRead), "WriteFlag", flag(o.Flags, device.FlagWrite),
			"CommunicationFlag", flag(o.Flags, device.FlagCommunicate), "TransmitFlag", flag(o.Flags, device.FlagTransmit),
			"UpdateFlag", flag(o.Flags, device.FlagUpdate), "ReadOnInitFlag", flag(o.Flags, device.FlagInit),
			"DatapointType", dpst(o.DPT)))
		objectRefs.add(elem("ComObjectRef", "Id", objectRefID(o), "RefId", objectID(o)))
	}

	// The Dynamic section: pages with their parameters and objects, a choose for each When.
	blocks := 0

	var content func(e *element, items []any)
	content = func(e *element, items []any) {
		for _, it := range items {
			switch it := it.(type) {
			case *Param:
				e.add(elem("ParameterRefRef", "RefId", refID(index[it])))
			case *Object:
				e.add(elem("ComObjectRefRef", "RefId", objectRefID(it)))
			case *When:
				values := make([]string, len(it.Values))
				for i, v := range it.Values {
					values[i] = strconv.Itoa(v)
				}

				w := elem("when", "test", strings.Join(values, " "))
				content(w, it.Block.items)
				e.add(elem("choose", "ParamRefId", refID(index[it.Param])).add(w))
			}
		}
	}

	page := func(b *Block) *element {
		blocks++
		e := elem("ParameterBlock", "Id", fmt.Sprintf("%s_PB-%d", id, blocks), "Name", fmt.Sprintf("Page%d", blocks), "Text", b.Text)
		content(e, b.items)

		return e
	}

	dynamic := elem("Dynamic")

	independent := elem("ChannelIndependentBlock")
	for _, b := range p.pages {
		independent.add(page(b))
	}

	dynamic.add(independent)

	for _, ch := range p.channels {
		c := elem("Channel", "Id", fmt.Sprintf("%s_CH-%d", id, ch.Number), "Name", fmt.Sprintf("Channel%d", ch.Number),
			"Text", ch.Text, "Number", strconv.Itoa(ch.Number))
		for _, b := range ch.Pages {
			c.add(page(b))
		}

		dynamic.add(c)
	}

	static := elem("Static").add(
		elem("Code").add(elem("RelativeSegment", "Id", segment, "Name", "Parameters", "Offset", "0", "Size", size, "LoadStateMachine", "4")),
		types, params, refs, objects, objectRefs,
		elem("AddressTable", "MaxEntries", "65000"),
		elem("AssociationTable", "MaxEntries", "65000"),
		elem("LoadProcedures").add(
			elem("LoadProcedure", "MergeId", "2").add(
				elem("LdCtrlRelSegment", "AppliesTo", "full", "LsmIdx", "4", "Size", size, "Mode", "0", "Fill", "0")),
			elem("LoadProcedure", "MergeId", "4").add(
				elem("LdCtrlWriteRelMem", "ObjIdx", "4", "Offset", "0", "Size", size, "Verify", "true"))),
		elem("Options"))

	return elem("ApplicationProgram", "Id", id, "ApplicationNumber", strconv.Itoa(int(p.Application)),
		"ApplicationVersion", strconv.Itoa(int(p.Version)), "ProgramType", "ApplicationProgram", "MaskVersion", "MV-07B0",
		"Name", p.Name, "LoadProcedureStyle", "MergedProcedure", "PeiType", "0", "DefaultLanguage", "en-US",
		"DynamicTableManagement", "false", "Linkable", "false", "MinEtsVersion", "4.0").add(static, dynamic)
}

func flag(flags, f device.Flags) string {
	if flags&f != 0 {
		return "Enabled"
	}

	return "Disabled"
}

// dpst converts "9.001" to the datapoint subtype ID "DPST-9-1", and "9" to "DPT-9".
func dpst(dpt string) string {
	main, sub, ok := strings.Cut(dpt, ".")
	if !ok {
		return "DPT-" + main
	}

	sub = strings.TrimLeft(sub, "0")
	if sub == "" {
		sub = "0"
	}

	return "DPST-" + main + "-" + sub
}

// An element is an XML element with attributes in order, written with two spaces per level.
type element struct {
	name     string
	attrs    []string // name, value, …
	children []*element
}

func elem(name string, attrs ...string) *element {
	return &element{name: name, attrs: attrs}
}

func (e *element) add(children ...*element) *element {
	e.children = append(e.children, children...)
	return e
}

func (e *element) write(b *bytes.Buffer, depth int) {
	indent := strings.Repeat("  ", depth)

	b.WriteString(indent + "<" + e.name)

	for i := 0; i+1 < len(e.attrs); i += 2 {
		b.WriteString(" " + e.attrs[i] + `="`)
		_ = xml.EscapeText(b, []byte(e.attrs[i+1]))
		b.WriteString(`"`)
	}

	if len(e.children) == 0 {
		b.WriteString(" />\n")
		return
	}

	b.WriteString(">\n")

	for _, c := range e.children {
		c.write(b, depth+1)
	}

	b.WriteString(indent + "</" + e.name + ">\n")
}
