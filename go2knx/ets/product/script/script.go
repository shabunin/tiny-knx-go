// Package script describes products in Starlark, the Python dialect of Bazel, as kScript of
// Weinzierl does in Python. A script calls the same builder as Go code (package ets/product), so a
// product described either way has the same database, layout and generated firmware code:
//
//	p = product(name = "Binary input/output 4-fold", order_number = "TKBIO4", application = 0x7406, version = 0x10)
//
//	enabled = enum("Enabled", 1, [(0, "Disabled"), (1, "Enabled")])
//	seconds = number("Seconds", 16, 1, 65535)
//
//	g = p.page("General")
//	heartbeat = g.param("HeartbeatEnabled", "Heartbeat", enabled, 0)
//
//	def with_heartbeat(b):
//	    b.param("HeartbeatPeriod", "Heartbeat period (s)", seconds, 60)
//	    b.object("Heartbeat", "Trigger", "1.017", "CT")
//
//	g.when(heartbeat, 1, with_heartbeat)
//
//	def channel(ch, b):
//	    f = b.param("Function", "Function", function, 0)
//	    b.when(f, 1, lambda b: b.object("Input %d: Switch" % ch, "On/Off", "1.001", "CWTU"))
//
//	p.channels(4, "Channel %d", channel)
//
// Built-in functions: product(name, order_number, application, version), enum(name, bits, options)
// with options a list of (value, text) or a dict of value: text, number(name, bits, min, max).
// A product has page(text), channel(text) and channels(count, text, f), f called with the index
// of each channel from 1 and its page; a page has param(name, text, type, default),
// object(name, function, dpt, flags) with flags letters of CRWTUI, when(param, value, f) and
// when(param, [values], f), f called with the block in use for the values. load("other.star",
// "name") takes names from another script in the same folder, e.g. shared types. Loops and ifs
// may be at the top level.
package script

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/shabunin/tiny-knx-go/device"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
)

var fileOptions = &syntax.FileOptions{TopLevelControl: true, Set: true, While: true}

// LoadFile runs the script in a file and returns the products it describes, checked.
func LoadFile(name string) ([]*product.Product, error) {
	return Load(name, nil)
}

// Load runs a script and returns the products it describes, checked. src is the script, or nil
// to read the file name. Scripts it loads are read from the folder of name.
func Load(name string, src any) ([]*product.Product, error) {
	r, err := Run(name, src)
	if err != nil {
		return nil, err
	}

	if len(r.Products) == 0 {
		return nil, fmt.Errorf("%s: no product()", name)
	}

	return r.Products, nil
}

// A Result is what a script describes: products, or the files of a product database written
// element by element.
type Result struct {
	Products []*product.Product
	Files    []File
}

// Run runs a script and returns what it describes, the products checked. src is the script, or
// nil to read the file name.
func Run(name string, src any) (*Result, error) {
	return run(&loader{dir: filepath.Dir(name)}, name, src)
}

// RunFS runs the script name of a file system, which also has the scripts it loads and the files
// of its blob() calls.
func RunFS(fsys fs.FS, name string) (*Result, error) {
	src, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}

	return run(&loader{dir: path.Dir(name), fsys: fsys}, name, src)
}

