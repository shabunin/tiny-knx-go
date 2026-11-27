package decompile

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/raw"
)

// FoldMin is the number of elements from which subtrees of the same structure are a function.
const FoldMin = 8

// A fold is a function of the parts of the same structure among the children of an element: of
// subtrees (size 1), or of runs of size siblings, the function returning a list.
type fold struct {
	name   string
	size   int
	labels []string    // of the instances
	pos    map[int]int // index of the instance by index of its first child
}

// folds writes the functions of the children of e and returns them by index of the child.
func (g *gen) folds(e *raw.Element, top *bytes.Buffer) map[int]*fold {
	m := map[int]*fold{}
	covered := map[int]bool{}

	// Subtrees of the same structure.
	groups := map[uint64][]int{}

	var order []uint64

	for k, c := range e.Children {
		if g.count(c) < FoldMin {
			continue
		}

		h := g.hash(c)
		if groups[h] == nil {
			order = append(order, h)
		}

		groups[h] = append(groups[h], k)
	}

	for _, h := range order {
		ks := groups[h]
		if len(ks) < 2 {
			continue
		}

		insts := make([][]*raw.Element, len(ks))
		for j, k := range ks {
			insts[j] = e.Children[k : k+1]
			if !sameShape(insts[0][0], insts[j][0]) {
				insts = nil
				break
			}
		}

		if insts == nil {
			continue
		}

		if f := g.function(insts, top); f != nil {
			for j, k := range ks {
				m[k] = f
				f.pos[k] = j
				covered[k] = true
			}
		}
	}

	// Runs of siblings that repeat, but for their numbers; not of translations, lists of texts.
	for a := 0; a < len(e.Children); a++ {
		if covered[a] || e.Children[a].Name == "TranslationElement" {
			continue
		}

		size, n := g.run(e.Children, a, covered)
		if n < 2 {
			continue
		}

		insts := make([][]*raw.Element, n)
		for j := range insts {
			insts[j] = e.Children[a+j*size : a+(j+1)*size]
		}

		f := g.function(insts, top)
		if f == nil {
			continue
		}

		for j := range insts {
			m[a+j*size] = f
			f.pos[a+j*size] = j

			for k := a + j*size; k < a+(j+1)*size; k++ {
				covered[k] = true
			}
		}

		a += n*size - 1
	}

	return m
}

// run returns the longest run of siblings from a that repeats: n times size siblings of the same
// content but for their numbers, of FoldMin elements at least.
func (g *gen) run(children []*raw.Element, a int, covered map[int]bool) (size, n int) {
	best := 0
	candidates := 0

	for b := a + 1; b < len(children) && candidates < 8; b++ {
		if covered[b] || g.content(children[b]) != g.content(children[a]) {
			continue
		}

		candidates++
		k := b - a

		elements := 0
		ok := true

		for t := 0; t < k; t++ {
			if covered[a+t] || covered[b+t] || b+t >= len(children) || g.content(children[a+t]) != g.content(children[b+t]) {
				ok = false
				break
			}

			elements += g.count(children[a+t])
		}

		if !ok {
			continue
		}

		repeats := 2

		for ; a+(repeats+1)*k <= len(children); repeats++ {
			same := true

			for t := 0; t < k; t++ {
				c := a + repeats*k + t
				if covered[c] || g.content(children[c]) != g.content(children[a+t]) {
					same = false
					break
				}
			}

			if !same {
				break
			}
		}

		// Instances of FoldMin elements, or many of fewer.
		if elements < FoldMin && (repeats < 4 || repeats*elements < 2*FoldMin) {
			continue
		}

		if repeats*k > best {
			best, size, n = repeats*k, k, repeats
		}
	}

	return size, n
}

