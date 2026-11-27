package knxproj

import (
	"fmt"
	"strconv"

	"github.com/shabunin/tiny-knx-go/go2knx/load"
)

// system7Download computes the download of a BIM M112 device: the load procedure of the
// application (ProductProcedure), each absolute segment allocated with LdCtrlAbsSegment and then
// written, before the LdCtrlLoadCompleted of its load state machine.
func (d *Device) system7Download(a *Application, part Part) (*Download, error) {
	if part != Full {
		return nil, fmt.Errorf("knxproj: device %s: only full downloads of BIM M112 devices are supported", d)
	}

	if a.Style != "ProductProcedure" {
		return nil, fmt.Errorf("knxproj: %s: load procedure style %q for BIM M112 is not supported", a.ID, a.Style)
	}

	img, err := d.System7()
	if err != nil {
		return nil, err
	}

	mask, err := d.project.mask(a.MaskID)
	if err != nil {
		return nil, err
	}

	dl := &Download{Image: img, Mask: a.Mask, Key: d.project.Key, MemoryMapped: mask.feature("PropertyMappedLsms") == "0"}
	if !dl.MemoryMapped {
		return nil, fmt.Errorf("knxproj: mask version %s: property-mapped load state machines are not supported for System 7", a.MaskID)
	}

	type allocation struct {
		address uint16
		size    uint32
		memType uint8
	}

	allocated := make(map[uint8][]allocation)
	written := make(map[int]bool)

	for _, lp := range a.x.Static.Procedures {
		for _, s := range lp.Steps {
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

			lsm := uint8(num("LsmIdx"))
			step := load.LoadStep{Object: lsm}

			switch s.XMLName.Local {
			case "LdCtrlAbsSegment":
				address, size := uint16(num("Address")), num("Size")
				memType := uint8(num("MemType"))

				if size > 0xFFFF || uint32(address)+size > 0x10000 {
					return nil, fmt.Errorf("knxproj: %s: segment at %#04x size %d", a.ID, address, size)
				}

				step.Kind = load.LoadSegment
				step.Data = []byte{uint8(num("SegType")), byte(address >> 8), byte(address), byte(size >> 8), byte(size),
					uint8(num("Access")), memType, uint8(num("SegFlags")), 0}
				allocated[lsm] = append(allocated[lsm], allocation{address, size, memType})

			case "LdCtrlTaskSegment":
				address := uint16(num("Address"))
				v := a.ProgramVersion()

				step.Kind = load.LoadSegment
				step.Data = append([]byte{2, byte(address >> 8), byte(address), a.x.PeiType}, v[:]...)

			case "LdCtrlTaskPtr":
				step.Kind = load.LoadSegment
				step.Data = []byte{3}

				for _, name := range []string{"InitPtr", "SavePtr", "SerialPtr"} {
					v := uint16(num(name))
					step.Data = append(step.Data, byte(v>>8), byte(v))
				}

				step.Data = append(step.Data, 0, 0)

			case "LdCtrlTaskCtrl1":
				address := uint16(num("Address"))

				step.Kind = load.LoadSegment
				step.Data = []byte{4, byte(address >> 8), byte(address), uint8(num("Count")), 0, 0, 0, 0, 0}

			case "LdCtrlTaskCtrl2":
				step.Kind = load.LoadSegment
				step.Data = []byte{5}

				for _, name := range []string{"Callback", "Address", "Seg0", "Seg1"} {
					v := uint16(num(name))
					step.Data = append(step.Data, byte(v>>8), byte(v))
				}

			case "LdCtrlLoadCompleted":
				// The segments of the load state machine, written first.
				for i, seg := range img.Memory {
					for _, al := range allocated[lsm] {
						if seg.Address >= al.address && uint32(seg.Address)+uint32(len(seg.Data)) <= uint32(al.address)+al.size {
							dl.Steps = append(dl.Steps, load.LoadStep{Kind: load.LoadWriteMem, Object: lsm,
								Address: seg.Address, Data: seg.Data, Verify: true})
							written[i] = true

							// What the device changes itself is not compared.
							if al.memType == 3 {
								dl.Regions = append(dl.Regions, load.Region{Name: seg.Name, Address: uint32(seg.Address), Data: seg.Data})
							}

							break
						}
					}
				}

				step.Kind = load.LoadCompleted

			default:
				step, err = convert(s, img, make(map[string]bool))
			}

			if err != nil {
				return nil, fmt.Errorf("knxproj: device %s: %s: %w", d, s.XMLName.Local, err)
			}

			dl.Steps = append(dl.Steps, step)
		}
	}

	for i, seg := range img.Memory {
		if !written[i] {
			return nil, fmt.Errorf("knxproj: %s: the load procedure does not allocate %s at %#04x", a.ID, seg.Name, seg.Address)
		}
	}

	return dl, nil
}