func run(l *loader, name string, src any) (*Result, error) {
	l.modules = map[string]*module{}
	l.registries = map[string]*registry{}

	thread := &starlark.Thread{Name: name, Load: l.load}
	thread.SetLocal(productsKey, l)

	if _, err := starlark.ExecFileOptions(fileOptions, thread, name, src, builtins()); err != nil {
		return nil, describeError(err)
	}

	for _, p := range l.products {
		if err := p.Check(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}

	if len(l.products) == 0 && len(l.files) == 0 {
		return nil, fmt.Errorf("%s: no product() and no output()", name)
	}

	return &Result{Products: l.products, Files: l.files}, nil
}

// MustLoad is Load for scripts embedded in a program, which panics on an error.
func MustLoad(name string, src any) *product.Product {
	products, err := Load(name, src)
	if err != nil {
		panic(err)
	}

	if len(products) != 1 {
		panic(fmt.Sprintf("%s describes %d products", name, len(products)))
	}

	return products[0]
}

// describeError adds the Starlark backtrace to a script error.
func describeError(err error) error {
	var e *starlark.EvalError
	if errors.As(err, &e) {
		return errors.New(e.Backtrace())
	}

	return err
}

const productsKey = "products"

type module struct {
	globals starlark.StringDict
	err     error
}

// loader runs the scripts that a script loads, each once, and collects the products of all.
type loader struct {
	dir      string
	fsys     fs.FS              // nil: the files of the OS
	modules  map[string]*module // nil while running: a load cycle
	products []*product.Product
	files    []File

	// registries has the IDs of the elements made so far, by the prefix of ids().
	registries map[string]*registry
}

// read returns a file of the folder of the script.
func (l *loader) read(name string) ([]byte, error) {
	if l.fsys != nil {
		return fs.ReadFile(l.fsys, path.Join(l.dir, name))
	}

	return os.ReadFile(filepath.Join(l.dir, name))
}

func (l *loader) load(thread *starlark.Thread, name string) (starlark.StringDict, error) {
	if filepath.IsAbs(name) || strings.Contains(name, "..") {
		return nil, fmt.Errorf("load %q: only scripts of the same folder", name)
	}

	m, ok := l.modules[name]
	if ok && m == nil {
		return nil, fmt.Errorf("load %q: cycle", name)
	}

	if ok {
		return m.globals, m.err
	}

	l.modules[name] = nil

	path := filepath.Join(l.dir, name)

	src, err := l.read(name)
	if err != nil {
		l.modules[name] = &module{err: err}
		return nil, err
	}

	child := &starlark.Thread{Name: path, Load: l.load}
	child.SetLocal(productsKey, l)
	child.SetLocal(prefixKey, thread.Local(prefixKey))

	globals, err := starlark.ExecFileOptions(fileOptions, child, path, src, builtins())
	m = &module{globals: globals, err: describeError(err)}
	l.modules[name] = m

	return m.globals, m.err
}

func builtins() starlark.StringDict {
	b := starlark.StringDict{
		"product": starlark.NewBuiltin("product", newProduct),
		"enum":    starlark.NewBuiltin("enum", newEnum),
		"number":  starlark.NewBuiltin("number", newNumber),
	}

	for _, name := range Elements {
		b[name] = constructor(name)
	}

	for name, v := range rawBuiltins() {
		b[name] = v
	}

	return b
}

func newProduct(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name, order string
	var application, version int

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name, "order_number", &order,
		"application", &application, "version", &version); err != nil {
		return nil, err
	}

	if application < 0 || application > 0xffff || version < 0 || version > 0xff {
		return nil, fmt.Errorf("%s: application 0x%X or version 0x%X out of range", fn.Name(), application, version)
	}

	p := &product.Product{Name: name, OrderNumber: order, Application: uint16(application), Version: uint8(version)}

	l := thread.Local(productsKey).(*loader)
	l.products = append(l.products, p)

	return &productValue{p: p}, nil
}

func newEnum(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var bits int
	var options starlark.Value

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name, "bits", &bits, "options", &options); err != nil {
		return nil, err
	}

	var opts []product.Option

	add := func(v, text starlark.Value) error {
		value, err := starlark.AsInt32(v)
		if err != nil {
			return fmt.Errorf("%s %s: option value: %w", fn.Name(), name, err)
		}

		s, ok := starlark.AsString(text)
		if !ok {
			return fmt.Errorf("%s %s: option %d: the text is %s, not a string", fn.Name(), name, value, text.Type())
		}

		opts = append(opts, product.Option{Value: value, Text: s})

		return nil
	}

	switch o := options.(type) {
	case *starlark.Dict:
		for _, item := range o.Items() {
			if err := add(item[0], item[1]); err != nil {
				return nil, err
			}
		}

	case starlark.Indexable:
		for i := 0; i < o.Len(); i++ {
			pair, ok := o.Index(i).(starlark.Tuple)
			if !ok || len(pair) != 2 {
				return nil, fmt.Errorf("%s %s: option %d is not a (value, text) pair", fn.Name(), name, i)
			}

			if err := add(pair[0], pair[1]); err != nil {
				return nil, err
			}
		}

	default:
		return nil, fmt.Errorf("%s %s: options must be a list of (value, text) or a dict, not %s", fn.Name(), name, options.Type())
	}

	t := product.Enum(name, bits, opts...)
	if err := t.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", fn.Name(), err)
	}

	return &typeValue{t: t}, nil
}

