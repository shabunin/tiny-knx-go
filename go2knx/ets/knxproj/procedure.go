package knxproj

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shabunin/tiny-knx-go/go2knx/load"
)

// A Part is what a download loads, like the download types of ETS.
type Part string

const (
	// Full loads the application program, its parameters and the tables.
	Full Part = "ap1"
	// Parameters loads only the parameters, at their old place in the device (partial download).
	Parameters Part = "par"
	// Groups loads only the address, association and group object tables.
	Groups Part = "grp"
	// ParametersAndGroups loads the parameters and the tables (partial download).
	ParametersAndGroups Part = "par,grp"
)

// ParsePart parses the name of a part: full, par, grp or par,grp.
func ParsePart(s string) (Part, error) {
	switch s {
	case "full", "ap1":
		return Full, nil
	case "par", "parameters":
		return Parameters, nil
	case "grp", "groups":
		return Groups, nil
	case "par,grp", "grp,par", "partial":
		return ParametersAndGroups, nil
	}

	return "", fmt.Errorf("knxproj: unknown download %q (full, par, grp or par,grp)", s)
}

// A Download is a computed download of a device.
type Download struct {
	Image *Image
	Steps []load.LoadStep
	Mask  uint16
	Key   uint32

	// MemoryMapped is set for the load state machines of BIM M112, see load.DownloadConfig.
	MemoryMapped bool

	// Extended is set for an application with extended memory services, see load.DownloadConfig.
	Extended bool

	// Regions are what the device keeps of a full download, to compare with load.Verify: the
	// tables, parameters and program version, without what the device changes itself (RAM).
	Regions []load.Region
}

// Config returns the configuration of load.Download and load.Verify for the download.
//
// MaxData is left 0 (standard frames); set it for a line that passes extended frames.
func (dl *Download) Config() load.DownloadConfig {
	return load.DownloadConfig{Mask: dl.Mask, Key: dl.Key, MemoryMapped: dl.MemoryMapped, Extended: dl.Extended}
}

// Download computes the image of the device and the steps that load part of it: for System B, the
// load procedure of the mask version with the application's load procedure merged into it; for
// System 7, the load procedure of the application.
func (d *Device) Download(part Part) (*Download, error) {
	a, err := d.Application()
	if err != nil {
		return nil, err
	}

	if a.Mask == MaskSystem7 {
		return d.system7Download(a, part)
	}

	img, err := d.SystemB()
	if err != nil {
		return nil, err
	}

	mask, err := d.project.mask(a.MaskID)
	if err != nil {
		return nil, err
	}

	var proc *xProcLst

	for i := range mask.Procedures {
		if p := &mask.Procedures[i]; p.Type == "Load" && p.SubType == string(part) {
			proc = p
			break
		}
	}

	if proc == nil {
		return nil, fmt.Errorf("knxproj: mask version %s has no load procedure %q", a.MaskID, part)
	}

	merges := make(map[int][]xStep)

	switch a.Style {
	case "MergedProcedure":
		for _, lp := range a.x.Static.Procedures {
			merges[lp.MergeID] = append(merges[lp.MergeID], lp.Steps...)
		}
	case "", "DefaultProcedure":
	default:
		return nil, fmt.Errorf("knxproj: %s: load procedure style %s is not supported", a.ID, a.Style)
	}

	// The merged steps that apply to this kind of download.
	kind := "full"
	if strings.HasPrefix(string(part), "par") {
		kind = "par"
	}

	var steps []xStep

	for _, s := range proc.Steps {
		if s.XMLName.Local != "LdCtrlMerge" {
			steps = append(steps, s)
			continue
		}

		id, _ := s.attr("MergeId")
		n, _ := strconv.Atoi(id)

		for _, m := range merges[n] {
			if applies, ok := m.attr("AppliesTo"); ok && !strings.Contains(applies, kind) {
				continue
			}

			steps = append(steps, m)
		}
	}

	dl := &Download{Image: img, Mask: a.Mask, Key: d.project.Key, Extended: a.x.Static.Options.SupportsExtendedMemoryServices}
	imaged := make(map[string]bool)

	for _, s := range steps {
		step, err := convert(s, img, imaged)
		if err != nil {
			return nil, fmt.Errorf("knxproj: device %s: %s: %w", d, s.XMLName.Local, err)
		}

		switch step.Kind {
		case load.LoadUnload, load.LoadLoad, load.LoadCompleted, load.LoadWriteProp, load.LoadImageProp, load.LoadCompareProp:
			_, used := img.Segments[step.Object]
			step.Optional = !used && img.Table(step.Object) == nil
		}

		dl.Steps = append(dl.Steps, step)
	}

	// The checks of hidden property parameters, once connected: the device must be the hardware
	// the application is for.
	var checks []load.LoadStep
	for _, c := range img.Checks {
		checks = append(checks, load.LoadStep{Kind: load.LoadCompareProp, Object: c.Object, Property: c.Property, Data: c.Data})
		dl.Regions = append(dl.Regions, load.Region{Name: c.Name, Object: c.Object, Property: c.Property, Data: c.Data})
	}

	if len(checks) > 0 {
		at := 0
		for i, s := range dl.Steps {
			if s.Kind == load.LoadConnect {
				at = i + 1
				break
			}
		}

		dl.Steps = append(dl.Steps[:at], append(checks, dl.Steps[at:]...)...)
	}

	for object := uint8(1); object <= 3; object++ {
		dl.Regions = append(dl.Regions, load.Region{Name: tableNames[object], Object: object, Relative: true, Data: img.Table(object)})
	}

	for lsm, seg := range img.Segments {
		if end, ok := img.ParameterEnd[lsm]; ok {
			seg = seg[:end]
		} else if end, ok := img.Defined[lsm]; ok && end < len(seg) {
			seg = seg[:end]
		}

		dl.Regions = append(dl.Regions, load.Region{Name: fmt.Sprintf("parameters (load state machine %d)", lsm),
			Object: lsm, Relative: true, Data: seg})
	}

	v := a.ProgramVersion()
	dl.Regions = append(dl.Regions, load.Region{Name: "program version", Object: 4, Property: 13, Data: v[:]})

	return dl, nil
}

