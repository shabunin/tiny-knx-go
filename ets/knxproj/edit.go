package knxproj

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
)

// An Editor changes a project archive without ETS: it imports the product databases of
// manufacturers (.knxprod) and adds devices to the topology. The files it does not change are
// written back byte for byte; the ones it changes keep their formatting except for the change.
//
// ETS checks the signatures of the archive (P-xxxx.signature for the project folder,
// M-xxxx.signature for the data of a manufacturer): the changed folders need signing again before
// ETS imports the result, which cmd/knxedit/knxproj-sign.ps1 does with the installed ETS.
type Editor struct {
	entries []*editEntry
	byName  map[string]*editEntry

	project string // P-xxxx
	zero    *xmlDoc
	info    *xmlDoc // P-xxxx/project.xml, if there is one
	changed bool

	// model is the project read from the archive, for the application programs; Import resets it.
	model *Project
}

type editEntry struct {
	header zip.FileHeader
	data   []byte
	raw    []byte  // the compressed data as in the archive read, for a file written unchanged
	doc    *xmlDoc // the parsed XML if the file is changed
}

// bytes returns the file as it is now: changed, if it is.
func (en *editEntry) bytes() []byte {
	if en.doc != nil {
		return en.doc.bytes()
	}

	return en.data
}

// A Product is a product of the manufacturer data in a project or a product database.
type Product struct {
	ID          string // ProductRefId of a device instance
	OrderNumber string
	Text        string

	// Programs are the Hardware2Program IDs (Hardware2ProgramRefId of a device instance) with the
	// application program of each.
	Programs     []string
	Applications []string
}

// Edit reads a project archive to change it.
func Edit(name string) (*Editor, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}

	return EditBytes(data)
}

// EditBytes reads a project archive from memory to change it.
func EditBytes(data []byte) (*Editor, error) {
	entries, err := readZip(data)
	if err != nil {
		return nil, err
	}

	e := &Editor{byName: make(map[string]*editEntry)}

	for _, en := range entries {
		e.entries = append(e.entries, en)
		e.byName[en.header.Name] = en

		dir, base := path.Split(en.header.Name)
		switch {
		case dir == "" && strings.HasPrefix(base, "P-") && strings.HasSuffix(base, ".zip"):
			return nil, ErrProtected
		case strings.HasPrefix(dir, "P-") && strings.Count(dir, "/") == 1 && base == "0.xml":
			e.project = strings.TrimSuffix(dir, "/")
		}
	}

	if e.project == "" {
		return nil, errors.New("knxproj: no installation (P-xxxx/0.xml) in the archive")
	}

	if e.zero, err = e.parse(e.project + "/0.xml"); err != nil {
		return nil, err
	}

	if e.byName[e.project+"/project.xml"] != nil {
		if e.info, err = e.parse(e.project + "/project.xml"); err != nil {
			return nil, err
		}
	}

	return e, nil
}

func readZip(data []byte) ([]*editEntry, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	var entries []*editEntry

	for _, f := range z.File {
		en := &editEntry{header: f.FileHeader}
		en.header.Name = strings.ReplaceAll(f.Name, "\\", "/")

		if !strings.HasSuffix(en.header.Name, "/") {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}

			en.data, err = io.ReadAll(io.LimitReader(rc, maxFile))
			rc.Close()

			if err != nil {
				return nil, fmt.Errorf("knxproj: %s: %w", f.Name, err)
			}
		}

		if f.Name == en.header.Name {
			r, err := f.OpenRaw()
			if err != nil {
				return nil, err
			}

			if en.raw, err = io.ReadAll(r); err != nil {
				return nil, fmt.Errorf("knxproj: %s: %w", f.Name, err)
			}
		}

		entries = append(entries, en)
	}

	return entries, nil
}

// parse parses a file of the archive, which is then written from the parsed document.
func (e *Editor) parse(name string) (*xmlDoc, error) {
	en := e.byName[name]
	if en == nil {
		return nil, fmt.Errorf("knxproj: %s is not in the archive", name)
	}

	if en.doc == nil {
		doc, err := parseXML(en.data)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: %w", name, err)
		}

		en.doc = doc
	}

	return en.doc, nil
}