func newNumber(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var bits, minimum, maximum int

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name, "bits", &bits, "min", &minimum, "max", &maximum); err != nil {
		return nil, err
	}

	t := product.Number(name, bits, minimum, maximum)
	if err := t.Check(); err != nil {
		return nil, fmt.Errorf("%s: %w", fn.Name(), err)
	}

	return &typeValue{t: t}, nil
}

// object is what the Starlark values share: they are not hashable, and freezing them does not
// change the product they build.
type object struct{}

func (object) Freeze()              {}
func (object) Truth() starlark.Bool { return true }

// attrs is HasAttrs for a value with methods.
type attrs map[string]*starlark.Builtin

func (a attrs) Attr(name string) (starlark.Value, error) {
	if b, ok := a[name]; ok {
		return b, nil
	}

	return nil, nil
}

func (a attrs) AttrNames() []string {
	names := make([]string, 0, len(a))
	for name := range a {
		names = append(names, name)
	}

	sort.Strings(names)

	return names
}

// productValue is a product.
type productValue struct {
	object
	p *product.Product
}

func (v *productValue) String() string { return fmt.Sprintf("product(%q)", v.p.OrderNumber) }
func (v *productValue) Type() string   { return "product" }

func (v *productValue) Hash() (uint32, error) {
	return 0, errors.New("unhashable: product")
}

func (v *productValue) methods() attrs {
	return attrs{
		"page": starlark.NewBuiltin("page", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var text string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "text", &text); err != nil {
				return nil, err
			}

			return &blockValue{b: v.p.Block(text)}, nil
		}),

		"channel": starlark.NewBuiltin("channel", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var text string
			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "text", &text); err != nil {
				return nil, err
			}

			return &blockValue{b: v.p.Channel(text)}, nil
		}),

		"channels": starlark.NewBuiltin("channels", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var count int
			var text string
			var f starlark.Callable

			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "count", &count, "text", &text, "f", &f); err != nil {
				return nil, err
			}

			if count < 1 || strings.Count(text, "%d") != 1 {
				return nil, fmt.Errorf("%s: %d channels of %q: the text needs one %%d", fn.Name(), count, text)
			}

			var err error

			v.p.Channels(count, text, func(ch int, b *product.Block) {
				if err == nil {
					_, err = starlark.Call(thread, f, starlark.Tuple{starlark.MakeInt(ch), &blockValue{b: b}}, nil)
				}
			})

			return starlark.None, err
		}),
	}
}

func (v *productValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "name":
		return starlark.String(v.p.Name), nil
	case "order_number":
		return starlark.String(v.p.OrderNumber), nil
	}

	return v.methods().Attr(name)
}

func (v *productValue) AttrNames() []string {
	return append(v.methods().AttrNames(), "name", "order_number")
}

// blockValue is a page or the block of a when.
type blockValue struct {
	object
	b *product.Block
}

func (v *blockValue) String() string { return fmt.Sprintf("page(%q)", v.b.Text) }
func (v *blockValue) Type() string   { return "page" }

func (v *blockValue) Hash() (uint32, error) {
	return 0, errors.New("unhashable: page")
}

