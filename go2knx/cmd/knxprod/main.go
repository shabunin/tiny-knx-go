//go:build !tinygo

// Command knxprod writes the product database (.knxprod) of products described with package
// ets/product: the manufacturer folder M-00FA with the catalog, the hardware and the application
// programs, and knx_master.xml taken from a product database or project of the same schema
// (project/20, as the product databases for ETS 5.7 and 6.0 have it). On Windows with ETS installed,
// knxprod-sign.ps1 signs the folder and packs the .knxprod that ETS imports:
//
//	knxprod -master Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o tkbio4 bio
//	powershell -NoProfile -ExecutionPolicy Bypass -File knxprod-sign.ps1 tkbio4 TKBIO4.knxprod
//
// -zip packs the folder unsigned, which knxedit -import takes (ETS does not), and -xml writes one
// product as one file for OpenKNXproducer.
package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/logo"
	"github.com/shabunin/tiny-knx-go/go2knx/internal/vbus"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio"
)

// products are the products knxprod knows, by name.
func products() map[string]*product.Product {
	m := map[string]*product.Product{"bio": bio.Product}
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
	flag.Usage = func() {
		names := make([]string, 0)
		for name := range products() {
			names = append(names, name)
		}

		sort.Strings(names)
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: knxprod [options] PRODUCT...\n\nProducts: %s\n\nOptions:\n", strings.Join(names, ", "))
		flag.PrintDefaults()
	}
	logo.Print()
	flag.Parse()

	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}

	var list []*product.Product

	for _, name := range flag.Args() {
		p, ok := products()[name]
		if !ok {
			log.Fatalf("Unknown product %q", name)
		}

		list = append(list, p)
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

	if err := product.WriteFiles(*out, list...); err != nil {
		log.Fatal(err)
	}

	if *master != "" {
		data, err := readMaster(*master)
		if err != nil {
			log.Fatal(err)
		}

		// The master data of a database are of the schema of its files.
		if !bytes.Contains(data[:min(len(data), 512)], []byte(`xmlns="`+product.Namespace+`"`)) {
			log.Fatalf("%s: knx_master.xml is not of the schema %s; take it from a product database of that schema, e.g. one for ETS 5", *master, product.Namespace)
		}

		if err := os.WriteFile(filepath.Join(*out, "knx_master.xml"), data, 0o644); err != nil {
			log.Fatal(err)
		}
	} else {
		log.Print("No -master: the folder has no knx_master.xml, which signing needs")
	}

	for _, p := range list {
		log.Printf("%s %s: application %s, %d bytes of parameters, %d group objects", p.OrderNumber, p.Name, p.AppID(),
			p.ParamSize(), len(p.GroupObjects()))
	}

	if *zipName != "" {
		if err := pack(*out, *zipName); err != nil {
			log.Fatal(err)
		}
	}

	log.Printf("Wrote %s", *out)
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

// pack writes the files of dir into a zip archive.
func pack(dir, name string) error {
	var b bytes.Buffer
	z := zip.NewWriter(&b)

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		w, err := z.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}

		_, err = w.Write(data)

		return err
	})
	if err != nil {
		return err
	}

	if err := z.Close(); err != nil {
		return err
	}

	return os.WriteFile(name, b.Bytes(), 0o644)
}