// Products returns the products of the manufacturer data in the project.
func (e *Editor) Products() ([]Product, error) {
	var list []Product

	for _, en := range e.entries {
		dir, base := path.Split(en.header.Name)
		if base != "Hardware.xml" || !strings.HasPrefix(dir, "M-") || strings.Count(dir, "/") != 1 {
			continue
		}

		p, err := hardwareProducts(en.bytes())
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s: %w", en.header.Name, err)
		}

		list = append(list, p...)
	}

	return list, nil
}

func hardwareProducts(data []byte) ([]Product, error) {
	var x struct {
		Manufacturers []struct {
			Hardware []struct {
				Products []struct {
					ID          string `xml:"Id,attr"`
					OrderNumber string `xml:"OrderNumber,attr"`
					Text        string `xml:"Text,attr"`
				} `xml:"Products>Product"`
				Programs []struct {
					ID   string `xml:"Id,attr"`
					Apps []struct {
						RefID string `xml:"RefId,attr"`
					} `xml:"ApplicationProgramRef"`
				} `xml:"Hardware2Programs>Hardware2Program"`
			} `xml:"Hardware>Hardware"`
		} `xml:"ManufacturerData>Manufacturer"`
	}

	if err := xml.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &x); err != nil {
		return nil, err
	}

	var list []Product

	for _, m := range x.Manufacturers {
		for _, h := range m.Hardware {
			for _, p := range h.Products {
				pr := Product{ID: p.ID, OrderNumber: p.OrderNumber, Text: p.Text}

				for _, hp := range h.Programs {
					for _, a := range hp.Apps {
						pr.Programs = append(pr.Programs, hp.ID)
						pr.Applications = append(pr.Applications, a.RefID)
					}
				}

				list = append(list, pr)
			}
		}
	}

	return list, nil
}

// Import copies the manufacturer data of a product database (.knxprod) into the project and
// returns its products, converted as ETS converts it (see convert). For a manufacturer that the
// project has, the new application programs are added and the hardware and catalog merged
// (elements by their Id). The folder of the manufacturer then needs signing (M-xxxx.signature):
// the signature of the product database is not that of a project, and is left out.
func (e *Editor) Import(name string) ([]Product, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}

	return e.ImportBytes(data)
}

// ImportBytes is Import of a product database in memory.
func (e *Editor) ImportBytes(data []byte) ([]Product, error) {
	entries, err := readZip(data)
	if err != nil {
		return nil, err
	}

	byManufacturer := make(map[string][]*editEntry)

	for _, en := range entries {
		n := en.header.Name
		m, _, _ := strings.Cut(n, "/")
		m = strings.TrimSuffix(m, ".signature")

		if !strings.HasPrefix(m, "M-") {
			continue // knx_master.xml: the project has its own
		}

		if strings.HasSuffix(n, ".zip") || strings.HasSuffix(n, ".xml.enc") {
			return nil, fmt.Errorf("knxproj: %s: encrypted product databases are not supported", n)
		}

		byManufacturer[m] = append(byManufacturer[m], en)
	}

	if len(byManufacturer) == 0 {
		return nil, errors.New("knxproj: no manufacturer data (M-xxxx/) in the product database")
	}

	var products []Product

	ms := make([]string, 0, len(byManufacturer))
	for m := range byManufacturer {
		ms = append(ms, m)
	}

	sort.Strings(ms)

	for _, m := range ms {
		if err := e.checkMaster(m, byManufacturer[m]); err != nil {
			return nil, err
		}

		files, err := e.convert(m, byManufacturer[m])
		if err != nil {
			return nil, err
		}

		if e.has(m + "/") {
			err = e.merge(m, files)
		} else {
			e.copyManufacturer(m, files)
		}

		if err != nil {
			return nil, err
		}

		for _, en := range files {
			if path.Base(en.header.Name) == "Hardware.xml" {
				p, err := hardwareProducts(en.bytes())
				if err != nil {
					return nil, fmt.Errorf("knxproj: %s: %w", en.header.Name, err)
				}

				products = append(products, p...)
			}
		}
	}

	e.changed = true
	e.model = nil

	return products, nil
}