// function writes the function of the instances, each of the same number of siblings, nil if too
// many of their values differ irregularly.
func (g *gen) function(insts [][]*raw.Element, top *bytes.Buffer) *fold {
	picks, inFunction := g.picks, g.inFunction
	g.picks, g.inFunction = 0, true

	size := len(insts[0])
	column := func(t int) []*raw.Element {
		es := make([]*raw.Element, len(insts))
		for j := range insts {
			es[j] = insts[j][t]
		}

		return es
	}

	var body bytes.Buffer

	var c string

	elements := 0

	if size == 1 {
		c = g.write(&body, top, column(0), 1)
		elements = g.count(insts[0][0])
	} else {
		body.WriteString("[\n")

		for t := range size {
			indent(&body, 2)
			cc := g.write(&body, top, column(t), 2)
			body.WriteString("," + comment(cc) + "\n")
			elements += g.count(insts[0][t])
		}

		body.WriteString("    ]")
	}

	irregular := g.picks
	g.picks, g.inFunction = picks, inFunction

	// Small instances must be regular: two lists that differ in their numbers are not alike.
	limit := 1 + elements/20
	if elements < FoldMin || len(insts) == 2 && elements < 4*FoldMin {
		limit = 0
	}

	if irregular > limit {
		return nil
	}

	f := &fold{size: size, pos: map[int]int{}}

	for _, inst := range insts {
		f.labels = append(f.labels, clean(g.value(g.label(inst))))
	}

	digitless := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}

		return r
	}, g.label(insts[0]))

	f.name = g.newName(insts[0][0].Name, strings.TrimPrefix(digitless, g.prefix))

	labels := strings.Join(f.labels, ", ")
	if len(insts) > 4 {
		labels = f.labels[0] + ", " + f.labels[1] + " … " + f.labels[len(insts)-1]
	}

	what := insts[0][0].Name
	if size > 1 {
		what = fmt.Sprintf("runs of %d from %s", size, what)
	}

	fmt.Fprintf(top, "# %d %s: %s; i from 0\n", len(insts), what, labels)
	fmt.Fprintf(top, "def %s(i):\n    return %s%s\n\n", f.name, body.String(), comment(c))

	return f
}

// label returns what names an instance: the Name or Text of its element, the name of the
// parameter of a choose, else the Id; for runs the prefix that the labels of its siblings share.
func (g *gen) label(inst []*raw.Element) string {
	var one func(e *raw.Element) string
	one = func(e *raw.Element) string {
		if v := strings.TrimSpace(e.Attr("Name")); v != "" {
			return v
		}

		for _, a := range []string{"RefId", "ParamRefId"} {
			if v := g.idx.name(e.Attr(a)); v != "" {
				return v
			}
		}

		if v := strings.TrimSpace(e.Attr("Text")); v != "" {
			return v
		}

		if e.Name != "choose" {
			for _, c := range e.Children {
				if v := one(c); v != "" {
					return v
				}
			}
		}

		return e.Attr("Id")
	}

	l := one(inst[0])

	for _, e := range inst[1:] {
		o := one(e)

		n := 0
		for n < len(l) && n < len(o) && l[n] == o[n] {
			n++
		}

		l = l[:n]
	}

	l = strings.TrimRight(l, "._-[ ")
	if l == "" {
		return one(inst[0])
	}

	return l
}

// content returns a hash of a subtree but for its numbers: names, attributes and texts with
// their runs of digits as #.
func (g *gen) content(e *raw.Element) uint64 {
	if h, ok := g.contents[e]; ok {
		return h
	}

	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%t|%s|", e.Name, e.CDATA, digitless(e.Text))

	for _, a := range e.Attrs {
		fmt.Fprintf(h, "%s=%s,", a.Name, digitless(a.Value))
	}

	for _, c := range e.Children {
		fmt.Fprintf(h, "(%x)", g.content(c))
	}

	g.contents[e] = h.Sum64()

	return g.contents[e]
}

