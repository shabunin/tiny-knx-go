package decompile

import (
	"bytes"
	"fmt"
	"path"
	"strings"
	"unicode"

	"go.starlark.net/starlark"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/script"
)

type gen struct {
	plain  bool              // no names and functions
	prefix string            // of the IDs of the file
	base   string            // of the file, for the names of blobs
	idx    *index            // of the file
	blobs  map[string][]byte // by name
	blobOf map[string]string // name by content
	names  map[string]bool   // variables and functions
	tags   map[string]bool   // constructors of elements not in the schemas

	dynamic    bool              // in the dynamic part: refs by name
	inFunction bool              // writing a function
	options    map[string]string // texts of the values of the parameter of the choose
	picks      int               // values of a function that are a pick of each instance

	hashes   map[*raw.Element]uint64
	contents map[*raw.Element]uint64
	counts   map[*raw.Element]int
}

// hoisted are the elements whose children are variables of their own.
var hoisted = map[string]bool{"Static": true, "Dynamic": true, "Languages": true, "ApplicationProgram": true}

func (g *gen) file(b *bytes.Buffer, p string, root *raw.Element) {
	g.base = strings.TrimSuffix(path.Base(p), ".xml")
	g.prefix = filePrefix(root)
	g.idx = newIndex(root)

	fmt.Fprintf(b, "# %s\n\n", p)

	if g.prefix != "" {
		fmt.Fprintf(b, "ids(%s)\n\n", quote(g.prefix))
	}

	var expr bytes.Buffer
	c := g.write(&expr, b, []*raw.Element{root}, 0)

	fmt.Fprintf(b, "output(%s, %s)%s\n\n", quote(p), expr.String(), comment(c))
}

// filePrefix returns the prefix of the IDs of a file: those of its application program, else of
// its manufacturer.
func filePrefix(root *raw.Element) string {
	var app, manufacturer string

	var walk func(e *raw.Element, depth int)
	walk = func(e *raw.Element, depth int) {
		if depth > 4 || app != "" {
			return
		}

		switch e.Name {
		case "ApplicationProgram":
			app = e.Attr("Id")
		case "Manufacturer":
			manufacturer = e.Attr("RefId")
		}

		for _, c := range e.Children {
			walk(c, depth+1)
		}
	}

	walk(root, 0)

	switch {
	case app != "":
		return app + "_"
	case manufacturer != "":
		return manufacturer + "_"
	}

	return ""
}

// write writes the expression of an element into expr at the indent of depth, or that of the
// instances of a function, es[j] the element of the call with i = j. Variables and functions go
// to top. It returns the comment of a leaf, for after its comma.
func (g *gen) write(expr, top *bytes.Buffer, es []*raw.Element, depth int) string {
	e := es[0]

	if e.Name == "Dynamic" {
		defer func(old bool) { g.dynamic = old }(g.dynamic)
		g.dynamic = true
	}

	c := g.comment(es)

	if tr, ok := g.translation(es); ok {
		expr.WriteString(tr)
		return c
	}

	expr.WriteString(g.constructor(es))

	if len(e.Children) == 0 {
		return c
	}

	if e.Name == "choose" {
		defer func(old map[string]string) { g.options = old }(g.options)
		g.options = g.idx.options(e.Attr("ParamRefId"))
	}

	// A call has at most 255 arguments: more children go in a list.
	list := len(e.Children) > 200
	if list {
		expr.WriteString("([")
	} else {
		expr.WriteString("(")
	}

	expr.WriteString(comment(c) + "\n")

	if len(es) == 1 && !g.inFunction {
		g.children(expr, top, e, depth)
	} else {
		for k := range e.Children {
			inst := make([]*raw.Element, len(es))
			for j := range es {
				inst[j] = es[j].Children[k]
			}

			indent(expr, depth+1)
			cc := g.write(expr, top, inst, depth+1)
			expr.WriteString("," + comment(cc) + "\n")
		}
	}

	indent(expr, depth)

	if list {
		expr.WriteString("])")
	} else {
		expr.WriteString(")")
	}

	return ""
}