var tableNames = map[uint8]string{1: "address table", 2: "association table", 3: "group object table"}

// convert turns an LdCtrl element into a step with its data.
func convert(s xStep, img *Image, imaged map[string]bool) (load.LoadStep, error) {
	var err error

	num := func(name string) uint32 {
		v, ok := s.attr(name)
		if !ok || err != nil {
			return 0
		}

		n, e := strconv.ParseUint(v, 10, 32)
		if e != nil {
			err = fmt.Errorf("%s=%q", name, v)
		}

		return uint32(n)
	}

	inline := func() []byte {
		v, _ := s.attr("InlineData")

		b, e := hex.DecodeString(v)
		if e != nil && err == nil {
			err = fmt.Errorf("InlineData=%q", v)
		}

		return b
	}

	verify := func() bool {
		v, _ := s.attr("Verify")
		return v == "true" || v == "1"
	}

	var step load.LoadStep

	switch s.XMLName.Local {
	case "LdCtrlConnect":
		step.Kind = load.LoadConnect

	case "LdCtrlDisconnect":
		step.Kind = load.LoadDisconnect

	case "LdCtrlRestart":
		step.Kind = load.LoadRestart

	case "LdCtrlUnload", "LdCtrlLoad", "LdCtrlLoadCompleted":
		step.Kind = map[string]load.LoadKind{"LdCtrlUnload": load.LoadUnload, "LdCtrlLoad": load.LoadLoad,
			"LdCtrlLoadCompleted": load.LoadCompleted}[s.XMLName.Local]
		step.Object = uint8(num("LsmIdx"))

	case "LdCtrlRelSegment":
		step.Kind = load.LoadRelSegment
		step.Object = uint8(num("LsmIdx"))
		step.Size = num("Size")
		step.Mode = uint8(num("Mode"))
		step.Fill = uint8(num("Fill"))

		// The mask version gives the tables a placeholder size; ETS allocates what they need.
		if t := img.Table(step.Object); t != nil {
			step.Size = uint32(len(t))
		} else if seg, ok := img.Segments[step.Object]; !ok {
			return step, fmt.Errorf("no segment for load state machine %d", step.Object)
		} else if int(step.Size) != len(seg) {
			return step, fmt.Errorf("size %d, the segment has %d bytes", step.Size, len(seg))
		}

	case "LdCtrlWriteRelMem":
		step.Kind = load.LoadWriteRelMem
		step.Object = uint8(num("ObjIdx"))
		step.Offset = num("Offset")
		step.Verify = verify()
		size := num("Size")

		data := img.Table(step.Object)
		if data == nil {
			seg, ok := img.Segments[step.Object]
			if !ok {
				return step, fmt.Errorf("no segment for object %d", step.Object)
			}

			data = seg

			if end, ok := img.ParameterEnd[step.Object]; ok {
				data = seg[:end]
			}
		}

		if int(step.Offset) > len(data) {
			return step, fmt.Errorf("offset %d beyond the %d bytes of object %d", step.Offset, len(data), step.Object)
		}

		end := min(uint64(step.Offset)+uint64(size), uint64(len(data)))
		step.Data = data[step.Offset:end]

	case "LdCtrlWriteProp":
		step.Kind = load.LoadWriteProp
		step.Object = uint8(num("ObjIdx"))
		step.Property = uint8(num("PropId"))
		step.Start = uint16(num("StartElement"))
		step.Verify = verify()
		step.Data = inline()

		// The program version is a placeholder in the mask version.
		if step.Property == 13 {
			v := img.Application.ProgramVersion()
			step.Data = v[:]
		}

	case "LdCtrlLoadImageProp":
		step.Kind = load.LoadImageProp
		step.Object = uint8(num("ObjIdx"))
		step.Property = uint8(num("PropId"))
		step.Start = uint16(num("StartElement"))
		step.Count = uint8(num("Count"))
		imaged[fmt.Sprint(step.Object, "/", step.Property)] = true

	case "LdCtrlCompareProp":
		step.Kind = load.LoadCompareProp
		step.Object = uint8(num("ObjIdx"))
		step.Property = uint8(num("PropId"))
		step.Data = inline()

		// After LdCtrlLoadImageProp, the comparison is with the loaded value (assumed: the
		// inline data of the mask version is a placeholder of zeros).
		if imaged[fmt.Sprint(step.Object, "/", step.Property)] {
			step.Data = nil
		}

	case "LdCtrlMapError":
		step.Kind = load.LoadMapError
		step.Original = num("OriginalError")
		step.Mapped = num("MappedError")

	case "LdCtrlDelay":
		step.Kind = load.LoadDelay
		step.Delay = time.Duration(num("DelayTime")) * time.Millisecond

	default:
		return step, fmt.Errorf("not supported")
	}

	return step, err
}
