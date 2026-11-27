package script

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"go.starlark.net/starlark"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
)

// The XML of a product database can also be written element by element, as the decompiler of
// product databases (package ets/product/decompile) writes it, in the style of KNX MT:
//
//	ids("M-00B6_A-4347-01-0029_")
//
//	p = Parameter(Id = "@P-1", Name = "Mode", ParameterType = "@PT-1", Text = "Mode", Value = "0")(
//	    Memory(CodeSegment = "@RS-04-00000", Offset = "0", BitOffset = "0"),
//	)
//
//	output("M-00B6/M-00B6_A-4347-01-0029.xml", KNX(...)(...))
//
// Each element of the schemas of ETS (Elements) has a constructor of its name, and tags(name, ...)
// returns constructors of others: the keyword arguments are the attributes, in
// their order (_attrs = {...} for names that are not Starlark identifiers, _text = "..." for the
// text, _cdata = True to write it as a CDATA section), and calling an element adds its children: elements, lists of them, None for none. An
// attribute value "@X" is the prefix of ids() followed by X ("@@" for an @). el(name, ...) is a
// constructor of any element, tr(ref, Text = ...) a TranslationElement with its Translations,
// blob(file) the content of a file next to the script, and output(path, element) writes the
// element as a file of the database. par, ref, obj and oref return the IDs of parameters and group
// objects by name (registry).

// A File is a file of a product database that a script writes with output().
type File struct {
	Path string // in the database, e.g. M-00B6/Hardware.xml
	Root *raw.Element
}

const prefixKey = "ids"

func rawBuiltins() starlark.StringDict {
	return starlark.StringDict{
		"tags":   starlark.NewBuiltin("tags", newTags),
		"el":     starlark.NewBuiltin("el", newElement),
		"tr":     starlark.NewBuiltin("tr", newTranslation),
		"ids":    starlark.NewBuiltin("ids", setPrefix),
		"blob":   starlark.NewBuiltin("blob", readBlob),
		"output": starlark.NewBuiltin("output", output),
		"par":    starlark.NewBuiltin("par", lookup),
		"ref":    starlark.NewBuiltin("ref", lookup),
		"obj":    starlark.NewBuiltin("obj", lookup),
		"oref":   starlark.NewBuiltin("oref", lookup),
	}
}

// A registry has the IDs of the parameters and group objects of an application program, so that
// scripts can refer to them by name: par(name) is the Id of the Parameter of that Name, ref(name, k)
// that of its k-th ParameterRef (from 0, the first by default), obj(number) the Id of the
// ComObject of that Number and oref(number, k) that of its k-th ComObjectRef. They find the
// elements made so far under the prefix of ids().
type registry struct {
	params, objects map[string][]string // Name or Number: Ids
	refs            map[string][]string // Id of the Parameter or ComObject: Ids of its refs
}

func (l *loader) registry(thread *starlark.Thread) *registry {
	prefix, _ := thread.Local(prefixKey).(string)

	r := l.registries[prefix]
	if r == nil {
		r = &registry{params: map[string][]string{}, objects: map[string][]string{}, refs: map[string][]string{}}
		l.registries[prefix] = r
	}

	return r
}

func register(thread *starlark.Thread, e *raw.Element) {
	l, ok := thread.Local(productsKey).(*loader)
	if !ok {
		return
	}

	id := e.Attr("Id")
	if id == "" {
		return
	}

	r := l.registry(thread)

	switch e.Name {
	case "Parameter":
		if name := e.Attr("Name"); name != "" {
			r.params[name] = append(r.params[name], id)
		}
	case "ComObject":
		if n := e.Attr("Number"); n != "" {
			r.objects[n] = append(r.objects[n], id)
		}
	case "ParameterRef", "ComObjectRef":
		if ref := e.Attr("RefId"); ref != "" {
			r.refs[ref] = append(r.refs[ref], id)
		}
	}
}

