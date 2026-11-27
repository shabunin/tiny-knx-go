// Package product describes the ETS product of a device programmed with package device/ets, and
// writes its product database: the manufacturer folder of a .knxprod, which knxprod-sign.ps1
// signs with the installed ETS, or one XML file for OpenKNXproducer.
//
// A description is Go code, as kScript of Weinzierl is Python: parameter pages, channels,
// parameters of reusable types, group objects, and what they depend on (When). Loops make the
// channels of a multi-channel device. The memory layout of the parameters and the numbers of the
// group objects follow from the order of the description, so the firmware, which reads its
// parameters by name (Value), and the database cannot disagree.
//
//	p := &product.Product{Name: "Switch actuator 2-fold", OrderNumber: "TKGSA2", Application: 0x7401, Version: 0x10}
//	onOff := product.Enum("OnOff", 1, product.Option{0, "Off"}, product.Option{1, "On"})
//	for _, name := range []string{"A", "B"} {
//		ch := p.Channel("Channel " + name)
//		stairs := ch.Param(name+"staircase", "Staircase function", onOff, 0)
//		ch.When(stairs, 1, func(b *product.Block) {
//			b.Param(name+"time", "Staircase time (s)", product.Number("Seconds", 16, 1, 3600), 60)
//		})
//		ch.Object(name+": Switch", "On/Off", "1.001", device.FlagCommunicate|device.FlagWrite)
//	}
//
// The database follows the knx-demo-tp product of the thelsing stack: manufacturer 0x00FA, a System
// B device (mask version 0x07B0) whose parameters are one relative segment of the application
// program.
package product

import (
	"fmt"

	"github.com/shabunin/tiny-knx-go/device"
)

// Manufacturer is the manufacturer ID of the products: 0x00FA, which the KNX Association leaves to
// development and hobby products.
const Manufacturer = 0x00FA

// A Product is a device type in the ETS catalog with its application program.
type Product struct {
	Name        string // catalog name, e.g. "Switch actuator 2-fold"
	OrderNumber string // letters and digits only, it is part of IDs
	Application uint16 // application number, unique per product
	Version     uint8  // application version, shown by ETS as major.minor of its two nibbles

	pages     []*Block   // parameter pages outside channels
	channels  []*Channel // in ETS order
	templates []*Template

	laidOut bool
	params  []*Param  // in the order of the description
	objects []*Object // by number
	types   []*Type   // in the order of first use
	size    int       // of the parameter segment, in bytes
}

// A Channel groups parameter pages and objects in ETS, e.g. one input of a 4-fold device.
type Channel struct {
	Text   string
	Number int // from 1
	Pages  []*Block

	// Template is the template the channel was made from (Channels), Index its number in it from 1.
	Template *Template
	Index    int

	params  []*Param  // laid out, in order
	objects []*Object // by number
}

// A Template makes channels of the same parameters and objects (Channels). The parameters of
// each have the names given to the template with a prefix of the channel, e.g. "Ch2Function" for
// "Function", which the generated firmware code reads as Function(2).
type Template struct {
	Text     string // format of the channel texts, with %d for the index
	Prefix   string // format of the parameter name prefix, "Ch%d"
	Channels []*Channel
}

// A Block is a parameter page, or the content of a When on a page.
type Block struct {
	Text    string
	product *Product
	channel *Channel
	prefix  string // of the parameter names, in a channel of a template
	items   []any  // *Param, *Object, *When
}

// A When puts its block in use while a parameter has one of the values (an ETS choose/when).
type When struct {
	Param  *Param
	Values []int
	Block  *Block
}

// A Type is a parameter type: an enumeration if it has options, else a number from Min to Max.
// Types are shared by parameters; their names are unique within a product.
type Type struct {
	Name     string
	Bits     int // 1 to 7, or a multiple of 8 up to 32
	Options  []Option
	Min, Max int
}

// An Option is a choice of an enumeration.
type Option struct {
	Value int
	Text  string
}

// Enum returns an enumeration type.
func Enum(name string, bits int, options ...Option) *Type {
	return &Type{Name: name, Bits: bits, Options: options}
}

// Number returns an unsigned number type.
func Number(name string, bits, min, max int) *Type {
	return &Type{Name: name, Bits: bits, Min: min, Max: max}
}