// convert turns the files of a manufacturer in a product database into what ETS puts in a
// project (as found by comparing a Zennio product database with the same product in an ETS 6.3
// export, see the knxproj skill of coil-claude-skills): the root <KNX> element of the project's
// files instead of the database's (its schema, CreatedBy, ToolVersion), only the languages of the
// project, LF line ends in text (scripts) while CRLF stays between elements, and no
// VisibleDescription of the products (attribute and translation). Other files are kept as they
// are; the signature is left out.
func (e *Editor) convert(m string, entries []*editEntry) ([]*editEntry, error) {
	root := e.zero.root
	keep := e.languages()

	var out []*editEntry

	for _, en := range entries {
		n := en.header.Name

		if n == m+".signature" {
			continue
		}

		if !strings.HasSuffix(n, ".xml") {
			out = append(out, en)
			continue
		}

		doc, err := parseXML(en.data)
		if err != nil {
			return nil, fmt.Errorf("knxproj: %s of the product database: %w", n, err)
		}

		doc.bom = e.zero.bom

		doc.root.attrs = nil
		for _, a := range root.attrs {
			if a.Name.Local != "RefId" || a.Name.Space != "" {
				doc.root.attrs = append(doc.root.attrs, a)
			}
		}

		doc.root.walk(func(el *xmlElem) {
			if el.name.Local == "Languages" {
				el.remove(func(c *xmlElem) bool { return c.name.Local == "Language" && !keep[c.attr("Identifier")] })
			}

			for i, it := range el.items {
				if t, ok := it.(xmlText); ok && !t.space() && bytes.Contains(t.raw, []byte("\r")) {
					el.items[i] = xmlText{data: t.data}
				}
			}
		})

		if path.Base(n) == "Hardware.xml" {
			products := make(map[string]bool)

			doc.root.walk(func(el *xmlElem) {
				if el.name.Local == "Product" {
					products[el.attr("Id")] = true
					el.removeAttr("VisibleDescription")
				}
			})

			doc.root.walk(func(el *xmlElem) {
				if el.name.Local == "TranslationElement" && products[el.attr("RefId")] {
					el.remove(func(c *xmlElem) bool {
						return c.name.Local == "Translation" && c.attr("AttributeName") == "VisibleDescription"
					})
				}
			})
		}

		out = append(out, &editEntry{header: en.header, data: doc.bytes()})
	}

	return out, nil
}

// languages returns the languages of the manufacturer data in the project, en-US if it has none.
func (e *Editor) languages() map[string]bool {
	keep := make(map[string]bool)

	for _, en := range e.entries {
		dir, base := path.Split(en.header.Name)
		if base != "Hardware.xml" || !strings.HasPrefix(dir, "M-") {
			continue
		}

		for _, m := range languageAttr.FindAllSubmatch(en.data, -1) {
			keep[string(m[1])] = true
		}
	}

	if len(keep) == 0 {
		keep["en-US"] = true
	}

	return keep
}

var languageAttr = regexp.MustCompile(`<Language Identifier="([^"]+)"`)

// has reports whether the archive has a file whose name starts with prefix.
func (e *Editor) has(prefix string) bool {
	for _, en := range e.entries {
		if strings.HasPrefix(en.header.Name, prefix) {
			return true
		}
	}

	return false
}

var maskVersionAttr = regexp.MustCompile(`MaskVersion="(MV-[0-9A-Fa-f]+)"`)

// checkMaster checks that knx_master.xml of the project knows the manufacturer and the mask
// versions of its application programs.
func (e *Editor) checkMaster(m string, entries []*editEntry) error {
	master := e.byName["knx_master.xml"]
	if master == nil {
		return errors.New("knxproj: the project has no knx_master.xml")
	}

	if !bytes.Contains(master.data, []byte(`Id="`+m+`"`)) {
		return fmt.Errorf("knxproj: manufacturer %s is not in knx_master.xml of the project", m)
	}

	for _, en := range entries {
		head := en.data[:min(len(en.data), 4096)]

		if mv := maskVersionAttr.FindSubmatch(head); mv != nil {
			if !bytes.Contains(master.data, []byte(`Id="`+string(mv[1])+`"`)) {
				return fmt.Errorf("knxproj: %s: mask version %s is not in knx_master.xml of the project", en.header.Name, mv[1])
			}
		}
	}

	return nil
}