func digitless(s string) string {
	var b strings.Builder

	digits := false

	for _, r := range s {
		d := r >= '0' && r <= '9'
		if d && !digits {
			b.WriteByte('#')
		} else if !d {
			b.WriteRune(r)
		}

		digits = d
	}

	return b.String()
}

// count returns the number of elements of a subtree.
func (g *gen) count(e *raw.Element) int {
	if n, ok := g.counts[e]; ok {
		return n
	}

	n := 1
	for _, c := range e.Children {
		n += g.count(c)
	}

	g.counts[e] = n

	return n
}

// hash returns a hash of the structure of a subtree: names of elements and attributes, whether
// they have text.
func (g *gen) hash(e *raw.Element) uint64 {
	if h, ok := g.hashes[e]; ok {
		return h
	}

	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%t|%t|", e.Name, e.Text != "", e.CDATA)

	for _, a := range e.Attrs {
		fmt.Fprintf(h, "%s,", a.Name)
	}

	for _, c := range e.Children {
		fmt.Fprintf(h, "(%x)", g.hash(c))
	}

	g.hashes[e] = h.Sum64()

	return g.hashes[e]
}

func sameShape(a, b *raw.Element) bool {
	if a.Name != b.Name || len(a.Attrs) != len(b.Attrs) || len(a.Children) != len(b.Children) ||
		(a.Text == "") != (b.Text == "") || a.CDATA != b.CDATA {
		return false
	}

	for i := range a.Attrs {
		if a.Attrs[i].Name != b.Attrs[i].Name {
			return false
		}
	}

	for i := range a.Children {
		if !sameShape(a.Children[i], b.Children[i]) {
			return false
		}
	}

	return true
}

// A term is an attribute value: a literal, or a ref of a parameter or object by name.
type term struct {
	fn  string // "", "ref" or "oref"
	key string // the literal, the Name of the parameter or the Number of the object
	k   int    // of the refs of the parameter or object
}

func (g *gen) term(v string) term {
	if !g.plain && g.dynamic {
		if r := g.idx.ref(v); r != nil {
			fn := "ref"
			if r.object {
				fn = "oref"
			}

			return term{fn: fn, key: r.target.key, k: r.k}
		}
	}

	return term{key: g.value(v)}
}

// attrExpr returns the expression of the values of an attribute in the instances.
func (g *gen) attrExpr(values []string) string {
	ts := make([]term, len(values))
	for j, v := range values {
		ts[j] = g.term(v)
	}

	same, fn := true, true

	for _, t := range ts[1:] {
		same = same && t == ts[0]
		fn = fn && t.fn == ts[0].fn
	}

	switch {
	case same:
		return render(ts[0])

	case fn && ts[0].fn == "":
		keys := make([]string, len(ts))
		for j, t := range ts {
			keys[j] = t.key
		}

		return g.strExpr(keys)

	case fn:
		keys := make([]string, len(ts))
		ks := make([]string, len(ts))
		zero := true

		for j, t := range ts {
			keys[j] = t.key
			ks[j] = strconv.Itoa(t.k)
			zero = zero && t.k == 0
		}

		args := g.strExpr(keys)
		if !zero && equal(ks) {
			args += ", " + ks[0]
		} else if !zero {
			args += ", " + g.strExpr(ks) // linear in i, or a pick: an int
		}

		return ts[0].fn + "(" + args + ")"
	}

	exprs := make([]string, len(ts))
	for j, t := range ts {
		exprs[j] = render(t)
	}

	return g.pick(exprs)
}

func render(t term) string {
	if t.fn == "" {
		return quote(t.key)
	}

	key := quote(t.key)
	if t.fn == "oref" {
		if n, err := strconv.Atoi(t.key); err == nil && strconv.Itoa(n) == t.key {
			key = t.key
		}
	}

	if t.k != 0 {
		return fmt.Sprintf("%s(%s, %d)", t.fn, key, t.k)
	}

	return fmt.Sprintf("%s(%s)", t.fn, key)
}