func (v *blockValue) methods() attrs {
	return attrs{
		"param": starlark.NewBuiltin("param", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name, text string
			var t *typeValue
			def := 0

			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name, "text", &text, "type", &t, "default?", &def); err != nil {
				return nil, err
			}

			if !t.t.Allows(def) {
				return nil, fmt.Errorf("%s %q: the default %d is not a value of type %q", fn.Name(), name, def, t.t.Name)
			}

			return &paramValue{p: v.b.Param(name, text, t.t, def)}, nil
		}),

		"object": starlark.NewBuiltin("object", func(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var name, function, dpt, flags string

			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "name", &name, "function", &function, "dpt", &dpt, "flags?", &flags); err != nil {
				return nil, err
			}

			f, err := parseFlags(flags)
			if err != nil {
				return nil, fmt.Errorf("%s %q: %w", fn.Name(), name, err)
			}

			v.b.Object(name, function, dpt, f)

			return starlark.None, nil
		}),

		"when": starlark.NewBuiltin("when", func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
			var param *paramValue
			var values starlark.Value
			var f starlark.Callable

			if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "param", &param, "values", &values, "f", &f); err != nil {
				return nil, err
			}

			var list []int

			if iter, ok := values.(starlark.Iterable); ok {
				it := iter.Iterate()
				defer it.Done()

				var x starlark.Value
				for it.Next(&x) {
					n, err := starlark.AsInt32(x)
					if err != nil {
						return nil, fmt.Errorf("%s %s: %w", fn.Name(), param.p.Name, err)
					}

					list = append(list, n)
				}
			} else {
				n, err := starlark.AsInt32(values)
				if err != nil {
					return nil, fmt.Errorf("%s %s: a value or a list of values: %w", fn.Name(), param.p.Name, err)
				}

				list = []int{n}
			}

			for _, n := range list {
				if !param.p.Type.Allows(n) {
					return nil, fmt.Errorf("%s %s: %d is not a value of type %q", fn.Name(), param.p.Name, n, param.p.Type.Name)
				}
			}

			var err error

			v.b.WhenIn(param.p, list, func(b *product.Block) {
				_, err = starlark.Call(thread, f, starlark.Tuple{&blockValue{b: b}}, nil)
			})

			return starlark.None, err
		}),
	}
}

func (v *blockValue) Attr(name string) (starlark.Value, error) {
	if name == "text" {
		return starlark.String(v.b.Text), nil
	}

	return v.methods().Attr(name)
}

func (v *blockValue) AttrNames() []string { return append(v.methods().AttrNames(), "text") }

// typeValue is a parameter type.
type typeValue struct {
	object
	t *product.Type
}

func (v *typeValue) String() string { return fmt.Sprintf("type(%q)", v.t.Name) }
func (v *typeValue) Type() string   { return "type" }

func (v *typeValue) Hash() (uint32, error) {
	return starlark.String(v.t.Name).Hash()
}

func (v *typeValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "name":
		return starlark.String(v.t.Name), nil
	case "bits":
		return starlark.MakeInt(v.t.Bits), nil
	}

	return nil, nil
}

func (v *typeValue) AttrNames() []string { return []string{"bits", "name"} }

// paramValue is a parameter, which a when depends on.
type paramValue struct {
	object
	p *product.Param
}

func (v *paramValue) String() string { return fmt.Sprintf("param(%q)", v.p.Name) }
func (v *paramValue) Type() string   { return "param" }

func (v *paramValue) Hash() (uint32, error) {
	return starlark.String(v.p.Name).Hash()
}

func (v *paramValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "name":
		return starlark.String(v.p.Name), nil
	case "default":
		return starlark.MakeInt(v.p.Default), nil
	}

	return nil, nil
}

func (v *paramValue) AttrNames() []string { return []string{"default", "name"} }

// parseFlags reads flags as ETS shows them, e.g. "CWTU".
func parseFlags(s string) (device.Flags, error) {
	var flags device.Flags

	for _, c := range s {
		switch c {
		case 'C':
			flags |= device.FlagCommunicate
		case 'R':
			flags |= device.FlagRead
		case 'W':
			flags |= device.FlagWrite
		case 'T':
			flags |= device.FlagTransmit
		case 'U':
			flags |= device.FlagUpdate
		case 'I':
			flags |= device.FlagInit
		default:
			return 0, fmt.Errorf("flag %q is not one of CRWTUI", c)
		}
	}

	return flags, nil
}