// copyManufacturer adds the files of a manufacturer: its signature after the others, its folder
// before the project folder, as ETS orders them.
func (e *Editor) copyManufacturer(m string, entries []*editEntry) {
	var sig, folder []*editEntry

	hasDir := false

	for _, en := range entries {
		en := &editEntry{header: en.header, data: en.data, raw: en.raw}

		switch {
		case en.header.Name == m+".signature":
			sig = append(sig, en)
		case en.header.Name == m+"/":
			hasDir = true
			folder = append([]*editEntry{en}, folder...)
		default:
			folder = append(folder, en)
		}
	}

	if !hasDir {
		folder = append([]*editEntry{{header: zip.FileHeader{Name: m + "/", Method: zip.Store, Modified: time.Now()}}}, folder...)
	}

	lastSig, firstProject := -1, len(e.entries)

	for i, en := range e.entries {
		n := en.header.Name
		if strings.HasPrefix(n, "M-") && strings.HasSuffix(n, ".signature") {
			lastSig = i
		}

		if strings.HasPrefix(n, e.project+"/") && i < firstProject {
			firstProject = i
		}
	}

	if lastSig < 0 {
		lastSig = firstProject - 1
	}

	var list []*editEntry

	for i, en := range e.entries {
		if i == firstProject {
			list = append(list, folder...)
		}

		list = append(list, en)

		if i == lastSig {
			list = append(list, sig...)
		}
	}

	if firstProject == len(e.entries) {
		list = append(list, folder...)
	}

	e.entries = list

	for _, en := range append(sig, folder...) {
		e.byName[en.header.Name] = en
	}
}

// merge adds the application programs of a manufacturer that the project has, and merges its
// hardware and catalog.
func (e *Editor) merge(m string, entries []*editEntry) error {
	for _, src := range entries {
		n := src.header.Name

		if !strings.HasPrefix(n, m+"/") || strings.HasSuffix(n, "/") {
			continue
		}

		dst := e.byName[n]

		switch {
		case dst == nil:
			en := &editEntry{header: src.header, data: src.data, raw: src.raw}

			// Before the project folder.
			i := 0
			for i < len(e.entries) && !strings.HasPrefix(e.entries[i].header.Name, e.project+"/") {
				i++
			}

			e.entries = append(e.entries[:i], append([]*editEntry{en}, e.entries[i:]...)...)
			e.byName[n] = en

		case path.Base(n) == "Hardware.xml" || path.Base(n) == "Catalog.xml":
			doc, err := e.parse(n)
			if err != nil {
				return err
			}

			from, err := parseXML(src.data)
			if err != nil {
				return fmt.Errorf("knxproj: %s of the product database: %w", n, err)
			}

			mergeElem(doc.root, from.root, 0)
		}
	}

	return nil
}

// mergeElem adds the children of src that dst does not have, at the depth of dst. Children are
// the same if they have the same name and the same Id (RefId, Identifier, AttributeName): those are
// merged in turn.
func mergeElem(dst, src *xmlElem, depth int) {
	key := func(c *xmlElem) string {
		for _, a := range []string{"Id", "RefId", "Identifier", "AttributeName"} {
			if v := c.attr(a); v != "" {
				return c.name.Local + " " + a + "=" + v
			}
		}

		return c.name.Local
	}

	for _, c := range src.children("") {
		k := key(c)

		var same *xmlElem
		for _, d := range dst.children(c.name.Local) {
			if key(d) == k {
				same = d
				break
			}
		}

		if same != nil {
			mergeElem(same, c, depth+1)
		} else {
			dst.add(c, depth)
		}
	}
}

// A NewDevice is a device for AddDevice.
type NewDevice struct {
	Address cemi.IndividualAddr

	// Product is the order number or the product ID; Program, if the product has several, the
	// Hardware2Program ID or the application program ID.
	Product string
	Program string

	Name   string
	Serial *apdu.SerialNumber

	// AddressLoaded marks the individual address as loaded into the device.
	AddressLoaded bool
}

