//go:build !tinygo

// Command knxedit changes ETS project archives without ETS: it imports product databases
// (.knxprod), adds devices, sets their parameters, adds group ranges and group addresses and
// links group objects with them, as the windows of ETS do.
//
//	knxedit project.knxproj                                  # list the products of the project
//	knxedit -import APEKCG2TP01.knxprod project.knxproj      # list the products of the database
//	knxedit -import APEKCG2TP01.knxprod -add 1.4.4=EK-CG2-TP -serial 00b62d030186 -loaded \
//	        -o new.knxproj project.knxproj                   # import it and add a device
//	knxedit -describe 1.4.4 project.knxproj                  # its parameters and group objects
//	knxedit -set '1.4.4:P-1_R-1=Push button' -range '1=Lights' -range '1/0=Living' \
//	        -ga '1/0/1=Ceiling light@1.001' -send 1.4.4:1=1/0/1 -o new.knxproj project.knxproj
//
// The product is an order number or a product ID. A new device gets the default parameters of its
// application, and what opening its Parameters window does in ETS (-open does that for a device
// added before). A parameter is set by its ParameterRef ID (P-1_R-1), its parameter ID (P-1), its
// Name or its text, to a value or the text of a choice; it must be shown when it is set, so the
// settings of a device go in order, and the Assigns of the dynamic section follow each. Scripts
// (ParameterCalculation) are not run: the outputs of one whose input changes must be set as well.
// -send links a group address first, so that the object sends to it; -link adds it after.
//
// The changes are made in this order: imports, devices, -open, -set, group ranges, group
// addresses, links. The files that are not changed are written back unchanged.
// ETS imports the result once the changed folders are signed again, on Windows with ETS installed:
//
//	powershell -NoProfile -ExecutionPolicy Bypass -File knxproj-sign.ps1 new.knxproj
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/knxproj"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/logo"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	var imports list

	flag.Var(&imports, "import", "import a product database (.knxprod); may be repeated")
	add := flag.String("add", "", "add a device: ADDRESS=PRODUCT, the product an order number or product ID")
	program := flag.String("program", "", "with -add, the application program, for a product with several")
	name := flag.String("name", "", "with -add, the name of the device")
	serial := flag.String("serial", "", "with -add, the serial number (12 hex digits)")
	loaded := flag.Bool("loaded", false, "with -add, the device has its individual address already")
	var opens, sets, ranges, gas, links, sends list

	describe := flag.String("describe", "", "print the parameters and group objects of the device at this address, after the changes")
	all := flag.Bool("all", false, "with -describe, the hidden parameters too")
	flag.Var(&opens, "open", "do what opening the Parameters window of the device at this address does in ETS; may be repeated")
	flag.Var(&sets, "set", "set a parameter: ADDRESS:PARAMETER=VALUE; may be repeated, in order")
	force := flag.Bool("force", false, "with -set, set hidden and read-only parameters too")
	flag.Var(&ranges, "range", "add a group range: MAIN=NAME or MAIN/MIDDLE=NAME; may be repeated")
	flag.Var(&gas, "ga", "add a group address: GA=NAME or GA=NAME@DPT (1.001, 9, DPST-1-1); may be repeated")
	flag.Var(&links, "link", "link a group object: ADDRESS:OBJECT=GA[,GA...], the object its number or O-n_R-m; may be repeated")
	flag.Var(&sends, "send", "as -link, with the first group address the one the object sends to")
	out := flag.String("o", "", "write the changed project to this file (may be the project itself); without changes, a copy through the archive writer")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: knxedit [options] PROJECT.knxproj\n\nOptions:\n")
		flag.PrintDefaults()
	}
	logo.Print()
	flag.Parse()

	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}

	e, err := knxproj.Edit(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}

	for _, f := range imports {
		products, err := e.Import(f)
		if err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Imported %s:\n", f)
		printProducts(products)
	}

	if *add != "" {
		addr, product, ok := strings.Cut(*add, "=")
		if !ok {
			log.Fatalf("-add %q: want ADDRESS=PRODUCT", *add)
		}

		ia, err := cemi.NewIndividualAddrString(addr)
		if err != nil {
			log.Fatalf("-add %q: %v", *add, err)
		}

		nd := knxproj.NewDevice{Address: ia, Product: product, Program: *program, Name: *name, AddressLoaded: *loaded}

		if *serial != "" {
			b, err := hex.DecodeString(strings.ReplaceAll(*serial, ":", ""))
			if err != nil || len(b) != 6 {
				log.Fatalf("-serial %q: want 12 hex digits", *serial)
			}

			nd.Serial = &apdu.SerialNumber{}
			copy(nd.Serial[:], b)
		}

		p, err := e.AddDevice(nd)
		if err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Added %s: %s %s\n", ia, p.OrderNumber, p.Text)
	}

	for _, s := range opens {
		ia := address(s)

		changed, err := e.OpenParameters(ia)
		if err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Opened the parameters of %s\n", ia)
		printChanged(changed)
	}

	// The settings of a device in one go, in order: the outputs of a calculation may follow
	// its inputs.
	var devices []cemi.IndividualAddr
	settings := make(map[cemi.IndividualAddr][]knxproj.Setting)

	for _, s := range sets {
		dev, setting, ok := strings.Cut(s, ":")
		key, value, ok2 := strings.Cut(setting, "=")
		if !ok || !ok2 {
			log.Fatalf("-set %q: want ADDRESS:PARAMETER=VALUE", s)
		}

		ia := address(dev)
		if settings[ia] == nil {
			devices = append(devices, ia)
		}

		settings[ia] = append(settings[ia], knxproj.Setting{Key: key, Value: value})
	}

	for _, ia := range devices {
		changed, err := e.SetParameters(ia, settings[ia], *force)
		if err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Set %s:\n", ia)
		printChanged(changed)
	}

	for _, s := range ranges {
		at, name, ok := strings.Cut(s, "=")
		mainText, middleText, hasMiddle := strings.Cut(at, "/")

		main, err := strconv.Atoi(mainText)
		middle := -1
		if hasMiddle && err == nil {
			middle, err = strconv.Atoi(middleText)
		}

		if !ok || err != nil {
			log.Fatalf("-range %q: want MAIN=NAME or MAIN/MIDDLE=NAME", s)
		}

		if err := e.AddGroupRange(main, middle, name); err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Added the group range %s %q\n", at, name)
	}

	for _, s := range gas {
		at, rest, ok := strings.Cut(s, "=")
		name, dpt, _ := strings.Cut(rest, "@")

		ga, err := cemi.NewGroupAddrString(at)
		if !ok || err != nil {
			log.Fatalf("-ga %q: want GA=NAME or GA=NAME@DPT", s)
		}

		if err := e.AddGroupAddress(ga, name, dpt); err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Added the group address %s %q %s\n", ga, name, dpt)
	}

	for _, group := range []struct {
		specs   list
		sending bool
	}{{sends, true}, {links, false}} {
		for _, s := range group.specs {
			dev, rest, ok := strings.Cut(s, ":")
			object, list, ok2 := strings.Cut(rest, "=")
			if !ok || !ok2 {
				log.Fatalf("-link %q: want ADDRESS:OBJECT=GA[,GA...]", s)
			}

			ia := address(dev)

			for i, g := range strings.Split(list, ",") {
				ga, err := cemi.NewGroupAddrString(g)
				if err != nil {
					log.Fatalf("-link %q: bad group address %q", s, g)
				}

				sending := i == 0 && group.sending
				if err := e.Link(ia, object, ga, sending); err != nil {
					log.Fatal(err)
				}

				fmt.Printf("Linked %s object %s with %s%s\n", ia, object, ga, map[bool]string{true: ", sending"}[sending])
			}
		}
	}

	if *describe != "" {
		view, err := e.Describe(address(*describe))
		if err != nil {
			log.Fatal(err)
		}

		printView(view, *all)
	}

	if !e.Changed() && *out == "" {
		if *describe != "" {
			return
		}

		products, err := e.Products()
		if err != nil {
			log.Fatal(err)
		}

		fmt.Printf("Products of %s:\n", flag.Arg(0))
		printProducts(products)

		return
	}

	if *out == "" {
		log.Fatal("give -o FILE to write the changed project (-o with the project itself overwrites it)")
	}

	if err := e.Save(*out); err != nil {
		log.Fatal(err)
	}

	// The result must read as a project, with the new device downloadable.
	p, err := knxproj.Open(*out)
	if err != nil {
		log.Fatalf("%s does not read back: %v", *out, err)
	}
	defer p.Close()

	fmt.Printf("Wrote %s: %d devices\n", *out, len(p.Devices))

	if *add != "" {
		addr, _, _ := strings.Cut(*add, "=")
		ia, _ := cemi.NewIndividualAddrString(addr)

		if d := p.Device(ia); d == nil {
			log.Fatalf("%s: device %s is missing", *out, ia)
		} else if _, err := d.Download(knxproj.Full); err != nil {
			fmt.Printf("Note: knxprog cannot download %s: %v\n", ia, err)
		}
	}
}

