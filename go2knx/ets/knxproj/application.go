package knxproj

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// An Application is an application program of a product database.
type Application struct {
	ID      string
	Name    string
	Number  uint16 // ApplicationNumber
	Version uint8  // ApplicationVersion

	// Mask is the mask version (MV-07B0 → 0x07B0) and MaskID its ID in knx_master.xml.
	Mask   uint16
	MaskID string

	// Style is the LoadProcedureStyle: MergedProcedure, DefaultProcedure or ProductProcedure.
	Style string

	manufacturer uint16
	x            xApplication

	params        map[string]*xParameter    // by ID, those of unions too
	paramRefs     map[string]*xParameterRef // by ID
	types         map[string]*xParameterType
	objRefs       map[string]*xComObject // ComObjectRefs by ID
	objects       map[string]*xComObject // ComObjects by ID
	refCount      map[string]int         // ParameterRefRefs of each ParameterRef in Dynamic
	channelOf     map[string]string      // ComObjectRef ID → the one Channel it is in, if one
	objectRefRefs int                    // ComObjectRefRefs in Dynamic
}

// Manufacturer returns the manufacturer ID of the application (M-00FA → 0x00FA).
func (a *Application) Manufacturer() uint16 { return a.manufacturer }

// ProgramVersion returns PID_PROG_VERSION as ETS writes it: manufacturer, application number and
// version.
func (a *Application) ProgramVersion() [5]byte {
	return [5]byte{byte(a.manufacturer >> 8), byte(a.manufacturer), byte(a.Number >> 8), byte(a.Number), a.Version}
}

// Application returns the application program of the device, or an error if it has none.
func (d *Device) Application() (*Application, error) {
	if d.ProgramRef == "" {
		return nil, fmt.Errorf("knxproj: device %s has no application program", d)
	}

	a, err := d.project.application(d.ProgramRef)
	if err != nil {
		return nil, fmt.Errorf("knxproj: device %s: %w", d, err)
	}

	return a, nil
}

// application returns the application program of a Hardware2Program.
func (p *Project) application(program string) (*Application, error) {
	manufacturer, _, _ := strings.Cut(program, "_")

	if !p.hwFiles[manufacturer] {
		if err := p.readHardware(manufacturer); err != nil {
			return nil, err
		}
	}

	id, ok := p.h2p[program]
	if !ok {
		return nil, fmt.Errorf("%s is not in %s/Hardware.xml", program, manufacturer)
	}

	if a, ok := p.apps[id]; ok {
		return a, nil
	}

	a, err := p.readApplication(manufacturer, id)
	if err != nil {
		return nil, err
	}

	p.apps[id] = a

	return a, nil
}

func (p *Project) readHardware(manufacturer string) error {
	var x struct {
		Manufacturers []struct {
			Hardware []struct {
				Programs []struct {
					ID   string `xml:"Id,attr"`
					Apps []struct {
						RefID string `xml:"RefId,attr"`
					} `xml:"ApplicationProgramRef"`
				} `xml:"Hardware2Programs>Hardware2Program"`
			} `xml:"Hardware>Hardware"`
		} `xml:"ManufacturerData>Manufacturer"`
	}

	if err := p.decode(manufacturer+"/Hardware.xml", &x); err != nil {
		return err
	}

	for _, m := range x.Manufacturers {
		for _, h := range m.Hardware {
			for _, hp := range h.Programs {
				if len(hp.Apps) > 0 {
					p.h2p[hp.ID] = hp.Apps[0].RefID
				}
			}
		}
	}

	p.hwFiles[manufacturer] = true

	return nil
}

func (p *Project) readApplication(manufacturer, id string) (*Application, error) {
	var x struct {
		Programs []xApplication `xml:"ManufacturerData>Manufacturer>ApplicationPrograms>ApplicationProgram"`
	}

	if err := p.decode(manufacturer+"/"+id+".xml", &x); err != nil {
		return nil, err
	}

	for _, xa := range x.Programs {
		if xa.ID != id {
			continue
		}

		a := &Application{ID: id, Name: xa.Name, MaskID: xa.MaskVersion, Style: xa.LoadProcedureStyle, x: xa}

		m, err := strconv.ParseUint(strings.TrimPrefix(manufacturer, "M-"), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("knxproj: bad manufacturer %s", manufacturer)
		}

		a.manufacturer = uint16(m)

		if a.Number, err = parseUint16(xa.ApplicationNumber); err != nil {
			return nil, fmt.Errorf("knxproj: %s: ApplicationNumber %q", id, xa.ApplicationNumber)
		}

		v, err := strconv.ParseUint(xa.ApplicationVersion, 10, 8)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: ApplicationVersion %q", id, xa.ApplicationVersion)
		}

		a.Version = uint8(v)

		mask, err := strconv.ParseUint(strings.TrimPrefix(xa.MaskVersion, "MV-"), 16, 16)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: MaskVersion %q", id, xa.MaskVersion)
		}

		a.Mask = uint16(mask)

		return a, nil
	}

	return nil, fmt.Errorf("knxproj: %s is not in its file", id)
}

