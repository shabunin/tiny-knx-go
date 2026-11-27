//go:build !tinygo

// Command knxprod writes the product database (.knxprod) of products described in Starlark
// scripts (.star, package ets/product/script) or in Go (the products of knxvbus -sim, by name):
// the manufacturer folder M-00FA with the catalog, the hardware and the application programs, and
// knx_master.xml taken from a product database or project of the same schema (project/20, as the
// product databases for ETS 5.7 and 6.0 have it). On Windows with ETS installed, knxprod-sign.ps1
// signs the folder and packs the .knxprod that ETS imports:
//
//	knxprod -master Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o tkbio4 products/bio/bio.star
//	powershell -NoProfile -ExecutionPolicy Bypass -File knxprod-sign.ps1 tkbio4 TKBIO4.knxprod
//
// -zip packs the folder unsigned, which knxedit -import takes (ETS does not), and -xml writes one
// product as one file for OpenKNXproducer. -go writes the firmware side of a product as a Go
// package that TinyGo compiles (ets/product WriteGo), named after its folder:
//
//	knxprod -go products/bio/tkbio4/tkbio4.go products/bio/bio.star
//
// -decompile writes the product database given as a Starlark script that compiles back to its XML,
// element for element (package ets/product/decompile), with the files of its long texts, into the
// folder of -o. knxprod compiles such a script, and any that writes files with output(), into the
// folder of -o, which knxprod-sign.ps1 signs as it signs ours:
//
//	knxprod -decompile -o quad Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod
//	knxprod -master Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o quad-xml quad/Quad_Plus_1.6_EIFAItR_ETS5_Cert.star
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/decompile"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/script"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/logo"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/vbus"
)

// products are the products knxprod knows, by name: those of knxvbus -sim, bio among them.
func products() map[string]*product.Product {
	m := map[string]*product.Product{}
	for name, p := range vbus.Products {
		m[name] = p
	}

	return m
}