func address(s string) cemi.IndividualAddr {
	ia, err := cemi.NewIndividualAddrString(s)
	if err != nil {
		log.Fatalf("bad individual address %q: %v", s, err)
	}

	return ia
}

func printChanged(changed []knxproj.Changed) {
	for _, c := range changed {
		calc := ""
		if c.Calculation != "" {
			calc = fmt.Sprintf(" [calculation %s]", c.Calculation)
		}

		fmt.Printf("  %-6s %-16s %q = %s%s\n", c.By, c.Ref, c.Text, c.Value, calc)
	}
}

func printView(v *knxproj.DeviceView, all bool) {
	fmt.Printf("Device %s %q: %s\n\nParameters:\n", v.Address, v.Name, v.Application)

	var path string

	for _, p := range v.Parameters {
		if p.Access == "None" && !all {
			continue
		}

		var parts []string
		for _, s := range p.Path {
			parts = append(parts, strings.TrimSpace(s))
		}

		if at := strings.Join(parts, " > "); at != path {
			path = at
			fmt.Printf("\n  [%s]\n", path)
		}

		value := p.Value
		for _, c := range p.Choices {
			if c.Value == p.Value {
				value = fmt.Sprintf("%s (%s)", p.Value, c.Text)
			}
		}

		mark := " "
		if p.Stored {
			mark = "*"
		}

		access := ""
		if p.Access != "ReadWrite" {
			access = " access " + p.Access
		}

		fmt.Printf("  %s %-16s %-40q = %s%s\n", mark, p.Ref, strings.TrimSpace(p.Text), value, access)

		if len(p.Choices) > 0 {
			var cs []string
			for i, c := range p.Choices {
				if i == 6 && len(p.Choices) > 7 {
					cs = append(cs, fmt.Sprintf("… %d more", len(p.Choices)-6))
					break
				}

				cs = append(cs, c.Value+" "+c.Text)
			}

			fmt.Printf("      %-16s choices: %s\n", "", strings.Join(cs, " | "))
		} else {
			fmt.Printf("      %-16s %s, default %s\n", "", p.Type, p.Default)
		}
	}

	fmt.Printf("\nGroup objects (in use):\n")

	for _, o := range v.Objects {
		var gas []string
		for _, ga := range o.Links {
			gas = append(gas, ga.String())
		}

		fmt.Printf("  %4d %-14s %-30q %-24q %-8s %-12s %-6s %s\n", o.Number, o.Ref, o.Text, o.Function, o.Size, o.DPT, o.Flags, strings.Join(gas, " "))
	}
}

func printProducts(products []knxproj.Product) {
	for _, p := range products {
		fmt.Printf("  %-16s %s\n", p.OrderNumber, p.Text)
		fmt.Printf("  %-16s product %s\n", "", p.ID)

		for i := range p.Programs {
			fmt.Printf("  %-16s application %s (%s)\n", "", p.Applications[i], p.Programs[i])
		}
	}
}