// A Param is a parameter stored in the parameter segment, big-endian, its bits counted from the
// most significant bit of a byte as ETS does.
type Param struct {
	Name    string // unique within the product
	Local   string // the name given in a template, without the prefix of the channel
	Text    string // label in ETS
	Type    *Type
	Default int

	// Offset and Bit place the parameter: the byte, and the first bit in it from the most
	// significant one. The layout sets them.
	Offset, Bit int
}

// An Object is a group object. Its number follows from the order of the description, from 1,
// which makes object index i ComObject number i+1 as package device/ets expects.
type Object struct {
	Name     string // e.g. "A: Switch", unique within the product
	Function string // e.g. "On/Off"
	DPT      string // e.g. "1.001"
	Flags    device.Flags
	Number   int // set by the layout
}

// Block adds a parameter page outside the channels.
func (p *Product) Block(text string) *Block {
	b := &Block{Text: text, product: p}
	p.pages = append(p.pages, b)
	p.laidOut = false

	return b
}

// Channel adds a channel with one parameter page of the same text, and returns the page.
func (p *Product) Channel(text string) *Block {
	ch := &Channel{Text: text, Number: len(p.channels) + 1}
	b := &Block{Text: text, product: p, channel: ch}
	ch.Pages = append(ch.Pages, b)
	p.channels = append(p.channels, ch)
	p.laidOut = false

	return b
}

// Channels adds count channels made by f, which gets the index of each from 1 and its page.
// text is the format of the channel texts, e.g. "Channel %d". The channels must have the same
// parameters, types and objects (Check): f may use the index in texts, not to add more.
func (p *Product) Channels(count int, text string, f func(ch int, b *Block)) *Template {
	t := &Template{Text: text, Prefix: "Ch%d"}
	p.templates = append(p.templates, t)

	for i := 1; i <= count; i++ {
		b := p.Channel(fmt.Sprintf(text, i))
		b.prefix = fmt.Sprintf(t.Prefix, i)
		b.channel.Template, b.channel.Index = t, i
		t.Channels = append(t.Channels, b.channel)

		f(i, b)
	}

	return t
}

// Param adds a parameter. In a channel of a template, its name gets the prefix of the channel.
func (b *Block) Param(name, text string, t *Type, def int) *Param {
	param := &Param{Name: b.prefix + name, Text: text, Type: t, Default: def}
	if b.prefix != "" {
		param.Local = name
	}
	b.items = append(b.items, param)
	b.product.laidOut = false

	return param
}

// Object adds a group object.
func (b *Block) Object(name, function, dpt string, flags device.Flags) *Object {
	o := &Object{Name: name, Function: function, DPT: dpt, Flags: flags}
	b.items = append(b.items, o)
	b.product.laidOut = false

	return o
}

// When adds what f describes, in use while param has the value.
func (b *Block) When(param *Param, value int, f func(*Block)) {
	b.WhenIn(param, []int{value}, f)
}

// WhenIn adds what f describes, in use while param has one of the values.
func (b *Block) WhenIn(param *Param, values []int, f func(*Block)) {
	w := &When{Param: param, Values: values, Block: &Block{product: b.product, channel: b.channel, prefix: b.prefix}}
	b.items = append(b.items, w)
	b.product.laidOut = false

	f(w.Block)
}

// Items returns what the block holds in order: *Param, *Object and *When.
func (b *Block) Items() []any { return b.items }

// Channel returns the channel of the block, nil outside channels.
func (b *Block) Channel() *Channel { return b.channel }

// Pages returns the parameter pages outside channels.
func (p *Product) Pages() []*Block { return p.pages }

// AllChannels returns the channels.
func (p *Product) AllChannels() []*Channel { return p.channels }

// Templates returns the channel templates.
func (p *Product) Templates() []*Template { return p.templates }

// Params returns the parameters in the order of the description, laid out.
func (p *Product) Params() []*Param {
	p.layout()
	return p.params
}

// GroupObjects returns the group objects by number.
func (p *Product) GroupObjects() []*Object {
	p.layout()
	return p.objects
}

// Types returns the parameter types in the order of their first use.
func (p *Product) Types() []*Type {
	p.layout()
	return p.types
}

