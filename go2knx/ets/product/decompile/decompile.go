// Package decompile turns a product database (.knxprod) into a Starlark script of package
// ets/product/script that compiles back to the same XML, element for element (raw.Diff): a source
// of the product that can be read, compared between versions and changed.
//
// The script builds each file with the constructors of its elements, which carry the attributes
// of the XML as keyword arguments. IDs are written relative to the application or manufacturer
// ("@P-12_R-14"), the sections of the static and dynamic parts and the translations of each
// language are variables of their own, translations are written as tr(ref, Text = ...), and long
// texts (the data of segments, scripts) go to files next to the script.
//
// The dynamic part refers to parameters and group objects by name, ref("ContactType_1") and
// oref(12), with their texts and those of the values of when() in comments. Subtrees of the same
// structure, such as the channels of the inputs of a device, are a function of their index:
//
//	def channel_input_binary_input(i):
//	    return Channel(Name = "Input %d - Binary Input" % (1 + i), Number = 1 + i, Id = "@CH-%d" % (5 + 4 * i))(
//	        choose(ParamRefId = ref("Input%dType" % (1 + i)))(  # Input type
//	...
//	dynamic = Dynamic()([channel_input_binary_input(i) for i in range(4)], ...)
//
// Knxprod and Files compile the script they make and compare it with the database; should it
// differ, they write it without names and functions. Encrypted databases are not supported.
package decompile

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"testing/fstest"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/script"
)

// An Output is a decompiled product database: the script, and the files it reads with blob().
type Output struct {
	Script []byte
	Blobs  map[string][]byte

	// Skipped are the files of the database that the script does not make: knx_master.xml, the
	// signatures and files that are not XML (e.g. baggages).
	Skipped []string

	// Plain is why the script has no names and functions, "" if it has them.
	Plain string
}

// BlobSize is the length of a text from which it goes to a file of its own.
const BlobSize = 1024

// Knxprod decompiles a product database.
func Knxprod(data []byte, name string) (*Output, error) {
	files, skipped, err := zipFiles(data)
	if err != nil {
		return nil, err
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("%s: no manufacturer data (M-xxxx/*.xml): encrypted product databases are not supported", name)
	}

	out, err := Files(files, name)
	if err != nil {
		return nil, err
	}

	out.Skipped = skipped

	return out, nil
}

// zipFiles returns the XML files of the manufacturer folders of a database, and the others.
func zipFiles(data []byte) (map[string][]byte, []string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, err
	}

	files := map[string][]byte{}

	var skipped []string

	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}

		if !strings.HasPrefix(f.Name, "M-") || !strings.HasSuffix(f.Name, ".xml") || !strings.Contains(f.Name, "/") {
			skipped = append(skipped, f.Name)
			continue
		}

		r, err := f.Open()
		if err != nil {
			return nil, nil, err
		}

		b, err := io.ReadAll(r)
		r.Close()

		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", f.Name, err)
		}

		files[f.Name] = b
	}

	return files, skipped, nil
}

// Files decompiles the XML files of a product database, by their paths in it.
func Files(files map[string][]byte, name string) (*Output, error) {
	paths, roots, err := parse(files)
	if err != nil {
		return nil, err
	}

	out := generate(paths, roots, name, false)

	if err := check(out, paths, roots); err != nil {
		plain := generate(paths, roots, name, true)
		if err := check(plain, paths, roots); err != nil {
			return nil, fmt.Errorf("decompile %s: %w", name, err)
		}

		plain.Plain = err.Error()

		return plain, nil
	}

	return out, nil
}

// parse parses the files in the order of the script.
func parse(files map[string][]byte) ([]string, []*raw.Element, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}

	// The catalog and the hardware first, then the application programs.
	order := func(p string) int {
		switch path.Base(p) {
		case "Catalog.xml":
			return 0
		case "Hardware.xml":
			return 1
		}

		return 2
	}

	sort.Slice(paths, func(i, j int) bool {
		if order(paths[i]) != order(paths[j]) {
			return order(paths[i]) < order(paths[j])
		}

		return paths[i] < paths[j]
	})

	roots := make([]*raw.Element, len(paths))

	for i, p := range paths {
		root, err := raw.Parse(files[p])
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p, err)
		}

		roots[i] = root
	}

	return paths, roots, nil
}

// check compiles the script of out and compares its files with the originals.
func check(out *Output, paths []string, roots []*raw.Element) error {
	fsys := fstest.MapFS{"product.star": {Data: out.Script}}
	for name, b := range out.Blobs {
		fsys[name] = &fstest.MapFile{Data: b}
	}

	r, err := script.RunFS(fsys, "product.star")
	if err != nil {
		return err
	}

	if len(r.Files) != len(paths) {
		return fmt.Errorf("the script makes %d files, not %d", len(r.Files), len(paths))
	}

	for i, f := range r.Files {
		if f.Path != paths[i] {
			return fmt.Errorf("the script makes %s, not %s", f.Path, paths[i])
		}

		if d := raw.Diff(roots[i], f.Root); d != "" {
			return fmt.Errorf("%s: %s", f.Path, d)
		}
	}

	return nil
}

func generate(paths []string, roots []*raw.Element, name string, plain bool) *Output {
	g := &gen{
		plain:    plain,
		blobs:    map[string][]byte{},
		blobOf:   map[string]string{},
		names:    map[string]bool{},
		tags:     map[string]bool{},
		hashes:   map[*raw.Element]uint64{},
		contents: map[*raw.Element]uint64{},
		counts:   map[*raw.Element]int{},
	}

	var body bytes.Buffer

	for i, p := range paths {
		g.file(&body, p, roots[i])
	}

	var b bytes.Buffer

	fmt.Fprintf(&b, "# Decompiled from %s by knxprod -decompile. knxprod compiles it back to the\n", name)
	b.WriteString("# XML of the database, element for element: see package ets/product/script.\n\n")

	if len(g.tags) > 0 {
		tags := make([]string, 0, len(g.tags))
		for t := range g.tags {
			tags = append(tags, t)
		}

		sort.Strings(tags)

		// Elements that the schemas of ETS do not have.
		quoted := make([]string, len(tags))
		for i, t := range tags {
			quoted[i] = quote(t)
		}

		if len(tags) == 1 {
			fmt.Fprintf(&b, "%s = tags(%s)\n\n", tags[0], quoted[0])
		} else {
			fmt.Fprintf(&b, "%s = tags(%s)\n\n", strings.Join(tags, ", "), strings.Join(quoted, ", "))
		}
	}

	b.Write(body.Bytes())

	return &Output{Script: b.Bytes(), Blobs: g.blobs}
}