// children writes the children of an element: functions for those of the same structure, the
// others in place, or as variables if the element is hoisted.
func (g *gen) children(expr, top *bytes.Buffer, e *raw.Element, depth int) {
	var folds map[int]*fold
	if !g.plain {
		folds = g.folds(e, top)
	}

	for k := 0; k < len(e.Children); k++ {
		c := e.Children[k]
		indent(expr, depth+1)

		if f := folds[k]; f != nil {
			j := f.pos[k]

			n := 1
			for k+n*f.size < len(e.Children) && folds[k+n*f.size] == f && f.pos[k+n*f.size] == j+n {
				n++
			}

			switch {
			case n == 1:
				fmt.Fprintf(expr, "%s(%d),  # %s\n", f.name, j, f.labels[j])
			case j == 0:
				fmt.Fprintf(expr, "[%s(i) for i in range(%d)],\n", f.name, n)
			default:
				fmt.Fprintf(expr, "[%s(i) for i in range(%d, %d)],\n", f.name, j, j+n)
			}

			k += n*f.size - 1

			continue
		}

		if hoisted[e.Name] {
			name := g.variable(c)

			var v bytes.Buffer
			cc := g.write(&v, top, []*raw.Element{c}, 0)
			fmt.Fprintf(top, "%s = %s%s\n\n", name, v.String(), comment(cc))

			expr.WriteString(name + ",\n")

			continue
		}

		cc := g.write(expr, top, []*raw.Element{c}, depth+1)
		expr.WriteString("," + comment(cc) + "\n")
	}
}

// constructor returns the call of the constructor of the instances with their attributes and text.
func (g *gen) constructor(es []*raw.Element) string {
	e := es[0]

	// Attributes whose names are not identifiers go in _attrs, which takes the place of the first
	// of them so that the attributes keep their order.
	first, last := -1, -1

	for a, at := range e.Attrs {
		if !identifier(at.Name) || at.Name[0] == '_' {
			if first < 0 {
				first = a
			}

			last = a
		}
	}

	var args, other []string

	for a, at := range e.Attrs {
		values := make([]string, len(es))
		for j := range es {
			values[j] = es[j].Attrs[a].Value
		}

		v := g.attrExpr(values)

		switch {
		case first <= a && a <= last:
			other = append(other, quote(at.Name)+": "+v)

			if a == last {
				args = append(args, "_attrs = {"+strings.Join(other, ", ")+"}")
			}

		default:
			args = append(args, at.Name+" = "+v)
		}
	}

	if e.Text != "" {
		texts := make([]string, len(es))
		for j := range es {
			texts[j] = es[j].Text
		}

		if equal(texts) && len(e.Text) >= BlobSize {
			args = append(args, "_text = blob("+quote(g.blob(e.Text))+")")
		} else {
			args = append(args, "_text = "+g.strExpr(texts))
		}
	}

	if e.CDATA {
		args = append(args, "_cdata = True")
	}

	if known[e.Name] {
		return e.Name + "(" + strings.Join(args, ", ") + ")"
	}

	if identifier(e.Name) && !builtin[e.Name] {
		g.tags[e.Name] = true
		return e.Name + "(" + strings.Join(args, ", ") + ")"
	}

	return "el(" + strings.Join(append([]string{quote(e.Name)}, args...), ", ") + ")"
}

// blob returns the name of the file of a long text.
func (g *gen) blob(text string) string {
	if name, ok := g.blobOf[text]; ok {
		return name
	}

	name := fmt.Sprintf("%s.%d.txt", g.base, len(g.blobs)+1)
	for g.blobs[name] != nil {
		name += "_"
	}

	g.blobs[name] = []byte(text)
	g.blobOf[text] = name

	return name
}

// translation writes TranslationElements with their Translations as tr().
func (g *gen) translation(es []*raw.Element) (string, bool) {
	for _, e := range es {
		if e.Name != "TranslationElement" || len(e.Attrs) != 1 || e.Attrs[0].Name != "RefId" || e.Text != "" {
			return "", false
		}

		seen := map[string]bool{}

		for t, c := range e.Children {
			if c.Name != "Translation" || len(c.Attrs) != 2 || c.Attrs[0].Name != "AttributeName" || c.Attrs[1].Name != "Text" ||
				len(c.Children) > 0 || c.Text != "" || seen[c.Attrs[0].Value] || c.Attrs[0].Value != es[0].Children[t].Attrs[0].Value {
				return "", false
			}

			seen[c.Attrs[0].Value] = true
		}
	}

	column := func(f func(e *raw.Element) string) []string {
		values := make([]string, len(es))
		for j, e := range es {
			values[j] = f(e)
		}

		return values
	}

	args := []string{g.attrExpr(column(func(e *raw.Element) string { return e.Attrs[0].Value }))}

	var other []string

	for t, c := range es[0].Children {
		attr := c.Attrs[0].Value

		texts := column(func(e *raw.Element) string { return g.value(e.Children[t].Attrs[1].Value) })
		v := g.strExpr(texts)

		if identifier(attr) && attr[0] != '_' && len(other) == 0 {
			args = append(args, attr+" = "+v)
		} else {
			other = append(other, quote(attr)+": "+v)
		}
	}

	if len(other) > 0 {
		args = append(args, "_attrs = {"+strings.Join(other, ", ")+"}")
	}

	return "tr(" + strings.Join(args, ", ") + ")", true
}