func main() {
	out := flag.String("o", "knxprod", "the folder to write")
	master := flag.String("master", "", "an ETS project (.knxproj), product database (.knxprod) or knx_master.xml to take knx_master.xml from")
	zipName := flag.String("zip", "", "also pack the folder into this file, unsigned")
	xmlName := flag.String("xml", "", "write the one product as one XML file instead, for OpenKNXproducer")
	goName := flag.String("go", "", "write the firmware side of the one product as Go code to this file instead, its package named after the folder")
	decompileFlag := flag.Bool("decompile", false, "write the product database (.knxprod) given as a Starlark script into the folder of -o instead")
	flag.Usage = func() {
		names := make([]string, 0)
		for name := range products() {
			names = append(names, name)
		}

		sort.Strings(names)
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: knxprod [options] PRODUCT|SCRIPT.star...\n       knxprod -decompile [-o folder] DATABASE.knxprod\n\nProducts: %s\n\nOptions:\n", strings.Join(names, ", "))
		flag.PrintDefaults()
	}
	logo.Print()
	flag.Parse()

	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	if *decompileFlag {
		if flag.NArg() != 1 {
			log.Fatal("-decompile takes one product database")
		}

		if err := decompileFile(flag.Arg(0), *out); err != nil {
			log.Fatal(err)
		}

		return
	}

	var list []*product.Product

	var files []script.File

	for _, name := range flag.Args() {
		if strings.HasSuffix(name, ".star") {
			r, err := script.Run(name, nil)
			if err != nil {
				log.Fatal(err)
			}

			list = append(list, r.Products...)
			files = append(files, r.Files...)

			continue
		}

		p, ok := products()[name]
		if !ok {
			log.Fatalf("Unknown product %q", name)
		}

		list = append(list, p)
	}

	if len(files) > 0 && (*goName != "" || *xmlName != "") {
		log.Fatal("-go and -xml write products, not the files of output()")
	}

	if *goName != "" {
		if len(list) != 1 {
			log.Fatal("-go writes one product")
		}

		abs, err := filepath.Abs(*goName)
		if err != nil {
			log.Fatal(err)
		}

		var b bytes.Buffer
		if err := list[0].WriteGo(&b, filepath.Base(filepath.Dir(abs))); err != nil {
			log.Fatal(err)
		}

		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			log.Fatal(err)
		}

		if err := os.WriteFile(abs, b.Bytes(), 0o644); err != nil {
			log.Fatal(err)
		}

		log.Printf("Wrote %s", *goName)

		return
	}

	if *xmlName != "" {
		if len(list) != 1 {
			log.Fatal("-xml writes one product")
		}

		var b bytes.Buffer
		if err := list[0].WriteXML(&b); err != nil {
			log.Fatal(err)
		}

		if err := os.WriteFile(*xmlName, b.Bytes(), 0o644); err != nil {
			log.Fatal(err)
		}

		return
	}

	if len(list) > 0 {
		if err := product.WriteFiles(*out, list...); err != nil {
			log.Fatal(err)
		}
	}

	for _, f := range files {
		name := filepath.Join(*out, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			log.Fatal(err)
		}

		if err := os.WriteFile(name, f.Root.Bytes(), 0o644); err != nil {
			log.Fatal(err)
		}
	}

	var masterData []byte

	if *master != "" {
		data, err := readMaster(*master)
		if err != nil {
			log.Fatal(err)
		}

		// The master data of a database are of the schema of its files.
		namespace := product.Namespace
		if len(list) == 0 && len(files) > 0 {
			namespace = files[0].Root.Attr("xmlns")
		}

		if !bytes.Contains(data[:min(len(data), 512)], []byte(`xmlns="`+namespace+`"`)) {
			log.Fatalf("%s: knx_master.xml is not of the schema %s; take it from a product database of that schema, e.g. one for ETS 5", *master, namespace)
		}

		if err := os.WriteFile(filepath.Join(*out, "knx_master.xml"), data, 0o644); err != nil {
			log.Fatal(err)
		}

		masterData = data
	} else {
		log.Print("No -master: the folder has no knx_master.xml, which signing needs")
	}

	for _, p := range list {
		log.Printf("%s %s: application %s, %d bytes of parameters, %d group objects", p.OrderNumber, p.Name, p.AppID(),
			p.ParamSize(), len(p.GroupObjects()))
	}

	if len(files) > 0 {
		log.Printf("%d files of output()", len(files))
	}

	if *zipName != "" && len(files) > 0 {
		log.Fatal("-zip packs products; pack the files of output() with knxprod-sign.ps1")
	}

	if *zipName != "" {
		var b bytes.Buffer
		if err := product.WriteZip(&b, masterData, list...); err != nil {
			log.Fatal(err)
		}

		if err := os.WriteFile(*zipName, b.Bytes(), 0o644); err != nil {
			log.Fatal(err)
		}
	}

	log.Printf("Wrote %s", *out)
}

// decompileFile writes the script of a product database and the files of its long texts.
func decompileFile(name, dir string) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}

	out, err := decompile.Knxprod(data, filepath.Base(name))
	if err != nil {
		return err
	}

	if out.Plain != "" {
		log.Printf("Without names and functions, as with them the script differs: %s", out.Plain)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	script := filepath.Join(dir, strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))+".star")
	if err := os.WriteFile(script, out.Script, 0o644); err != nil {
		return err
	}

	for blob, b := range out.Blobs {
		if err := os.WriteFile(filepath.Join(dir, blob), b, 0o644); err != nil {
			return err
		}
	}

	if len(out.Skipped) > 0 {
		log.Printf("Not in the script: %s", strings.Join(out.Skipped, ", "))
	}

	log.Printf("Wrote %s: %d lines, %d functions, %d files of long texts", script, bytes.Count(out.Script, []byte("\n")),
		bytes.Count(out.Script, []byte("\ndef ")), len(out.Blobs))

	return nil
}

// readMaster returns knx_master.xml, read from a file of that name or taken from an archive.
func readMaster(name string) ([]byte, error) {
	if strings.EqualFold(filepath.Ext(name), ".xml") {
		return os.ReadFile(name)
	}

	z, err := zip.OpenReader(name)
	if err != nil {
		return nil, err
	}
	defer z.Close()

	for _, f := range z.File {
		if strings.EqualFold(f.Name, "knx_master.xml") {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer r.Close()

			return io.ReadAll(r)
		}
	}

	return nil, errors.New(name + " has no knx_master.xml")
}
