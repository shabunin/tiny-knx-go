// Package knxproj reads ETS project archives (.knxproj) and computes what ETS downloads into a
// device: its tables, its parameters and the steps of the load procedure, so that a device can be
// programmed without ETS (load.Download). An Editor changes a project: it imports product
// databases and adds devices.
//
// A project archive is a zip file with the project (P-xxxx/0.xml), the product databases of the
// manufacturers whose devices it uses (M-xxxx/Hardware.xml and an XML file per application
// program) and the mask versions with their load procedures (knx_master.xml). Password-protected
// projects, whose project folder is itself an encrypted zip, are not supported.
//
// Only System B devices (mask version 07B0) are computed: relative segments, parameters in memory,
// and the merged load procedure of the mask version. Parameters in unions, parameters in
// properties and absolute segments (System 1 and 7) are rejected.
package knxproj

import (
	"archive/zip"
	"bufio"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
)

// ErrProtected is returned by Open for a password-protected project.
var ErrProtected = errors.New("knxproj: the project is password-protected")

// maxFile limits the size of one decompressed file of the archive.
const maxFile = 256 << 20

// A Project is an opened project archive.
type Project struct {
	Name string

	// Key is the BCU key of the installation that ETS authorizes with (0xFFFFFFFF by default).
	Key uint32

	Devices []*Device

	// GroupAddresses maps the group addresses to their names.
	GroupAddresses map[cemi.GroupAddr]string

	files   map[string]*zip.File
	closer  io.Closer
	apps    map[string]*Application
	masks   map[string]*maskVersion
	h2p     map[string]string // Hardware2Program ID → application program ID
	hwFiles map[string]bool   // manufacturers whose Hardware.xml was read
}

// A Device is a device instance of the project.
type Device struct {
	// Address is the individual address; HasAddress is false for a device without one.
	Address    cemi.IndividualAddr
	HasAddress bool

	Name string

	// Serial is the serial number that ETS learned, or nil.
	Serial *apdu.SerialNumber

	ProductRef string
	ProgramRef string // Hardware2ProgramRefId

	project *Project
	params  map[string]string // ParameterRef ID → value
	objects []objectInstance
}

type objectInstance struct {
	ref   string // ComObjectRef ID, short (O-1_R-1) or full
	links []cemi.GroupAddr
	attrs map[string]string // overridden flags, priority, size
}

// Open opens a project archive. Close it when done.
func Open(name string) (*Project, error) {
	r, err := zip.OpenReader(name)
	if err != nil {
		return nil, err
	}

	p, err := read(&r.Reader)
	if err != nil {
		r.Close()
		return nil, err
	}

	p.closer = r

	return p, nil
}

// Read reads a project archive from r, which must stay open while the project is used.
func Read(r io.ReaderAt, size int64) (*Project, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}

	return read(z)
}

// Close closes the archive.
func (p *Project) Close() error {
	if p.closer != nil {
		return p.closer.Close()
	}

	return nil
}