// AddDevice adds a device to the topology, in the first segment of its line; the area and line are
// added if the project does not have them. The parameters are the defaults of the application,
// with what opening the Parameters window does in ETS (OpenParameters).
func (e *Editor) AddDevice(nd NewDevice) (Product, error) {
	products, err := e.Products()
	if err != nil {
		return Product{}, err
	}

	var found []Product

	for _, p := range products {
		if p.ID == nd.Product || strings.EqualFold(p.OrderNumber, nd.Product) {
			found = append(found, p)
		}
	}

	if len(found) == 0 {
		return Product{}, fmt.Errorf("knxproj: no product %q in the project: import its product database", nd.Product)
	}

	if len(found) > 1 {
		return Product{}, fmt.Errorf("knxproj: %d products %q: give the product ID", len(found), nd.Product)
	}

	p := found[0]

	program, app := -1, ""
	for i := range p.Programs {
		if nd.Program == "" && len(p.Programs) == 1 || nd.Program == p.Programs[i] || nd.Program == p.Applications[i] {
			program, app = i, p.Applications[i]
			break
		}
	}

	if program < 0 {
		return Product{}, fmt.Errorf("knxproj: product %s: choose the application program of %s", p.ID, strings.Join(p.Applications, ", "))
	}

	m, _, _ := strings.Cut(app, "_")
	if e.byName[m+"/"+app+".xml"] == nil {
		return Product{}, fmt.Errorf("knxproj: application program %s is not in the archive", app)
	}

	inst := e.zero.root.path("Project", "Installations", "Installation")
	if inst == nil {
		return Product{}, errors.New("knxproj: the project has no installation")
	}

	topology := inst.child("Topology")
	if topology == nil {
		return Product{}, errors.New("knxproj: the installation has no topology")
	}

	area, line, n := int(nd.Address>>12), int(nd.Address>>8&0xF), int(nd.Address&0xFF)

	// The address must be free.
	for _, a := range topology.children("Area") {
		for _, l := range a.children("Line") {
			l.walk(func(d *xmlElem) {
				if d.name.Local == "DeviceInstance" && d.attr("Address") == strconv.Itoa(n) &&
					a.attr("Address") == strconv.Itoa(area) && l.attr("Address") == strconv.Itoa(line) {
					err = fmt.Errorf("knxproj: %s is taken by %s", nd.Address, d.attr("Id"))
				}
			})
		}
	}

	if err != nil {
		return Product{}, err
	}

	prefix := e.idPrefix()
	puid := e.lastPuid()
	next := func() string {
		puid++
		return strconv.Itoa(puid)
	}

	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")

	// Area, line and segment, at depths 5, 6 and 7 of 0.xml.
	a := findAddress(topology, "Area", area)
	if a == nil {
		a = newElem("Area", "Id", e.nextID(prefix+"_A-"), "Address", strconv.Itoa(area), "Puid", next())
		topology.add(a, 4)
	}

	l := findAddress(a, "Line", line)
	if l == nil {
		l = newElem("Line", "Id", e.nextID(prefix+"_L-"), "Address", strconv.Itoa(line), "Puid", next())
		a.add(l, 5)
	}

	s := l.child("Segment")
	if s == nil {
		s = newElem("Segment", "Id", e.nextID(prefix+"_S-"), "Number", "0", "MediumTypeRefId", "MT-0", "Puid", next())
		l.add(s, 6)
	}

	d := newElem("DeviceInstance", "Id", e.nextID(prefix+"_DI-"), "Address", strconv.Itoa(n), "Name", nd.Name,
		"ProductRefId", p.ID, "Hardware2ProgramRefId", p.Programs[program], "Comment", "", "Description", "")

	if nd.Serial != nil {
		d.setAttr("SerialNumber", base64.StdEncoding.EncodeToString(nd.Serial[:]))
	}

	if nd.AddressLoaded {
		d.setAttr("IndividualAddressLoaded", "true")
	}

	d.setAttr("LastModified", now)
	d.setAttr("Puid", next())

	// ETS takes a device without <Security> for one from another tool and switches on KNX
	// Secure if the device has it.
	d.add(newElem("Security"), 8)
	s.add(d, 7)

	if e.info != nil {
		if pi := e.info.root.path("Project", "ProjectInformation"); pi != nil {
			pi.setAttr("LastUsedPuid", strconv.Itoa(puid))
			pi.setAttr("LastModified", now)
		}
	}

	e.changed = true

	// As opening its Parameters window in ETS: without a GroupObjectTree, ETS shows no group
	// objects of the device.
	if _, err := e.OpenParameters(nd.Address); err != nil {
		return p, err
	}

	return p, nil
}