// layout places the parameters in the segment and numbers the objects: in the order of the
// description, parameters of whole bytes byte-aligned, smaller ones packed into a byte while
// they fit. Each channel starts with a new byte.
func (p *Product) layout() {
	if p.laidOut {
		return
	}

	p.params, p.objects, p.types = nil, nil, nil
	seen := map[*Type]bool{}
	bit := 0

	var walk func(ch *Channel, items []any)
	walk = func(ch *Channel, items []any) {
		for _, it := range items {
			switch it := it.(type) {
			case *Param:
				size := 0
				if it.Type != nil {
					size = it.Type.Bits

					if !seen[it.Type] {
						seen[it.Type] = true
						p.types = append(p.types, it.Type)
					}
				}

				if size%8 == 0 || bit%8+size > 8 {
					bit = (bit + 7) / 8 * 8
				}

				it.Offset, it.Bit = bit/8, bit%8
				bit += size
				p.params = append(p.params, it)

				if ch != nil {
					ch.params = append(ch.params, it)
				}

			case *Object:
				it.Number = len(p.objects) + 1
				p.objects = append(p.objects, it)

				if ch != nil {
					ch.objects = append(ch.objects, it)
				}

			case *When:
				walk(ch, it.Block.items)
			}
		}
	}

	for _, b := range p.pages {
		walk(nil, b.items)
	}

	for _, ch := range p.channels {
		ch.params, ch.objects = nil, nil
		bit = (bit + 7) / 8 * 8

		for _, b := range ch.Pages {
			walk(ch, b.items)
		}
	}

	p.size = (bit + 7) / 8
	p.laidOut = true
}

// Objects returns the group objects for device.Config. Their flags and group addresses come from
// the ETS download.
func (p *Product) Objects() []device.ObjectConfig {
	var objects []device.ObjectConfig

	for _, o := range p.GroupObjects() {
		objects = append(objects, device.ObjectConfig{Name: o.Name, DPT: o.DPT})
	}

	return objects
}

// ProgramVersion returns PID_PROG_VERSION as ETS writes it for the application.
func (p *Product) ProgramVersion() [5]byte {
	return [5]byte{Manufacturer >> 8, Manufacturer & 0xff, byte(p.Application >> 8), byte(p.Application), p.Version}
}

// ParamSize returns the size of the parameter segment.
func (p *Product) ParamSize() int {
	p.layout()
	return p.size
}

// Params gives access to the downloaded parameters; *ets.Device is one.
type Params interface {
	ParamBytes(offset, n int) []byte
}

// Value returns the value of the named parameter in params, or its default if params do not hold
// it (yet). It panics if the product has no such parameter.
func (p *Product) Value(params Params, name string) int {
	param := p.param(name)
	n := (param.Bit + param.Type.Bits + 7) / 8

	data := params.ParamBytes(param.Offset, n)
	if len(data) != n {
		return param.Default
	}

	v := 0
	for _, b := range data {
		v = v<<8 | int(b)
	}

	shift := n*8 - param.Bit - param.Type.Bits

	return v >> shift & (1<<param.Type.Bits - 1)
}

// Set stores the value of the named parameter in a parameter segment.
func (p *Product) Set(segment []byte, name string, value int) {
	param := p.param(name)
	bits := param.Type.Bits

	for i := 0; i < bits; i++ {
		pos := param.Offset*8 + param.Bit + i
		mask := byte(0x80) >> (pos % 8)

		if value>>(bits-1-i)&1 != 0 {
			segment[pos/8] |= mask
		} else {
			segment[pos/8] &^= mask
		}
	}
}

// Defaults returns a parameter segment with the defaults of all parameters.
func (p *Product) Defaults() []byte {
	segment := make([]byte, p.ParamSize())

	for _, param := range p.params {
		p.Set(segment, param.Name, param.Default)
	}

	return segment
}

func (p *Product) param(name string) *Param {
	for _, param := range p.Params() {
		if param.Name == name {
			return param
		}
	}

	panic(fmt.Sprintf("product %s has no parameter %q", p.OrderNumber, name))
}

