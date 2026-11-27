package knxproj

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// An xmlDoc is an XML document kept as written, so that a changed document is written back with
// only the change: names with their prefixes, attributes in their order, the text between the
// elements, the byte order mark and CRLF line ends of ETS files.
type xmlDoc struct {
	bom, crlf bool
	prolog    []any // before the root: declaration, comments, white space
	root      *xmlElem
	epilog    []any
}

// An xmlElem is an element; its items are *xmlElem, xmlText and xml.Token (comments,
// instructions).
type xmlElem struct {
	name  xml.Name // Space is the prefix as written
	attrs []xml.Attr
	items []any
}

// An xmlText is text, with the bytes it was read from (written back as they were) or nil for new
// text.
type xmlText struct {
	data string
	raw  []byte
}

func (t xmlText) space() bool { return strings.TrimSpace(t.data) == "" }

func parseXML(data []byte) (*xmlDoc, error) {
	doc := &xmlDoc{}

	if bytes.HasPrefix(data, []byte("\xef\xbb\xbf")) {
		doc.bom, data = true, data[3:]
	}

	doc.crlf = bytes.Contains(data, []byte("\r\n"))

	d := xml.NewDecoder(bytes.NewReader(data))

	var stack []*xmlElem

	add := func(it any) {
		switch {
		case len(stack) > 0:
			top := stack[len(stack)-1]
			top.items = append(top.items, it)
		case doc.root == nil:
			doc.prolog = append(doc.prolog, it)
		default:
			doc.epilog = append(doc.epilog, it)
		}
	}

	for {
		start := d.InputOffset()

		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		switch t := t.(type) {
		case xml.StartElement:
			e := &xmlElem{name: t.Name, attrs: append([]xml.Attr(nil), t.Attr...)}

			if len(stack) == 0 {
				if doc.root != nil {
					return nil, errors.New("more than one root element")
				}

				doc.root = e
			} else {
				add(e)
			}

			stack = append(stack, e)

		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].name != t.Name {
				return nil, fmt.Errorf("unexpected </%s>", t.Name.Local)
			}

			stack = stack[:len(stack)-1]

		case xml.CharData:
			add(xmlText{data: string(t), raw: append([]byte(nil), data[start:d.InputOffset()]...)})

		default:
			add(xml.CopyToken(t))
		}
	}

	if doc.root == nil || len(stack) > 0 {
		return nil, errors.New("incomplete document")
	}

	return doc, nil
}

func (doc *xmlDoc) bytes() []byte {
	var b bytes.Buffer

	if doc.bom {
		b.WriteString("\xef\xbb\xbf")
	}

	for _, t := range doc.prolog {
		doc.writeItem(&b, t)
	}

	doc.writeItem(&b, doc.root)

	for _, t := range doc.epilog {
		doc.writeItem(&b, t)
	}

	return b.Bytes()
}

func (doc *xmlDoc) writeItem(b *bytes.Buffer, it any) {
	nl := func(s string) string {
		if doc.crlf {
			return strings.ReplaceAll(s, "\n", "\r\n")
		}

		return s
	}

	switch t := it.(type) {
	case *xmlElem:
		b.WriteByte('<')
		b.WriteString(qname(t.name))

		for _, a := range t.attrs {
			b.WriteByte(' ')
			b.WriteString(qname(a.Name))
			b.WriteString(`="`)
			b.WriteString(escapeXML(a.Value, true))
			b.WriteByte('"')
		}

		if len(t.items) == 0 {
			b.WriteString(" />")
			return
		}

		b.WriteByte('>')

		for _, c := range t.items {
			doc.writeItem(b, c)
		}

		b.WriteString("</")
		b.WriteString(qname(t.name))
		b.WriteByte('>')

	case xmlText:
		// New text: line ends between elements are CRLF in ETS files, those in text (scripts
		// of the manufacturer) LF, as ETS writes them.
		switch {
		case t.raw != nil:
			b.Write(t.raw)
		case t.space():
			b.WriteString(nl(escapeXML(t.data, false)))
		default:
			b.WriteString(escapeXML(t.data, false))
		}

	case xml.Comment:
		b.WriteString("<!--") // as read: the decoder keeps the line ends of comments
		b.Write(t)
		b.WriteString("-->")

	case xml.ProcInst:
		b.WriteString("<?")
		b.WriteString(t.Target)
		if len(t.Inst) > 0 {
			b.WriteByte(' ')
			b.Write(t.Inst)
		}
		b.WriteString("?>")

	case xml.Directive:
		b.WriteString("<!")
		b.Write(t)
		b.WriteByte('>')
	}
}