func findAddress(e *xmlElem, name string, address int) *xmlElem {
	for _, c := range e.children(name) {
		if c.attr("Address") == strconv.Itoa(address) {
			return c
		}
	}

	return nil
}

// idPrefix returns the prefix of the IDs of the installation: P-xxxx-0.
func (e *Editor) idPrefix() string {
	prefix := e.project + "-0"

	e.zero.root.walk(func(c *xmlElem) {
		if c.name.Local == "Area" || c.name.Local == "Line" {
			if id := c.attr("Id"); strings.Contains(id, "_") {
				prefix, _, _ = strings.Cut(id, "_")
			}
		}
	})

	return prefix
}

// nextID returns prefix with the number after the highest one of the IDs with that prefix.
func (e *Editor) nextID(prefix string) string {
	highest := 0

	e.zero.root.walk(func(c *xmlElem) {
		if id, ok := strings.CutPrefix(c.attr("Id"), prefix); ok {
			if n, err := strconv.Atoi(id); err == nil && n > highest {
				highest = n
			}
		}
	})

	return prefix + strconv.Itoa(highest+1)
}

// lastPuid returns the highest Puid of the project, the one project.xml keeps or a higher one.
func (e *Editor) lastPuid() int {
	highest := 0

	for _, doc := range []*xmlDoc{e.zero, e.info} {
		if doc == nil {
			continue
		}

		doc.root.walk(func(c *xmlElem) {
			for _, a := range []string{"Puid", "LastUsedPuid"} {
				if n, err := strconv.Atoi(c.attr(a)); err == nil && n > highest {
					highest = n
				}
			}
		})
	}

	return highest
}

// Changed reports whether anything was imported or added.
func (e *Editor) Changed() bool { return e.changed }

// Bytes returns the archive. A file that is not changed is copied as it was compressed, with
// its header; the others are compressed and written with their sizes in the header, without data
// descriptors, as ETS writes archives.
func (e *Editor) Bytes() ([]byte, error) {
	var b bytes.Buffer

	z := zip.NewWriter(&b)

	for _, en := range e.entries {
		data := en.data
		if en.doc != nil {
			data = en.doc.bytes()
		}

		if en.raw != nil && bytes.Equal(data, en.data) {
			h := en.header

			w, err := z.CreateRaw(&h)
			if err != nil {
				return nil, err
			}

			if _, err := w.Write(en.raw); err != nil {
				return nil, err
			}

			continue
		}

		h := &zip.FileHeader{Name: en.header.Name, Method: zip.Deflate, Modified: time.Now(),
			CreatorVersion: en.header.CreatorVersion, ReaderVersion: 20}

		raw := data

		if strings.HasSuffix(h.Name, "/") {
			h.Method = zip.Store
		} else {
			var c bytes.Buffer

			f, err := flate.NewWriter(&c, flate.DefaultCompression)
			if err != nil {
				return nil, err
			}

			if _, err := f.Write(data); err != nil {
				return nil, err
			}

			if err := f.Close(); err != nil {
				return nil, err
			}

			raw = c.Bytes()
		}

		h.SetModTime(h.Modified) //nolint:staticcheck // CreateRaw takes the MS-DOS time fields as they are

		h.CRC32 = crc32.ChecksumIEEE(data)
		h.CompressedSize64 = uint64(len(raw))
		h.UncompressedSize64 = uint64(len(data))

		w, err := z.CreateRaw(h)
		if err != nil {
			return nil, err
		}

		if _, err := w.Write(raw); err != nil {
			return nil, err
		}
	}

	if err := z.Close(); err != nil {
		return nil, err
	}

	return b.Bytes(), nil
}

// Save writes the archive to a file, through a temporary file in the same folder.
func (e *Editor) Save(name string) error {
	data, err := e.Bytes()
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(name), ".knxproj-*")
	if err != nil {
		return err
	}

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}

	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}

	_ = os.Chmod(tmp.Name(), 0o644)

	return os.Rename(tmp.Name(), name)
}
