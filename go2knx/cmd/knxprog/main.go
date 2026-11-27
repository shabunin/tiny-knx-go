//go:build linux && !tinygo

// Command knxprog programs KNX devices from an ETS project, without ETS: it assigns individual
// addresses and downloads applications, parameters and group addresses, with the load procedures
// of the project's product databases (System B devices, mask version 07B0).
//
//	knxprog project.knxproj                              # list the devices of the project
//	knxprog -show project.knxproj 1.1.10                 # what a download writes, without the bus
//	knxprog -i tunnel:192.168.1.10 project.knxproj 1.1.10           # full download
//	knxprog -i tunnel:192.168.1.10 -part par project.knxproj 1.1.10 # only the parameters
//	knxprog -i tunnel:192.168.1.10 -part grp project.knxproj 1.1.10 # only the group addresses
//	knxprog -i ft12:/dev/ttyAMA0 -assign project.knxproj 1.1.10     # the device in programming
//	                                                     # mode gets 1.1.10, then the download
//	knxprog -i tunnel:192.168.1.10 -assign -serial project.knxproj 1.1.10  # by serial number
//	knxprog -i ft12:/dev/ttyAMA0 -part ia project.knxproj 1.1.10    # only the address
//	knxprog -i tunnel:192.168.1.10 -verify project.knxproj 1.1.10   # compare, without writing
//
// The inputs are those of knxgw. Several devices are programmed one after the other.
//
// -verify reads what a full download would write and reports where the device differs: run it on
// a device that ETS programmed to check that knxprog computes the same image before letting it
// write. BIM M112 devices (mask version 0701) are downloaded only with -experimental, until a
// download has been checked against ETS.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/knxproj"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/gateway"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/logo"
	"github.com/shabunin/tiny-knx-go/go2knx/load"
	"github.com/shabunin/tiny-knx-go/mgmt"
	"github.com/shabunin/tiny-knx-go/transport"
)

const usage = `Usage: knxprog [-i INPUT] [options] PROJECT.knxproj [ADDRESS...]

Without -i, it lists the devices of the project; with addresses and -show, it prints what their
download writes.

Inputs:
%s

Options:
`

func main() {
	input := flag.String("i", "", "the line, as for knxgw: tunnel:HOST, ft12:PORT, tpuart:PORT, usb:, routing:IFACE")
	partName := flag.String("part", "full", "what to download: full, par (parameters), grp (group addresses), par,grp, or ia (only assign the individual address, as with -assign)")
	show := flag.Bool("show", false, "print the tables, parameters and steps of the download, without the bus")
	assign := flag.Bool("assign", false, "first assign the individual address to the device in programming mode")
	bySerial := flag.Bool("serial", false, "with -assign, find the device by the serial number in the project instead of programming mode")
	verbose := flag.Bool("v", false, "print each step")
	verify := flag.Bool("verify", false, "compare the device with what a full download writes, without writing")
	flag.StringVar(&dumpDir, "dump", "", "with -verify, write what the device and the project have of each differing region to this folder")
	experimental := flag.Bool("experimental", false, "download BIM M112 devices (mask version 0701), not yet checked against ETS")
	flag.IntVar(&maxData, "max-data", 12, "bytes per MemoryWrite and MemoryRead; more than 12 needs a line that passes extended frames")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), usage, gateway.LineMedia)
		flag.PrintDefaults()
	}
	logo.Print()
	flag.Parse()

	if flag.NArg() < 1 {
		flag.Usage()
		os.Exit(2)
	}

	// -part ia assigns the address and downloads nothing, as the individual address download of ETS.
	onlyAddress := *partName == "ia"
	if onlyAddress {
		*partName = "full"
		*assign = true
	}

	part, err := knxproj.ParsePart(*partName)
	if err != nil {
		log.Fatal(err)
	}

	p, err := knxproj.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	defer p.Close()

	var devices []*knxproj.Device

	for _, s := range flag.Args()[1:] {
		addr, err := cemi.NewIndividualAddrString(s)
		if err != nil {
			log.Fatalf("Bad address %q", s)
		}

		d := p.Device(addr)
		if d == nil {
			log.Fatalf("%v is not in the project", addr)
		}

		devices = append(devices, d)
	}

	if len(devices) == 0 {
		list(p)
		return
	}

	if *show {
		for _, d := range devices {
			if err := print(p, d, part); err != nil {
				log.Fatal(err)
			}
		}

		return
	}

	if *input == "" {
		log.Fatal("Give the line with -i, or -show")
	}

	spec, err := gateway.ParseSpec(*input)
	if err != nil {
		log.Fatal(err)
	}

	line, err := gateway.OpenLine(spec)
	if err != nil {
		log.Fatal(err)
	}

	failed := 0

	for _, d := range devices {
		var err error
		switch {
		case *verify:
			err = compare(line, d)
		case onlyAddress:
			if err = assignAddress(line, d, *bySerial); err == nil {
				// The device leaves programming mode, as after the address download of ETS.
				if err := mgmt.SetProgrammingMode(line, d.Address, false); err != nil {
					log.Printf("%v: %v", d, err)
				}
			}
		default:
			err = program(line, d, part, *assign, *bySerial, *verbose, *experimental)
		}

		if err != nil {
			log.Printf("%v: %v", d, err)
			failed++
		}
	}

	// Close frees the tunnel at once; os.Exit would skip a deferred Close.
	line.Close()

	if failed > 0 {
		os.Exit(1)
	}
}