// comment returns the comment of the instances: the texts of the parameters and objects they
// refer to, or of the values of a when; "" if it differs between them.
func (g *gen) comment(es []*raw.Element) string {
	c := g.comment1(es[0])
	for _, e := range es[1:] {
		if g.comment1(e) != c {
			return ""
		}
	}

	return c
}

func (g *gen) comment1(e *raw.Element) string {
	if e.Name == "when" {
		return clean(whenText(e.Attr("test"), g.options))
	}

	if e.Name == "TranslationElement" || !g.dynamic && !g.inFunction {
		return ""
	}

	var texts []string

	for _, a := range e.Attrs {
		if a.Name == "Id" {
			continue
		}

		if r := g.idx.refs[a.Value]; r != nil {
			if t := clean(r.textOf()); t != "" {
				texts = append(texts, t)
			}
		}
	}

	return strings.Join(texts, " / ")
}

// value writes an attribute value relative to the prefix of the file.
func (g *gen) value(v string) string {
	if strings.HasPrefix(v, "@") {
		return "@" + v
	}

	if g.prefix != "" && strings.HasPrefix(v, g.prefix) && len(v) > len(g.prefix) {
		return "@" + v[len(g.prefix):]
	}

	return v
}

// variable returns a new name for the variable of a hoisted element, after its name and ID.
func (g *gen) variable(e *raw.Element) string {
	key := e.Attr("Identifier")
	if key == "" {
		key = e.Attr("Id")
		if g.prefix != "" {
			key = strings.TrimPrefix(key, g.prefix)
		}
	}

	return g.newName(e.Name, key)
}

func (g *gen) newName(element, key string) string {
	name := snake(element)
	if key != "" {
		name += "_" + snake(key)
	}

	n, base := 1, name
	for g.names[name] || builtin[name] || known[name] || keywords[name] {
		n++
		name = fmt.Sprintf("%s_%d", base, n)
	}

	g.names[name] = true

	return name
}

// known are the elements that scripts have constructors of.
var known = map[string]bool{}

func init() {
	for _, name := range script.Elements {
		known[name] = true
	}
}

// builtin are the names of the script package and of Starlark, which tags must not hide.
var builtin = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`tags el tr ids blob output par ref obj oref product enum number
		None True False len str int range list dict type tuple any all bool enumerate getattr hasattr
		max min print repr reversed sorted zip fail hash dir abs i`) {
		builtin[name] = true
	}
}

// snake makes a lower-case identifier: ParameterTypes is parameter_types, "de-DE" de_de.
func snake(s string) string {
	var b strings.Builder

	prevLower := false

	for _, r := range s {
		switch {
		case unicode.IsUpper(r) && r < unicode.MaxASCII:
			if prevLower {
				b.WriteByte('_')
			}

			b.WriteRune(unicode.ToLower(r))
			prevLower = false

		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			prevLower = true

		default:
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
				b.WriteByte('_')
			}

			prevLower = false
		}
	}

	name := strings.Trim(b.String(), "_")
	if name == "" || unicode.IsDigit(rune(name[0])) {
		name = "x" + name
	}

	return name
}

func identifier(s string) bool {
	if s == "" || keywords[s] {
		return false
	}

	for i, r := range s {
		if !(r == '_' || r < unicode.MaxASCII && unicode.IsLetter(r) || i > 0 && r < unicode.MaxASCII && unicode.IsDigit(r)) {
			return false
		}
	}

	return true
}

// keywords are those of Starlark and those it reserves from Python.
var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`and break continue def elif else for if in lambda load not or pass return while
		as assert async await class del except finally from global import is nonlocal raise try with yield`) {
		keywords[k] = true
	}
}

func quote(s string) string {
	return starlark.String(s).String()
}

// clean makes a text one short line for a comment.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")

	if r := []rune(s); len(r) > 100 {
		s = string(r[:100]) + "…"
	}

	return s
}

func comment(c string) string {
	if c == "" {
		return ""
	}

	return "  # " + c
}

func indent(b *bytes.Buffer, depth int) {
	for range depth {
		b.WriteString("    ")
	}
}