func lookup(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var key starlark.Value
	k := 0

	switch fn.Name() {
	case "par", "obj":
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 1, &key); err != nil {
			return nil, err
		}
	default:
		if err := starlark.UnpackPositionalArgs(fn.Name(), args, kwargs, 1, &key, &k); err != nil {
			return nil, err
		}
	}

	var name string

	switch v := key.(type) {
	case starlark.String:
		name = string(v)
	case starlark.Int:
		name = v.String()
	default:
		return nil, fmt.Errorf("%s: %s is not a name", fn.Name(), key)
	}

	l := thread.Local(productsKey).(*loader)
	r := l.registry(thread)

	ids := r.params
	what := "Parameter of Name"

	if fn.Name() == "obj" || fn.Name() == "oref" {
		ids, what = r.objects, "ComObject of Number"
	}

	found := ids[name]

	switch len(found) {
	case 0:
		return nil, fmt.Errorf("%s: no %s %q so far", fn.Name(), what, name)
	case 1:
	default:
		return nil, fmt.Errorf("%s: %d of %s %q", fn.Name(), len(found), what, name)
	}

	if fn.Name() == "par" || fn.Name() == "obj" {
		return starlark.String(found[0]), nil
	}

	refs := r.refs[found[0]]
	if k < 0 || k >= len(refs) {
		return nil, fmt.Errorf("%s: %s %q has %d refs so far, not %d", fn.Name(), what, name, len(refs), k+1)
	}

	return starlark.String(refs[k]), nil
}

func newTags(_ *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(kwargs) > 0 {
		return nil, fmt.Errorf("%s: names only", fn.Name())
	}

	var constructors starlark.Tuple

	for _, a := range args {
		name, ok := starlark.AsString(a)
		if !ok || name == "" {
			return nil, fmt.Errorf("%s: %s is not a name", fn.Name(), a)
		}

		constructors = append(constructors, constructor(name))
	}

	if len(constructors) == 1 {
		return constructors[0], nil
	}

	return constructors, nil
}

// constructor returns the constructor of the elements of a name.
func constructor(name string) *starlark.Builtin {
	return starlark.NewBuiltin(name, func(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		if len(args) > 0 {
			return nil, fmt.Errorf("%s: attributes are keyword arguments; add children by calling the element", name)
		}

		return makeElement(thread, name, kwargs)
	})
}

func newElement(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("%s: the name of the element, then its attributes", fn.Name())
	}

	name, ok := starlark.AsString(args[0])
	if !ok || name == "" {
		return nil, fmt.Errorf("%s: %s is not a name", fn.Name(), args[0])
	}

	return makeElement(thread, name, kwargs)
}

func makeElement(thread *starlark.Thread, name string, kwargs []starlark.Tuple) (*elementValue, error) {
	e := &raw.Element{Name: name}
	prefix, _ := thread.Local(prefixKey).(string)

	value := func(attr string, v starlark.Value) (string, error) {
		var s string

		switch v := v.(type) {
		case starlark.String:
			s = string(v)
		case starlark.Int:
			s = v.String()
		default:
			return "", fmt.Errorf("%s: %s is %s, not a string", name, attr, v.Type())
		}

		if strings.HasPrefix(s, "@@") {
			return s[1:], nil
		}

		if strings.HasPrefix(s, "@") {
			if prefix == "" {
				return "", fmt.Errorf("%s: %s=%q needs ids() first", name, attr, s)
			}

			return prefix + s[1:], nil
		}

		return s, nil
	}

	for _, kv := range kwargs {
		key := string(kv[0].(starlark.String))

		switch key {
		case "_text":
			s, ok := starlark.AsString(kv[1])
			if !ok {
				return nil, fmt.Errorf("%s: _text is %s, not a string", name, kv[1].Type())
			}

			e.Text = s

		case "_cdata":
			b, ok := kv[1].(starlark.Bool)
			if !ok {
				return nil, fmt.Errorf("%s: _cdata is %s, not a bool", name, kv[1].Type())
			}

			e.CDATA = bool(b)

		case "_attrs":
			d, ok := kv[1].(*starlark.Dict)
			if !ok {
				return nil, fmt.Errorf("%s: _attrs is %s, not a dict", name, kv[1].Type())
			}

			for _, item := range d.Items() {
				k, ok := starlark.AsString(item[0])
				if !ok {
					return nil, fmt.Errorf("%s: _attrs has a key %s", name, item[0])
				}

				s, err := value(k, item[1])
				if err != nil {
					return nil, err
				}

				e.Attrs = append(e.Attrs, raw.Attr{Name: k, Value: s})
			}

		default:
			s, err := value(key, kv[1])
			if err != nil {
				return nil, err
			}

			e.Attrs = append(e.Attrs, raw.Attr{Name: key, Value: s})
		}
	}

	register(thread, e)

	return &elementValue{e: e}, nil
}