// Check reports mistakes in the description: bad types, defaults or When values out of range,
// duplicate names and unknown DPTs.
func (p *Product) Check() error {
	if p.OrderNumber == "" || !alphanumeric(p.OrderNumber) {
		return fmt.Errorf("product %q: order number %q must be letters and digits", p.Name, p.OrderNumber)
	}

	p.layout()

	names := map[string]bool{}
	typeNames := map[string]*Type{}

	for _, t := range p.types {
		if err := t.Check(); err != nil {
			return fmt.Errorf("%s: %w", p.OrderNumber, err)
		}

		if other, ok := typeNames[t.Name]; ok && other != t {
			return fmt.Errorf("%s: two types named %q", p.OrderNumber, t.Name)
		}

		typeNames[t.Name] = t
	}

	for _, param := range p.params {
		if param.Type == nil {
			return fmt.Errorf("%s: parameter %q has no type", p.OrderNumber, param.Name)
		}

		if names[param.Name] {
			return fmt.Errorf("%s: duplicate name %q", p.OrderNumber, param.Name)
		}

		names[param.Name] = true

		if !param.Type.allows(param.Default) {
			return fmt.Errorf("%s: default %d of %q is not allowed", p.OrderNumber, param.Default, param.Name)
		}
	}

	for _, o := range p.objects {
		if names[o.Name] {
			return fmt.Errorf("%s: duplicate name %q", p.OrderNumber, o.Name)
		}

		names[o.Name] = true

		if _, ok := objectSizes[mainType(o.DPT)]; !ok {
			return fmt.Errorf("%s: object %q has unsupported DPT %q", p.OrderNumber, o.Name, o.DPT)
		}
	}

	for _, t := range p.templates {
		first := t.Channels[0]

		for _, ch := range t.Channels[1:] {
			same := len(ch.params) == len(first.params) && len(ch.objects) == len(first.objects)

			for i := 0; same && i < len(ch.params); i++ {
				same = ch.params[i].Local == first.params[i].Local && ch.params[i].Type == first.params[i].Type
			}

			if !same {
				return fmt.Errorf("%s: %s has other parameters or objects than %s of the same template", p.OrderNumber, ch.Text, first.Text)
			}
		}
	}

	declared := map[*Param]bool{}
	for _, param := range p.params {
		declared[param] = true
	}

	var check func(items []any) error
	check = func(items []any) error {
		for _, it := range items {
			w, ok := it.(*When)
			if !ok {
				continue
			}

			if !declared[w.Param] {
				return fmt.Errorf("%s: a When depends on a parameter that is not in the product", p.OrderNumber)
			}

			for _, v := range w.Values {
				if !w.Param.Type.allows(v) {
					return fmt.Errorf("%s: When %q is %d, which it cannot be", p.OrderNumber, w.Param.Name, v)
				}
			}

			if err := check(w.Block.items); err != nil {
				return err
			}
		}

		return nil
	}

	for _, b := range p.pages {
		if err := check(b.items); err != nil {
			return err
		}
	}

	for _, ch := range p.channels {
		for _, b := range ch.Pages {
			if err := check(b.items); err != nil {
				return err
			}
		}
	}

	return nil
}

// Check reports a mistake in a type: a name that is not letters and digits, a size ETS does not
// have, options or a range that do not fit it.
func (t *Type) Check() error {
	if !alphanumeric(t.Name) {
		return fmt.Errorf("type name %q must be letters and digits", t.Name)
	}

	if t.Bits < 1 || t.Bits > 32 || t.Bits > 8 && t.Bits%8 != 0 {
		return fmt.Errorf("type %q has %d bits: 1 to 8, 16, 24 or 32", t.Name, t.Bits)
	}

	for _, o := range t.Options {
		if o.Value < 0 || t.Bits < 32 && o.Value >= 1<<t.Bits {
			return fmt.Errorf("option %d of type %q does not fit %d bits", o.Value, t.Name, t.Bits)
		}
	}

	if len(t.Options) == 0 && (t.Min < 0 || t.Max < t.Min || t.Bits < 32 && t.Max >= 1<<t.Bits) {
		return fmt.Errorf("type %q: range %d to %d in %d bits", t.Name, t.Min, t.Max, t.Bits)
	}

	return nil
}

// Allows reports whether v is a value of the type: one of its options, or in its range.
func (t *Type) Allows(v int) bool { return t.allows(v) }

func (t *Type) allows(v int) bool {
	if len(t.Options) == 0 {
		return v >= t.Min && v <= t.Max
	}

	for _, o := range t.Options {
		if o.Value == v {
			return true
		}
	}

	return false
}

func alphanumeric(s string) bool {
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}

	return s != ""
}