func qname(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}

	return n.Local
}

// escapeXML escapes text, or an attribute value with the white space that attributes would lose.
func escapeXML(s string, attr bool) string {
	var b strings.Builder

	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"' && attr:
			b.WriteString("&quot;")
		case r == '\r':
			b.WriteString("&#xD;")
		case r == '\n' && attr:
			b.WriteString("&#xA;")
		case r == '\t' && attr:
			b.WriteString("&#x9;")
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

func (e *xmlElem) attr(name string) string {
	for _, a := range e.attrs {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}

	return ""
}

func (e *xmlElem) setAttr(name, value string) {
	for i, a := range e.attrs {
		if a.Name.Local == name && a.Name.Space == "" {
			e.attrs[i].Value = value
			return
		}
	}

	e.attrs = append(e.attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

// children returns the child elements with the local name, or all of them for "".
func (e *xmlElem) children(name string) []*xmlElem {
	var list []*xmlElem

	for _, it := range e.items {
		if c, ok := it.(*xmlElem); ok && (name == "" || c.name.Local == name) {
			list = append(list, c)
		}
	}

	return list
}

func (e *xmlElem) child(name string) *xmlElem {
	if c := e.children(name); len(c) > 0 {
		return c[0]
	}

	return nil
}

// remove removes the child elements for which f is true, with the white space before each.
func (e *xmlElem) remove(f func(*xmlElem) bool) {
	var items []any

	for _, it := range e.items {
		if c, ok := it.(*xmlElem); ok && f(c) {
			if n := len(items); n > 0 {
				if t, ok := items[n-1].(xmlText); ok && t.space() {
					items = items[:n-1]
				}
			}

			continue
		}

		items = append(items, it)
	}

	e.items = items
}

func (e *xmlElem) removeAttr(name string) {
	for i, a := range e.attrs {
		if a.Name.Local == name && a.Name.Space == "" {
			e.attrs = append(e.attrs[:i], e.attrs[i+1:]...)
			return
		}
	}
}

// path returns the first element along the local names.
func (e *xmlElem) path(names ...string) *xmlElem {
	for _, n := range names {
		if e = e.child(n); e == nil {
			return nil
		}
	}

	return e
}

// walk calls f for e and all elements in it.
func (e *xmlElem) walk(f func(*xmlElem)) {
	f(e)

	for _, c := range e.children("") {
		c.walk(f)
	}
}

// add appends c to e, which is at the depth (the root at 0), indented two spaces per level as
// ETS writes; elements in c are indented likewise.
func (e *xmlElem) add(c *xmlElem, depth int) {
	indent := func(d int) xmlText { return xmlText{data: "\n" + strings.Repeat("  ", d)} }

	if n := len(e.items); n > 0 {
		if t, ok := e.items[n-1].(xmlText); ok && t.space() {
			e.items = append(e.items[:n-1], indent(depth+1), c, t)
			return
		}
	}

	e.items = append(e.items, indent(depth+1), c, indent(depth))
}

// newElem returns an element with attributes given as name, value pairs.
// insert adds c as a child of e, which is at depth, before the child before, or at the end
// if before is nil or not a child.
func (e *xmlElem) insert(c *xmlElem, depth int, before *xmlElem) {
	for i, it := range e.items {
		if it == any(before) {
			indent := xmlText{data: "\n" + strings.Repeat("  ", depth+1)}
			e.items = append(e.items[:i], append([]any{c, indent}, e.items[i:]...)...)

			return
		}
	}

	e.add(c, depth)
}

// open makes an empty element written with an end tag, as ETS writes empty group ranges.
func (e *xmlElem) open(depth int) {
	if len(e.items) == 0 {
		e.items = append(e.items, xmlText{data: "\n" + strings.Repeat("  ", depth)})
	}
}

func newElem(name string, attrs ...string) *xmlElem {
	e := &xmlElem{name: xml.Name{Local: name}}

	for i := 0; i+1 < len(attrs); i += 2 {
		e.attrs = append(e.attrs, xml.Attr{Name: xml.Name{Local: attrs[i]}, Value: attrs[i+1]})
	}

	return e
}