// newTranslation makes a TranslationElement: tr("@P-1", Text = "Ein") is
// <TranslationElement RefId="..."><Translation AttributeName="Text" Text="Ein" /></TranslationElement>.
func newTranslation(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("%s: the RefId, then the translated attributes", fn.Name())
	}

	te, err := makeElement(thread, "TranslationElement", []starlark.Tuple{{starlark.String("RefId"), args[0]}})
	if err != nil {
		return nil, err
	}

	for _, kv := range kwargs {
		attr := kv[0].(starlark.String)
		if s, ok := kv[0].(starlark.String); ok && s == "_attrs" {
			d, ok := kv[1].(*starlark.Dict)
			if !ok {
				return nil, fmt.Errorf("%s: _attrs is %s, not a dict", fn.Name(), kv[1].Type())
			}

			for _, item := range d.Items() {
				t, err := makeElement(thread, "Translation", []starlark.Tuple{{starlark.String("AttributeName"), item[0]}, {starlark.String("Text"), item[1]}})
				if err != nil {
					return nil, err
				}

				te.e.Children = append(te.e.Children, t.e)
			}

			continue
		}

		t, err := makeElement(thread, "Translation", []starlark.Tuple{{starlark.String("AttributeName"), attr}, {starlark.String("Text"), kv[1]}})
		if err != nil {
			return nil, err
		}

		te.e.Children = append(te.e.Children, t.e)
	}

	return te, nil
}

func setPrefix(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var prefix string
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "prefix", &prefix); err != nil {
		return nil, err
	}

	thread.SetLocal(prefixKey, prefix)

	return starlark.None, nil
}

func readBlob(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "file", &name); err != nil {
		return nil, err
	}

	if filepath.IsAbs(name) || strings.Contains(name, "..") {
		return nil, fmt.Errorf("%s %q: only files of the folder of the script", fn.Name(), name)
	}

	l := thread.Local(productsKey).(*loader)

	data, err := l.read(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", fn.Name(), err)
	}

	return starlark.String(data), nil
}

func output(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var path string
	var root *elementValue

	if err := starlark.UnpackArgs(fn.Name(), args, kwargs, "path", &path, "element", &root); err != nil {
		return nil, err
	}

	if filepath.IsAbs(path) || strings.Contains(path, "..") || strings.Contains(path, "\\") {
		return nil, fmt.Errorf("%s %q: a path in the database, e.g. M-00FA/Hardware.xml", fn.Name(), path)
	}

	l := thread.Local(productsKey).(*loader)
	for _, f := range l.files {
		if f.Path == path {
			return nil, fmt.Errorf("%s: %s twice", fn.Name(), path)
		}
	}

	l.files = append(l.files, File{Path: path, Root: root.e})

	return starlark.None, nil
}

// elementValue is an element; calling it adds children.
type elementValue struct {
	object
	e *raw.Element
}

func (v *elementValue) String() string { return fmt.Sprintf("<%s>", v.e.Name) }
func (v *elementValue) Type() string   { return "element" }
func (v *elementValue) Name() string   { return v.e.Name }

func (v *elementValue) Hash() (uint32, error) {
	return 0, errors.New("unhashable: element")
}

func (v *elementValue) CallInternal(_ *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(kwargs) > 0 {
		return nil, fmt.Errorf("%s: children are positional; attributes go to the constructor", v.e.Name)
	}

	if v.e.Text != "" {
		return nil, fmt.Errorf("%s has text, not children", v.e.Name)
	}

	var add func(x starlark.Value) error
	add = func(x starlark.Value) error {
		switch x := x.(type) {
		case *elementValue:
			v.e.Children = append(v.e.Children, x.e)
		case starlark.NoneType:
		case starlark.Indexable:
			for i := 0; i < x.Len(); i++ {
				if err := add(x.Index(i)); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("%s: a child is %s, not an element", v.e.Name, x.Type())
		}

		return nil
	}

	for _, a := range args {
		if err := add(a); err != nil {
			return nil, err
		}
	}

	return v, nil
}

func (v *elementValue) Attr(name string) (starlark.Value, error) {
	switch name {
	case "name":
		return starlark.String(v.e.Name), nil
	case "children":
		list := make([]starlark.Value, len(v.e.Children))
		for i, c := range v.e.Children {
			list[i] = &elementValue{e: c}
		}

		return starlark.NewList(list), nil
	}

	for _, a := range v.e.Attrs {
		if a.Name == name {
			return starlark.String(a.Value), nil
		}
	}

	return nil, nil
}

func (v *elementValue) AttrNames() []string {
	names := []string{"children", "name"}
	for _, a := range v.e.Attrs {
		names = append(names, a.Name)
	}

	return names
}