// assignAddress gives the device its individual address: the device in programming mode, or the
// one with the serial number of the project.
func assignAddress(line *gateway.Line, d *knxproj.Device, bySerial bool) error {
	config := mgmt.AssignConfig{}

	if bySerial {
		if d.Serial == nil {
			return errors.New("the project has no serial number of the device")
		}

		config.Serial = d.Serial
		log.Printf("%v: assigning the address to serial number %x", d, d.Serial[:])
	} else {
		log.Printf("%v: assigning the address to the device in programming mode", d)
	}

	if err := mgmt.AssignAddress(line, d.Address, config); err != nil {
		return err
	}

	log.Printf("%v: address assigned", d)

	return nil
}

// maxData is the number of bytes per memory service (-max-data).
var maxData int

// dumpDir is the folder of -dump.
var dumpDir string

func program(line *gateway.Line, d *knxproj.Device, part knxproj.Part, assign, bySerial, verbose, experimental bool) error {
	dl, err := d.Download(part)
	if err != nil {
		return err
	}

	if dl.MemoryMapped && !experimental {
		return errors.New("BIM M112 downloads are not yet checked against ETS: run -verify on a device ETS programmed, then add -experimental")
	}

	if assign {
		if err := assignAddress(line, d, bySerial); err != nil {
			return err
		}
	}

	a := dl.Image.Application
	log.Printf("%v: downloading %s (%s) of %s", d, part, partText(part), a.Name)

	client := transport.NewClient(line, transport.DefaultConfig)
	defer client.Close()

	start := time.Now()
	n := 0

	config := dl.Config()
	config.MaxData = maxData
	config.Log = func(s load.LoadStep) {
		n++
		if verbose {
			log.Printf("%v: %2d/%d %v", d, n, len(dl.Steps), s)
		}
	}

	if err := load.Download(client, d.Address, dl.Steps, config); err != nil {
		return err
	}

	log.Printf("%v: done in %v", d, time.Since(start).Round(time.Millisecond))

	return nil
}

// compare reads what a full download writes and prints where the device differs.
func compare(line *gateway.Line, d *knxproj.Device) error {
	dl, err := d.Download(knxproj.Full)
	if err != nil {
		return err
	}

	total := 0
	for _, r := range dl.Regions {
		total += len(r.Data)
	}

	log.Printf("%v: reading %d regions, %d bytes", d, len(dl.Regions), total)

	client := transport.NewClient(line, transport.DefaultConfig)
	defer client.Close()

	start := time.Now()

	config := dl.Config()
	config.MaxData = maxData

	mismatches, err := load.Verify(client, d.Address, dl.Regions, config)
	if err != nil {
		return err
	}

	for _, m := range mismatches {
		r := m.Region
		where := fmt.Sprintf("%#04x", r.Address)

		switch {
		case r.Property != 0:
			where = fmt.Sprintf("property %d/%d", r.Object, r.Property)
		case r.Relative:
			where = fmt.Sprintf("segment of object %d", r.Object)
		}

		if m.Err != nil {
			log.Printf("%v: %s (%s): %v", d, r.Name, where, m.Err)
		}

		diff := m.Differences()
		if len(diff) == 0 {
			continue
		}

		log.Printf("%v: %s (%s): %d of %d bytes differ", d, r.Name, where, len(diff), len(r.Data))

		if dumpDir != "" {
			if err := os.MkdirAll(dumpDir, 0o755); err != nil {
				return err
			}

			base := filepath.Join(dumpDir, fmt.Sprintf("%v_%s", d, strings.NewReplacer("/", "-", " ", "_", "(", "", ")", "").Replace(r.Name)))
			if err := os.WriteFile(base+".device.bin", m.Got, 0o644); err != nil {
				return err
			}

			if err := os.WriteFile(base+".project.bin", r.Data, 0o644); err != nil {
				return err
			}
		}

		for i, off := range diff {
			if i == 16 {
				log.Printf("    …")
				break
			}

			got := "--"
			if off < len(m.Got) {
				got = fmt.Sprintf("%02x", m.Got[off])
			}

			log.Printf("    +%-5d device %s, project %02x", off, got, r.Data[off])
		}
	}

	if len(mismatches) > 0 {
		return fmt.Errorf("%d of %d regions differ (%v)", len(mismatches), len(dl.Regions), time.Since(start).Round(time.Second))
	}

	log.Printf("%v: the device has what the project downloads (%v)", d, time.Since(start).Round(time.Second))

	return nil
}