func parseUint16(s string) (uint16, error) {
	v, err := strconv.ParseUint(s, 10, 16)
	return uint16(v), err
}

// A maskVersion is a mask version of knx_master.xml with its load procedures.
type maskVersion struct {
	ID              string     `xml:"Id,attr"`
	ManagementModel string     `xml:"ManagementModel,attr"`
	Procedures      []xProcLst `xml:"HawkConfigurationData>Procedures>Procedure"`
	Features        []struct {
		Name  string `xml:"Name,attr"`
		Value string `xml:"Value,attr"`
	} `xml:"HawkConfigurationData>Features>Feature"`
}

// feature returns the value of a feature of the mask version.
func (m *maskVersion) feature(name string) string {
	for _, f := range m.Features {
		if f.Name == name {
			return f.Value
		}
	}

	return ""
}

type xProcLst struct {
	Type    string  `xml:"ProcedureType,attr"`
	SubType string  `xml:"ProcedureSubType,attr"`
	Steps   []xStep `xml:",any"`
}

// An xStep is an LdCtrl… element, kept with all its attributes.
type xStep struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
}

func (s xStep) attr(name string) (string, bool) {
	for _, a := range s.Attrs {
		if a.Name.Local == name {
			return a.Value, true
		}
	}

	return "", false
}

// mask returns a mask version of knx_master.xml.
func (p *Project) mask(id string) (*maskVersion, error) {
	if m, ok := p.masks[id]; ok {
		return m, nil
	}

	r, err := p.open("knx_master.xml")
	if err != nil {
		return nil, err
	}
	defer r.Close()

	dec := xml.NewDecoder(r)

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("knxproj: mask version %s is not in knx_master.xml", id)
		}

		if err != nil {
			return nil, fmt.Errorf("knxproj: knx_master.xml: %w", err)
		}

		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "MaskVersion" {
			continue
		}

		var m maskVersion
		if err := dec.DecodeElement(&m, &start); err != nil {
			return nil, fmt.Errorf("knxproj: knx_master.xml: %w", err)
		}

		if m.ID == id {
			p.masks[id] = &m
			return &m, nil
		}
	}
}

// The parts of an application program that are read.
type xApplication struct {
	ID                 string `xml:"Id,attr"`
	Name               string `xml:"Name,attr"`
	ApplicationNumber  string `xml:"ApplicationNumber,attr"`
	ApplicationVersion string `xml:"ApplicationVersion,attr"`
	MaskVersion        string `xml:"MaskVersion,attr"`
	LoadProcedureStyle string `xml:"LoadProcedureStyle,attr"`
	PeiType            uint8  `xml:"PeiType,attr"`

	Static struct {
		RelativeSegments []xRelativeSegment `xml:"Code>RelativeSegment"`
		AbsoluteSegments []xAbsoluteSegment `xml:"Code>AbsoluteSegment"`
		ParameterTypes   []xParameterType   `xml:"ParameterTypes>ParameterType"`
		Parameters       []xParameter       `xml:"Parameters>Parameter"`
		Unions           []xUnion           `xml:"Parameters>Union"`
		ParameterRefs    []xParameterRef    `xml:"ParameterRefs>ParameterRef"`
		ComObjectTable   struct {
			xTable
			ComObjects []xComObject `xml:"ComObject"`
		} `xml:"ComObjectTable"`
		ComObjectRefs    []xComObject     `xml:"ComObjectRefs>ComObjectRef"`
		Calculations     []xCalculation   `xml:"ParameterCalculations>ParameterCalculation"`
		AddressTable     xTable           `xml:"AddressTable"`
		AssociationTable xTable           `xml:"AssociationTable"`
		Procedures       []xLoadProcedure `xml:"LoadProcedures>LoadProcedure"`
		Options          struct {
			TextParameterEncoding          string `xml:"TextParameterEncoding,attr"`
			SupportsExtendedMemoryServices bool   `xml:"SupportsExtendedMemoryServices,attr"`
			DownloadInvisibleParameters    string `xml:"DownloadInvisibleParameters,attr"`
		} `xml:"Options"`
	} `xml:"Static"`

	// Dynamic decides which parameters and group object references are in use.
	Dynamic xNode `xml:"Dynamic"`
}

type xAbsoluteSegment struct {
	ID      string `xml:"Id,attr"`
	Address uint16 `xml:"Address,attr"`
	Size    uint32 `xml:"Size,attr"`
	Data    string `xml:"Data"`
}

// An xTable is where a table of a System 7 device is: a segment and an offset in it.
type xTable struct {
	CodeSegment string `xml:"CodeSegment,attr"`
	Offset      uint32 `xml:"Offset,attr"`
	MaxEntries  int    `xml:"MaxEntries,attr"`
}

// An xUnion is memory that several parameters share; one of them is written.
type xUnion struct {
	SizeInBit  int `xml:"SizeInBit,attr"`
	Memory     *xMemory
	Parameters []xParameter `xml:"Parameter"`
}