// strExpr returns the expression of a string in the instances: a literal if it is the same in
// all, a format of the numbers that differ, linear in i where they are, else a pick of each.
func (g *gen) strExpr(values []string) string {
	if equal(values) {
		return quote(values[0])
	}

	parts := make([][]string, len(values))
	for j, v := range values {
		parts[j] = split(v)
	}

	quoted := func() string {
		exprs := make([]string, len(values))
		for j, v := range values {
			exprs[j] = quote(v)
		}

		return g.pick(exprs)
	}

	for _, p := range parts[1:] {
		if len(p) != len(parts[0]) {
			return quoted()
		}

		for k := 0; k < len(p); k += 2 {
			if p[k] != parts[0][k] {
				return quoted()
			}
		}
	}

	var format strings.Builder

	var args []string

	for k := range parts[0] {
		if k%2 == 0 {
			format.WriteString(strings.ReplaceAll(parts[0][k], "%", "%%"))
			continue
		}

		tokens := make([]string, len(values))
		for j := range parts {
			tokens[j] = parts[j][k]
		}

		if equal(tokens) {
			format.WriteString(tokens[0])
			continue
		}

		expr, spec, ok := g.numExpr(tokens)
		if !ok {
			return quoted()
		}

		format.WriteString(spec)
		args = append(args, expr)
	}

	f := format.String()

	switch {
	case f == "%d":
		return args[0]
	case len(args) == 1:
		return quote(f) + " % " + paren(args[0])
	}

	return quote(f) + " % (" + strings.Join(args, ", ") + ")"
}

// split splits a string into text and runs of digits, text first: "P-12_R-3" is "P-", "12",
// "_R-", "3", "".
func split(s string) []string {
	var parts []string

	start, digits := 0, false

	for i := 0; i <= len(s); i++ {
		d := i < len(s) && s[i] >= '0' && s[i] <= '9'
		if i < len(s) && d == digits {
			continue
		}

		parts = append(parts, s[start:i])
		start, digits = i, d
	}

	if len(parts)%2 == 0 {
		parts = append(parts, "")
	}

	return parts
}

// numExpr returns the expression of numbers in the instances and its format, false for numbers
// with leading zeros.
func (g *gen) numExpr(tokens []string) (expr, spec string, ok bool) {
	for _, t := range tokens {
		if len(t) > 1 && t[0] == '0' {
			return "", "", false // Starlark has no %02d
		}
	}

	values := make([]int64, len(tokens))

	for j, t := range tokens {
		if len(t) > 15 {
			return "", "", false
		}

		values[j], _ = strconv.ParseInt(t, 10, 64)
	}

	spec = "%d"

	a, d := values[0], values[1]-values[0]

	for j, v := range values {
		if v != a+d*int64(j) {
			exprs := make([]string, len(values))
			for j, v := range values {
				exprs[j] = strconv.FormatInt(v, 10)
			}

			return g.pick(exprs), spec, true
		}
	}

	return linear(a, d), spec, true
}

// linear returns a + d*i.
func linear(a, d int64) string {
	var di string

	switch d {
	case 1:
		di = "i"
	case -1:
		di = "-i"
	default:
		di = fmt.Sprintf("%d * i", d)
	}

	switch {
	case a == 0:
		return di
	case d < 0:
		return fmt.Sprintf("%d - %s", a, strings.TrimPrefix(di, "-"))
	}

	return fmt.Sprintf("%d + %s", a, di)
}

// pick returns the expression of the value of each instance.
func (g *gen) pick(exprs []string) string {
	g.picks++

	return "(" + strings.Join(exprs, ", ") + ")[i]"
}

func paren(expr string) string {
	if strings.ContainsAny(expr, " ") && !strings.HasSuffix(expr, ")[i]") {
		return "(" + expr + ")"
	}

	return expr
}

func equal(values []string) bool {
	for _, v := range values[1:] {
		if v != values[0] {
			return false
		}
	}

	return true
}