func partText(part knxproj.Part) string {
	return map[knxproj.Part]string{
		knxproj.Full:                "application, parameters and group addresses",
		knxproj.Parameters:          "parameters",
		knxproj.Groups:              "group addresses",
		knxproj.ParametersAndGroups: "parameters and group addresses",
	}[part]
}

func list(p *knxproj.Project) {
	fmt.Printf("Project %q, %d devices\n", p.Name, len(p.Devices))

	for _, d := range p.Devices {
		app := "no application"
		if a, err := d.Application(); err == nil {
			app = fmt.Sprintf("%s (%04X %04X v%02X, mask %04X)", a.Name, a.Manufacturer(), a.Number, a.Version, a.Mask)
		} else if d.ProgramRef != "" {
			app = err.Error()
		}

		serial := ""
		if d.Serial != nil {
			serial = fmt.Sprintf(" serial %x", d.Serial[:])
		}

		name := ""
		if d.Name != "" {
			name = " " + d.Name
		}

		fmt.Printf("  %-9v%s %s%s\n", d, name, app, serial)
	}
}

func print(p *knxproj.Project, d *knxproj.Device, part knxproj.Part) error {
	dl, err := d.Download(part)
	if err != nil {
		return err
	}

	img := dl.Image
	a := img.Application
	v := a.ProgramVersion()

	fmt.Printf("%v %s: %s, program version % x, mask %04X\n", d, d.Name, a.Name, v[:], a.Mask)

	fmt.Printf("  Group addresses (%d):\n", len(img.Addresses))
	for i, ga := range img.Addresses {
		fmt.Printf("    %3d  %-9v %s\n", i+1, ga, p.GroupAddresses[ga])
	}

	fmt.Printf("  Associations (%d):\n", len(img.Associations))
	for _, as := range img.Associations {
		ga := img.Addresses[as.TSAP-1]
		fmt.Printf("    %-9v → object %d %s\n", ga, as.ASAP, a.ObjectName(int(as.ASAP)))
	}

	fmt.Printf("  Group objects (%d):\n", len(img.Descriptors))
	for i, desc := range img.Descriptors {
		fmt.Printf("    %3d  %04X %-6s %s\n", i+1, desc, flags(desc), a.ObjectName(i+1))
	}

	for lsm, seg := range img.Segments {
		fmt.Printf("  Parameters (load state machine %d, %d bytes): % x\n", lsm, len(seg), seg)
	}

	for _, seg := range img.Memory {
		head := seg.Data[:min(len(seg.Data), 24)]
		fmt.Printf("  Segment %#04x, %d bytes: % x…\n", seg.Address, len(seg.Data), head)
	}

	fmt.Printf("  Steps of the download %s:\n", part)
	for i, s := range dl.Steps {
		opt := ""
		if s.Optional {
			opt = " (optional)"
		}

		fmt.Printf("    %2d  %v%s\n", i+1, s, opt)
	}

	return nil
}

func flags(desc uint16) string {
	var b strings.Builder

	for _, f := range []struct {
		bit  uint
		flag byte
	}{{10, 'C'}, {11, 'R'}, {12, 'W'}, {14, 'T'}, {15, 'U'}, {13, 'I'}} {
		if desc&(1<<f.bit) != 0 {
			b.WriteByte(f.flag)
		}
	}

	return b.String()
}