func read(z *zip.Reader) (*Project, error) {
	p := &Project{
		files:          make(map[string]*zip.File),
		apps:           make(map[string]*Application),
		masks:          make(map[string]*maskVersion),
		h2p:            make(map[string]string),
		hwFiles:        make(map[string]bool),
		GroupAddresses: make(map[cemi.GroupAddr]string),
		Key:            0xFFFFFFFF,
	}

	var project string

	for _, f := range z.File {
		name := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(f.Name, "\\", "/")), "/")
		p.files[name] = f

		dir, base := path.Split(name)
		switch {
		case dir == "" && strings.HasPrefix(base, "P-") && strings.HasSuffix(base, ".zip"):
			return nil, ErrProtected
		case strings.HasPrefix(dir, "P-") && (base == "0.xml" || base == "project.xml") && strings.Count(dir, "/") == 1:
			if base == "0.xml" || project == "" {
				project = name
			}
		}
	}

	if project == "" || !strings.HasSuffix(project, "/0.xml") {
		return nil, errors.New("knxproj: no installation (P-xxxx/0.xml) in the archive")
	}

	var x xProjectFile
	if err := p.decode(project, &x); err != nil {
		return nil, err
	}

	if len(x.Project.Installations) == 0 {
		return nil, errors.New("knxproj: the project has no installation")
	}

	inst := x.Project.Installations[0]

	p.Name = inst.Name
	if p.Name == "" {
		p.Name = projectName(p, project)
	}

	if inst.BCUKey != "" {
		if k, err := strconv.ParseUint(inst.BCUKey, 10, 32); err == nil {
			p.Key = uint32(k)
		}
	}

	gas := make(map[string]cemi.GroupAddr)

	var walk func(rs []xGroupRange)
	walk = func(rs []xGroupRange) {
		for _, r := range rs {
			for _, g := range r.Addresses {
				ga := cemi.GroupAddr(g.Address)
				gas[g.ID] = ga
				gas[shortID(g.ID, "_GA-")] = ga
				p.GroupAddresses[ga] = g.Name
			}

			walk(r.Ranges)
		}
	}
	walk(inst.GroupRanges)

	for _, area := range inst.Areas {
		for _, line := range area.Lines {
			devices := line.Devices
			for _, s := range line.Segments {
				devices = append(devices, s.Devices...)
			}

			for _, xd := range devices {
				d, err := p.device(area.Address, line.Address, xd, gas)
				if err != nil {
					return nil, err
				}

				p.Devices = append(p.Devices, d)
			}
		}
	}

	sort.SliceStable(p.Devices, func(i, j int) bool { return p.Devices[i].Address < p.Devices[j].Address })

	return p, nil
}

// projectName takes the name from project.xml, which holds the project information.
func projectName(p *Project, zero string) string {
	var x struct {
		Project struct {
			Info struct {
				Name string `xml:"Name,attr"`
			} `xml:"ProjectInformation"`
		} `xml:"Project"`
	}

	if err := p.decode(path.Dir(zero)+"/project.xml", &x); err == nil {
		return x.Project.Info.Name
	}

	return ""
}

func (p *Project) device(area, line int, xd xDevice, gas map[string]cemi.GroupAddr) (*Device, error) {
	d := &Device{
		Name:       xd.Name,
		ProductRef: xd.ProductRefID,
		ProgramRef: xd.Hardware2ProgramRefID,
		project:    p,
		params:     make(map[string]string),
	}

	if xd.Address != "" {
		n, err := strconv.Atoi(xd.Address)
		if err != nil || area > 15 || line > 15 || n > 255 {
			return nil, fmt.Errorf("knxproj: device %s: bad address %d.%d.%s", xd.ID, area, line, xd.Address)
		}

		d.Address = cemi.NewIndividualAddr3(uint8(area), uint8(line), uint8(n))
		d.HasAddress = true
	}

	if xd.SerialNumber != "" {
		if b, err := base64.StdEncoding.DecodeString(xd.SerialNumber); err == nil && len(b) == 6 {
			d.Serial = &apdu.SerialNumber{}
			copy(d.Serial[:], b)
		}
	}

	for _, pr := range xd.Params {
		d.params[pr.RefID] = pr.Value
	}

	for _, xo := range xd.Objects {
		o := objectInstance{ref: xo.RefID, attrs: make(map[string]string)}

		ids := strings.Fields(xo.Links)
		for _, c := range xo.Send {
			ids = append(ids, c.GroupAddressRefID)
		}

		for _, c := range xo.Receive {
			ids = append(ids, c.GroupAddressRefID)
		}

		for _, id := range ids {
			ga, ok := gas[id]
			if !ok {
				ga, ok = gas[shortID(id, "_GA-")]
			}

			if !ok {
				return nil, fmt.Errorf("knxproj: device %s: unknown group address %s", d, id)
			}

			o.links = append(o.links, ga)
		}

		for _, a := range xo.Attrs {
			o.attrs[a.Name.Local] = a.Value
		}

		d.objects = append(d.objects, o)
	}

	return d, nil
}

