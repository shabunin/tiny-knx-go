package decompile

import (
	"strings"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
)

// An index has the parameters and group objects of a file, as the registry of package script
// finds them, and their texts for comments.
type index struct {
	params  map[string]*target   // Parameters by Id
	objects map[string]*target   // ComObjects by Id
	refs    map[string]*refEntry // ParameterRefs and ComObjectRefs by Id
	names   map[string]int       // Parameters by Name
	numbers map[string]int       // ComObjects by Number
	enums   map[string]map[string]string
}

// A target is a Parameter (key its Name) or a ComObject (key its Number).
type target struct {
	key, name, text, typ string
	refs                 int
}

type refEntry struct {
	target *target
	object bool
	k      int
	text   string
}

func newIndex(root *raw.Element) *index {
	x := &index{
		params:  map[string]*target{},
		objects: map[string]*target{},
		refs:    map[string]*refEntry{},
		names:   map[string]int{},
		numbers: map[string]int{},
		enums:   map[string]map[string]string{},
	}

	var walk func(e *raw.Element)
	walk = func(e *raw.Element) {
		id := e.Attr("Id")

		switch e.Name {
		case "ParameterType":
			for _, c := range e.Children {
				if c.Name != "TypeRestriction" {
					continue
				}

				m := map[string]string{}
				for _, en := range c.Children {
					if en.Name == "Enumeration" {
						m[en.Attr("Value")] = en.Attr("Text")
					}
				}

				x.enums[id] = m
			}

		case "Parameter":
			if id != "" {
				name := e.Attr("Name")
				x.params[id] = &target{key: name, name: name, text: e.Attr("Text"), typ: e.Attr("ParameterType")}

				if name != "" {
					x.names[name]++
				}
			}

		case "ComObject":
			if id != "" {
				n := e.Attr("Number")
				x.objects[id] = &target{key: n, name: e.Attr("Name"), text: objectText(e)}

				if n != "" {
					x.numbers[n]++
				}
			}

		case "ParameterRef", "ComObjectRef":
			ref := e.Attr("RefId")

			t, object := x.params[ref], false
			if e.Name == "ComObjectRef" {
				t, object = x.objects[ref], true
			}

			if id != "" && t != nil {
				text := e.Attr("Text")
				if object {
					text = objectText(e)
				}

				x.refs[id] = &refEntry{target: t, object: object, k: t.refs, text: text}
				t.refs++
			}
		}

		for _, c := range e.Children {
			walk(c)
		}
	}

	walk(root)

	return x
}

func objectText(e *raw.Element) string {
	text, function := e.Attr("Text"), e.Attr("FunctionText")

	switch {
	case text == "":
		return function
	case function == "":
		return text
	}

	return text + ": " + function
}

// ref returns the entry of a ref that scripts can find by name, nil if they cannot.
func (x *index) ref(id string) *refEntry {
	r := x.refs[id]
	if r == nil || r.target.key == "" {
		return nil
	}

	if r.object && x.numbers[r.target.key] != 1 || !r.object && x.names[r.target.key] != 1 {
		return nil
	}

	return r
}

// name returns the name of what an ID refers to: a Parameter or ComObject, or their refs.
func (x *index) name(id string) string {
	if t := x.params[id]; t != nil {
		return t.name
	}

	if t := x.objects[id]; t != nil {
		return t.name
	}

	if r := x.refs[id]; r != nil {
		return r.target.name
	}

	return ""
}

// text returns the text of a ref: its own, else that of its parameter or object.
func (r *refEntry) textOf() string {
	if r.text != "" {
		return r.text
	}

	return r.target.text
}

// options returns the texts of the values of the parameter of a ref, nil if it has none.
func (x *index) options(ref string) map[string]string {
	r := x.refs[ref]
	if r == nil || r.object {
		return nil
	}

	return x.enums[r.target.typ]
}

// whenText returns the comment of the test of a when: the texts of its values.
func whenText(test string, options map[string]string) string {
	if options == nil || test == "" {
		return ""
	}

	var texts []string

	for _, v := range strings.Fields(test) {
		op := ""

		for _, o := range []string{"!=", "<=", ">=", "<", ">"} {
			if strings.HasPrefix(v, o) {
				op, v = o+" ", v[len(o):]
				break
			}
		}

		t, ok := options[v]
		if !ok {
			return ""
		}

		texts = append(texts, op+t)
	}

	return strings.Join(texts, ", ")
}
