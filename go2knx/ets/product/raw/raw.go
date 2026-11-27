// Package raw is the XML of product databases as a tree of elements, whatever their schema: it
// reads a file, writes it back as ETS writes XML, and compares two trees element by element (Diff),
// which is how the decompiler of product databases (package ets/product/decompile) proves that a
// script compiles to the database it came from.
package raw

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// An Element is an XML element: its attributes in order, and its children or its text (the
// files of ETS have no mixed content).
type Element struct {
	Name     string
	Attrs    []Attr
	Children []*Element
	Text     string
	CDATA    bool // the text is a CDATA section
}

// An Attr is an attribute. The names of namespaced ones have their prefix, e.g. xmlns:xsi.
type Attr struct {
	Name, Value string
}

// Attr returns the value of the named attribute, "" if it has none.
func (e *Element) Attr(name string) string {
	for _, a := range e.Attrs {
		if a.Name == name {
			return a.Value
		}
	}

	return ""
}

// Parse reads an XML document, with or without a byte order mark.
func Parse(data []byte) (*Element, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))

	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true

	var stack []*Element
	var root *Element

	// The text of an element, from the input: the decoder makes CRLF LF and does not tell CDATA.
	var text strings.Builder

	sections, cdata := 0, false
	offset := d.InputOffset()

	name := func(n xml.Name) string {
		if n.Space != "" {
			return n.Space + ":" + n.Local
		}

		return n.Local
	}

	for {
		tok, err := d.RawToken()
		if err == io.EOF {
			break
		}

		if err != nil {
			return nil, err
		}

		start := offset
		offset = d.InputOffset()

		switch t := tok.(type) {
		case xml.StartElement:
			e := &Element{Name: name(t.Name)}
			for _, a := range t.Attr {
				e.Attrs = append(e.Attrs, Attr{name(a.Name), a.Value})
			}

			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				if strings.TrimSpace(text.String()) != "" {
					return nil, fmt.Errorf("raw: %s has text and elements", parent.Name)
				}

				parent.Children = append(parent.Children, e)
			} else if root != nil {
				return nil, errors.New("raw: more than one root element")
			} else {
				root = e
			}

			stack = append(stack, e)
			text.Reset()

			sections, cdata = 0, false

		case xml.EndElement:
			e := stack[len(stack)-1]
			if len(e.Children) == 0 {
				e.Text = text.String()
				e.CDATA = cdata && sections == 1
			}

			stack = stack[:len(stack)-1]
			text.Reset()

		case xml.CharData:
			in := data[start:offset]
			if bytes.HasPrefix(in, []byte("<![CDATA[")) {
				text.Write(bytes.TrimSuffix(in[len("<![CDATA["):], []byte("]]>")))
				cdata = true
			} else {
				text.WriteString(unescape(string(in)))
			}

			sections++
		}
	}

	if root == nil {
		return nil, errors.New("raw: no element")
	}

	return root, nil
}

// Write writes the document as ETS and KNX MT write their files: a byte order mark, the XML
// declaration, two spaces of indent per level, CRLF line ends but after the last, and the escapes
// of .NET. A file of a product database parsed and written is the same file.
func (e *Element) Write(w io.Writer) error {
	var b bytes.Buffer

	b.WriteString("\xef\xbb\xbf" + `<?xml version="1.0" encoding="utf-8"?>` + "\r\n")
	e.write(&b, 0)

	_, err := w.Write(bytes.TrimSuffix(b.Bytes(), []byte("\r\n")))

	return err
}

// Bytes returns the document as Write writes it.
func (e *Element) Bytes() []byte {
	var b bytes.Buffer
	_ = e.Write(&b)

	return b.Bytes()
}