// An xNode is an element of the Dynamic section, kept generic.
type xNode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Children []xNode    `xml:",any"`
}

func (n *xNode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}

	return ""
}

type xRelativeSegment struct {
	ID               string `xml:"Id,attr"`
	Size             uint32 `xml:"Size,attr"`
	LoadStateMachine uint8  `xml:"LoadStateMachine,attr"`
	Data             string `xml:"Data"`
	Mask             string `xml:"Mask"`
}

type xParameterType struct {
	ID          string       `xml:"Id,attr"`
	Number      *xTypeNumber `xml:"TypeNumber"`
	Restriction *struct {
		Base         string `xml:"Base,attr"`
		SizeInBit    int    `xml:"SizeInBit,attr"`
		Enumerations []struct {
			Text        string `xml:"Text,attr"`
			Value       string `xml:"Value,attr"`
			BinaryValue string `xml:"BinaryValue,attr"`
		} `xml:"Enumeration"`
	} `xml:"TypeRestriction"`
	Text *struct {
		SizeInBit int `xml:"SizeInBit,attr"`
	} `xml:"TypeText"`
	Float *struct {
		Encoding string `xml:"Encoding,attr"`
		Min      string `xml:"minInclusive,attr"`
		Max      string `xml:"maxInclusive,attr"`
	} `xml:"TypeFloat"`
	Time *struct {
		SizeInBit int    `xml:"SizeInBit,attr"`
		Unit      string `xml:"Unit,attr"`
		Min       string `xml:"minInclusive,attr"`
		Max       string `xml:"maxInclusive,attr"`
	} `xml:"TypeTime"`
	None *struct{} `xml:"TypeNone"`
}

type xTypeNumber struct {
	SizeInBit int    `xml:"SizeInBit,attr"`
	Type      string `xml:"Type,attr"`
	Min       string `xml:"minInclusive,attr"`
	Max       string `xml:"maxInclusive,attr"`
}

type xParameter struct {
	ID       string `xml:"Id,attr"`
	Name     string `xml:"Name,attr"`
	Text     string `xml:"Text,attr"`
	Access   string `xml:"Access,attr"`
	Type     string `xml:"ParameterType,attr"`
	Value    string `xml:"Value,attr"`
	Memory   *xMemory
	Property *xProperty `xml:"Property"`

	// In a union: the place in it, and whether it is written when no member is in use.
	Offset                uint32 `xml:"Offset,attr"`
	BitOffset             uint32 `xml:"BitOffset,attr"`
	DefaultUnionParameter bool   `xml:"DefaultUnionParameter,attr"`
}

type xMemory struct {
	CodeSegment string `xml:"CodeSegment,attr"`
	Offset      uint32 `xml:"Offset,attr"`
	BitOffset   uint32 `xml:"BitOffset,attr"`
}

// An xProperty is where a parameter is kept in a property of an interface object.
type xProperty struct {
	Object    uint8  `xml:"ObjectIndex,attr"`
	ID        uint8  `xml:"PropertyId,attr"`
	Offset    uint32 `xml:"Offset,attr"`
	BitOffset uint32 `xml:"BitOffset,attr"`
}

type xParameterRef struct {
	ID     string  `xml:"Id,attr"`
	RefID  string  `xml:"RefId,attr"`
	Value  *string `xml:"Value,attr"`
	Text   *string `xml:"Text,attr"`
	Access string  `xml:"Access,attr"`
}

// An xCalculation is a ParameterCalculation: a script that ETS runs when one of its L-parameters
// changes, to set its R-parameters.
type xCalculation struct {
	ID       string `xml:"Id,attr"`
	Name     string `xml:"Name,attr"`
	Language string `xml:"Language,attr"`
	L        []struct {
		RefID string `xml:"RefId,attr"`
	} `xml:"LParameters>ParameterRefRef"`
	R []struct {
		RefID string `xml:"RefId,attr"`
	} `xml:"RParameters>ParameterRefRef"`
}

// An xComObject is a ComObject or a ComObjectRef, which can override its attributes.
type xComObject struct {
	ID     string     `xml:"Id,attr"`
	RefID  string     `xml:"RefId,attr"`
	Number int        `xml:"Number,attr"`
	Attrs  []xml.Attr `xml:",any,attr"`
}

func (o *xComObject) attr(name string) string {
	for _, a := range o.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}

	return ""
}

type xLoadProcedure struct {
	MergeID int     `xml:"MergeId,attr"`
	Steps   []xStep `xml:",any"`
}

// ObjectName returns the text of a group object of the application, by its number.
func (a *Application) ObjectName(number int) string {
	for i := range a.x.Static.ComObjectTable.ComObjects {
		if o := &a.x.Static.ComObjectTable.ComObjects[i]; o.Number == number {
			if t := o.attr("Text"); t != "" {
				return t
			}

			return o.attr("Name")
		}
	}

	return ""
}