func (d *Device) String() string {
	if d.HasAddress {
		return d.Address.String()
	}

	return "(no address)"
}

// Device returns the device with the individual address, or nil.
func (p *Project) Device(addr cemi.IndividualAddr) *Device {
	for _, d := range p.Devices {
		if d.HasAddress && d.Address == addr {
			return d
		}
	}

	return nil
}

// shortID returns the part of id from the separator on without its leading underscore:
// "P-0315-0_GA-5" → "GA-5".
func shortID(id, sep string) string {
	if i := strings.LastIndex(id, sep); i >= 0 {
		return id[i+1:]
	}

	return id
}

// open returns a reader of a file of the archive, without a byte order mark.
func (p *Project) open(name string) (io.ReadCloser, error) {
	f, ok := p.files[name]
	if !ok {
		for n, g := range p.files {
			if strings.EqualFold(n, name) {
				f, ok = g, true
				break
			}
		}
	}

	if !ok {
		return nil, fmt.Errorf("knxproj: %s is not in the archive", name)
	}

	rc, err := f.Open()
	if err != nil {
		return nil, err
	}

	br := bufio.NewReader(io.LimitReader(rc, maxFile))
	if bom, err := br.Peek(3); err == nil && string(bom) == "\xef\xbb\xbf" {
		_, _ = br.Discard(3)
	}

	return struct {
		io.Reader
		io.Closer
	}{br, rc}, nil
}

func (p *Project) decode(name string, v any) error {
	r, err := p.open(name)
	if err != nil {
		return err
	}
	defer r.Close()

	if err := xml.NewDecoder(r).Decode(v); err != nil {
		return fmt.Errorf("knxproj: %s: %w", name, err)
	}

	return nil
}

// The parts of 0.xml that are read.
type xProjectFile struct {
	Project struct {
		Installations []struct {
			Name        string        `xml:"Name,attr"`
			BCUKey      string        `xml:"BCUKey,attr"`
			Areas       []xArea       `xml:"Topology>Area"`
			GroupRanges []xGroupRange `xml:"GroupAddresses>GroupRanges>GroupRange"`
		} `xml:"Installations>Installation"`
	} `xml:"Project"`
}

type xArea struct {
	Address int     `xml:"Address,attr"`
	Lines   []xLine `xml:"Line"`
}

type xLine struct {
	Address  int       `xml:"Address,attr"`
	Devices  []xDevice `xml:"DeviceInstance"`
	Segments []struct {
		Devices []xDevice `xml:"DeviceInstance"`
	} `xml:"Segment"`
}

type xDevice struct {
	ID                    string `xml:"Id,attr"`
	Address               string `xml:"Address,attr"`
	Name                  string `xml:"Name,attr"`
	ProductRefID          string `xml:"ProductRefId,attr"`
	Hardware2ProgramRefID string `xml:"Hardware2ProgramRefId,attr"`
	SerialNumber          string `xml:"SerialNumber,attr"`
	Params                []struct {
		RefID string `xml:"RefId,attr"`
		Value string `xml:"Value,attr"`
	} `xml:"ParameterInstanceRefs>ParameterInstanceRef"`
	Objects []xObjectInstance `xml:"ComObjectInstanceRefs>ComObjectInstanceRef"`
}

type xObjectInstance struct {
	RefID   string     `xml:"RefId,attr"`
	Links   string     `xml:"Links,attr"`
	Attrs   []xml.Attr `xml:",any,attr"`
	Send    []xConnect `xml:"Connectors>Send"`
	Receive []xConnect `xml:"Connectors>Receive"`
}

type xConnect struct {
	GroupAddressRefID string `xml:"GroupAddressRefId,attr"`
}

type xGroupRange struct {
	Ranges    []xGroupRange `xml:"GroupRange"`
	Addresses []struct {
		ID      string `xml:"Id,attr"`
		Address uint16 `xml:"Address,attr"`
		Name    string `xml:"Name,attr"`
	} `xml:"GroupAddress"`
}