func (e *Element) write(b *bytes.Buffer, depth int) {
	for range depth {
		b.WriteString("  ")
	}

	b.WriteString("<")
	b.WriteString(e.Name)

	for _, a := range e.Attrs {
		b.WriteString(" ")
		b.WriteString(a.Name)
		b.WriteString(`="`)
		escapeAttr(b, a.Value)
		b.WriteString(`"`)
	}

	switch {
	case len(e.Children) > 0:
		b.WriteString(">\r\n")

		for _, c := range e.Children {
			c.write(b, depth+1)
		}

		for range depth {
			b.WriteString("  ")
		}

		b.WriteString("</" + e.Name + ">\r\n")

	case e.CDATA:
		b.WriteString("><![CDATA[")
		b.WriteString(e.Text)
		b.WriteString("]]></" + e.Name + ">\r\n")

	case e.Text != "":
		b.WriteString(">")
		escapeText(b, e.Text)
		b.WriteString("</" + e.Name + ">\r\n")

	default:
		b.WriteString(" />\r\n")
	}
}

// escapeAttr escapes an attribute value as .NET does.
func escapeAttr(b *bytes.Buffer, s string) {
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		case '\t':
			b.WriteString("&#x9;")
		default:
			b.WriteRune(r)
		}
	}
}

// escapeText escapes character data, keeping line ends as they are.
func escapeText(b *bytes.Buffer, s string) {
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(r)
		}
	}
}

// unescape replaces the references of characters and entities of character data.
func unescape(s string) string {
	if !strings.Contains(s, "&") {
		return s
	}

	var b strings.Builder

	for {
		i := strings.IndexByte(s, '&')
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}

		j := strings.IndexByte(s[i:], ';')
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}

		b.WriteString(s[:i])
		ref := s[i+1 : i+j]
		s = s[i+j+1:]

		switch {
		case ref == "amp":
			b.WriteByte('&')
		case ref == "lt":
			b.WriteByte('<')
		case ref == "gt":
			b.WriteByte('>')
		case ref == "quot":
			b.WriteByte('"')
		case ref == "apos":
			b.WriteByte('\'')
		case strings.HasPrefix(ref, "#x"):
			n, _ := strconv.ParseUint(ref[2:], 16, 32)
			b.WriteRune(rune(n))
		case strings.HasPrefix(ref, "#"):
			n, _ := strconv.ParseUint(ref[1:], 10, 32)
			b.WriteRune(rune(n))
		default:
			b.WriteString("&" + ref + ";")
		}
	}
}

// Count returns the number of elements of the tree.
func (e *Element) Count() int {
	n := 1
	for _, c := range e.Children {
		n += c.Count()
	}

	return n
}

// Diff compares two trees: names, attributes (in any order), text and children in order. It
// returns "" if they are equal, else the first difference with the path to it.
func Diff(a, b *Element) string {
	return diff(a, b, "/"+a.Name)
}

func diff(a, b *Element, path string) string {
	if a.Name != b.Name {
		return fmt.Sprintf("%s: element %s, other %s", path, a.Name, b.Name)
	}

	if id := a.Attr("Id"); id != "" {
		path += "[" + id + "]"
	}

	attrs := make(map[string]string, len(b.Attrs))
	for _, at := range b.Attrs {
		attrs[at.Name] = at.Value
	}

	for _, at := range a.Attrs {
		v, ok := attrs[at.Name]
		if !ok {
			return fmt.Sprintf("%s: attribute %s=%q missing in the other", path, at.Name, at.Value)
		}

		if v != at.Value {
			return fmt.Sprintf("%s: attribute %s=%q, other %q", path, at.Name, at.Value, v)
		}

		delete(attrs, at.Name)
	}

	for name, v := range attrs {
		return fmt.Sprintf("%s: the other has attribute %s=%q", path, name, v)
	}

	if a.Text != b.Text {
		return fmt.Sprintf("%s: text %q, other %q", path, clip(a.Text), clip(b.Text))
	}

	if a.CDATA != b.CDATA {
		return fmt.Sprintf("%s: CDATA %t, other %t", path, a.CDATA, b.CDATA)
	}

	for i := 0; i < len(a.Children) && i < len(b.Children); i++ {
		if d := diff(a.Children[i], b.Children[i], fmt.Sprintf("%s/%s", path, a.Children[i].Name)); d != "" {
			return d
		}
	}

	if len(a.Children) != len(b.Children) {
		return fmt.Sprintf("%s: %d children, other %d", path, len(a.Children), len(b.Children))
	}

	return ""
}

func clip(s string) string {
	if len(s) > 60 {
		return s[:60] + "…"
	}

	return s
}
