package knxproj

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shabunin/tiny-knx-go/cemi"
)

// This file configures devices of a project as the windows of ETS do: parameters, group ranges,
// group addresses and links. The rules of the Dynamic section are in dynamic.go.

// A Parameter is a parameter of a device as its Parameters window shows it.
type Parameter struct {
	Ref  string   // short ParameterRef ID: P-1_R-1
	Name string   // Name of the parameter
	Text string   // what ETS shows
	Path []string // the blocks and channels it is in

	Value, Default string
	Stored         bool // the project keeps a value (not the default)

	Access  string   // ReadWrite, Read or None (hidden)
	Type    string   // a description of the type
	Choices []Choice // the values of an enumeration
}

// A Choice is a value of an enumerated parameter.
type Choice struct {
	Value, Text string
}

// An Object is a group object of a device that is in use with its parameters.
type Object struct {
	Ref      string // short ComObjectRef ID: O-1_R-1
	Number   int
	Text     string
	Function string
	Path     []string
	Size     string
	DPT      string
	Flags    string // C, R, W, T, U, I of the enabled flags
	Links    []cemi.GroupAddr
}

// A DeviceView is what the windows of ETS show of a device.
type DeviceView struct {
	Address     cemi.IndividualAddr
	Name        string
	Application string

	Parameters []Parameter // shown, in their order; hidden ones too with Access None
	Objects    []Object
}

// A Setting is a parameter value to set: Key is the short ParameterRef ID (P-1_R-1), the
// parameter ID (P-1), its Name or its Text; Value is a value or the text of a choice.
type Setting struct {
	Key, Value string
}

// A Changed is a parameter that a setting changed, or an Assign that followed it.
type Changed struct {
	Ref, Text   string
	Value       string
	By          string // "set" or "assign"
	Calculation string // the ParameterCalculation it is an input or output of, if any
}

// editDevice is a device instance of the project being edited.
type editDevice struct {
	elem  *xmlElem
	depth int
	addr  cemi.IndividualAddr
	app   *Application
}

// device finds a device instance and its application program.
func (e *Editor) device(addr cemi.IndividualAddr) (*editDevice, error) {
	topology := e.zero.root.path("Project", "Installations", "Installation", "Topology")
	if topology == nil {
		return nil, fmt.Errorf("knxproj: the project has no topology")
	}

	area, line, n := int(addr>>12), int(addr>>8&0xF), int(addr&0xFF)

	var found *editDevice

	if a := findAddress(topology, "Area", area); a != nil {
		if l := findAddress(a, "Line", line); l != nil {
			for _, c := range l.children("") {
				depth := 7
				devices := []*xmlElem{c}

				if c.name.Local == "Segment" {
					depth, devices = 8, c.children("DeviceInstance")
				}

				for _, d := range devices {
					if d.name.Local == "DeviceInstance" && d.attr("Address") == strconv.Itoa(n) {
						found = &editDevice{elem: d, depth: depth, addr: addr}
					}
				}
			}
		}
	}

	if found == nil {
		return nil, fmt.Errorf("knxproj: no device %s in the project", addr)
	}

	program := found.elem.attr("Hardware2ProgramRefId")
	if program == "" {
		return nil, fmt.Errorf("knxproj: device %s has no application program", addr)
	}

	p, err := e.readModel()
	if err != nil {
		return nil, err
	}

	if found.app, err = p.application(program); err != nil {
		return nil, fmt.Errorf("knxproj: device %s: %w", addr, err)
	}

	found.app.index()

	return found, nil
}

// readModel returns the project read from the archive as it is.
func (e *Editor) readModel() (*Project, error) {
	if e.model != nil {
		return e.model, nil
	}

	b, err := e.Bytes()
	if err != nil {
		return nil, err
	}

	p, err := Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}

	e.model = p

	return p, nil
}

// values returns the stored parameter values of the device, by full ParameterRef ID.
func (d *editDevice) values() map[string]string {
	values := make(map[string]string)

	if refs := d.elem.child("ParameterInstanceRefs"); refs != nil {
		for _, r := range refs.children("ParameterInstanceRef") {
			values[d.app.full(r.attr("RefId"))] = r.attr("Value")
		}
	}

	return values
}

// The children of a DeviceInstance in the order ETS writes them.
var deviceChildren = []string{"ParameterInstanceRefs", "ComObjectInstanceRefs", "ModuleInstances",
	"GroupObjectTree", "BinaryData", "Security"}

// child returns the child of the device, added in its place if it is missing and add is set.
func (d *editDevice) child(name string, add bool) *xmlElem {
	if c := d.elem.child(name); c != nil || !add {
		return c
	}

	c := newElem(name)
	i := slices.Index(deviceChildren, name)

	var before *xmlElem
	for _, next := range deviceChildren[i+1:] {
		if before = d.elem.child(next); before != nil {
			break
		}
	}

	d.elem.insert(c, d.depth, before)

	return c
}

// store writes parameter values of the device: the project keeps the values that are not the
// default, as ETS.
func (d *editDevice) store(values map[string]string, refs []string) {
	block := d.child("ParameterInstanceRefs", true)

	for _, ref := range refs {
		v := values[ref]
		def := v == d.app.defaultValue(ref)

		var have *xmlElem
		for _, r := range block.children("ParameterInstanceRef") {
			if d.app.full(r.attr("RefId")) == ref {
				have = r
			}
		}

		switch {
		case def && have != nil:
			block.remove(func(c *xmlElem) bool { return c == have })
		case !def && have != nil:
			have.setAttr("Value", v)
		case !def:
			block.add(newElem("ParameterInstanceRef", "RefId", ref, "Value", v), d.depth+1)
		}
	}

	if len(block.children("")) == 0 {
		d.elem.remove(func(c *xmlElem) bool { return c == block })
	}
}

// touch marks the device and the project as changed now; flag, if not empty, is the load flag
// that no longer holds (ParametersLoaded, CommunicationPartLoaded).
func (e *Editor) touch(d *editDevice, flag string) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")

	if d != nil {
		if flag != "" {
			d.elem.removeAttr(flag)
		}

		d.elem.setAttr("LastModified", now)
	}

	if e.info != nil {
		if pi := e.info.root.path("Project", "ProjectInformation"); pi != nil {
			pi.setAttr("LastModified", now)
		}
	}

	e.changed = true
}

// newPuid returns the next Puid of the project and counts it in project.xml.
func (e *Editor) newPuid() string {
	n := e.lastPuid() + 1

	if e.info != nil {
		if pi := e.info.root.path("Project", "ProjectInformation"); pi != nil {
			pi.setAttr("LastUsedPuid", strconv.Itoa(n))
		}
	}

	return strconv.Itoa(n)
}

// Describe returns the parameters and group objects of a device with its current values.
func (e *Editor) Describe(addr cemi.IndividualAddr) (*DeviceView, error) {
	d, err := e.device(addr)
	if err != nil {
		return nil, err
	}

	a := d.app
	values := d.values()
	ev := a.evaluate(values)

	view := &DeviceView{Address: addr, Name: d.elem.attr("Name"), Application: a.Name}

	seen := make(map[string]bool)
	for _, s := range ev.params {
		if seen[s.ref] {
			continue
		}

		seen[s.ref] = true
		_, stored := values[s.ref]
		view.Parameters = append(view.Parameters, a.describeParameter(s.ref, s.path, a.value(s.ref, values), stored))
	}

	links := e.links(d)

	seen = make(map[string]bool)
	for _, s := range ev.objects {
		if seen[s.ref] {
			continue
		}

		seen[s.ref] = true
		o := a.describeObject(s.ref, s.path)
		o.Links = links[o.Ref]
		view.Objects = append(view.Objects, o)
	}

	return view, nil
}

func (a *Application) describeParameter(ref string, path []string, value string, stored bool) Parameter {
	r := a.paramRefs[ref]
	p := a.params[r.RefID]

	v := Parameter{Ref: a.short(ref), Path: path, Value: value, Default: a.defaultValue(ref), Stored: stored, Access: "ReadWrite"}

	if p != nil {
		v.Name, v.Text = p.Name, p.Text

		if p.Access != "" {
			v.Access = p.Access
		}
	}

	if r.Text != nil {
		v.Text = *r.Text
	}

	if r.Access != "" {
		v.Access = r.Access
	}

	if p == nil {
		return v
	}

	t := a.types[p.Type]

	switch {
	case t == nil:
		v.Type = "unknown type"
	case t.Restriction != nil:
		v.Type = "choice"
		for _, en := range t.Restriction.Enumerations {
			v.Choices = append(v.Choices, Choice{Value: en.Value, Text: en.Text})
		}
	case t.Number != nil:
		v.Type = fmt.Sprintf("number %s..%s", t.Number.Min, t.Number.Max)
	case t.Float != nil:
		v.Type = fmt.Sprintf("float %s..%s", t.Float.Min, t.Float.Max)
	case t.Time != nil:
		v.Type = fmt.Sprintf("time %s..%s %s", t.Time.Min, t.Time.Max, t.Time.Unit)
	case t.Text != nil:
		v.Type = fmt.Sprintf("text of up to %d bytes", t.Text.SizeInBit/8)
	case t.None != nil:
		v.Type = "none"
	default:
		v.Type = "other"
	}

	return v
}

// objectAttr returns an attribute of a group object reference, or of its group object.
func (a *Application) objectAttr(ref, name string) string {
	r := a.objRefs[ref]
	if r == nil {
		return ""
	}

	if v := r.attr(name); v != "" {
		return v
	}

	if o := a.objects[r.RefID]; o != nil {
		return o.attr(name)
	}

	return ""
}

func (a *Application) describeObject(ref string, path []string) Object {
	o := Object{Ref: a.short(ref), Path: path, Text: a.objectAttr(ref, "Text"), Function: a.objectAttr(ref, "FunctionText"),
		Size: a.objectAttr(ref, "ObjectSize"), DPT: a.objectAttr(ref, "DatapointType")}

	if r := a.objRefs[ref]; r != nil {
		if c := a.objects[r.RefID]; c != nil {
			o.Number = c.Number
		}
	}

	for _, f := range []struct{ attr, letter string }{{"CommunicationFlag", "C"}, {"ReadFlag", "R"},
		{"WriteFlag", "W"}, {"TransmitFlag", "T"}, {"UpdateFlag", "U"}, {"ReadOnInitFlag", "I"}} {
		if a.objectAttr(ref, f.attr) == "Enabled" {
			o.Flags += f.letter
		}
	}

	return o
}

// links returns the group addresses of the group objects of a device, by short ComObjectRef ID.
func (e *Editor) links(d *editDevice) map[string][]cemi.GroupAddr {
	gas := e.groupAddresses()
	links := make(map[string][]cemi.GroupAddr)

	if refs := d.elem.child("ComObjectInstanceRefs"); refs != nil {
		for _, r := range refs.children("ComObjectInstanceRef") {
			for _, id := range strings.Fields(r.attr("Links")) {
				if ga, ok := gas[id]; ok {
					ref := d.app.short(r.attr("RefId"))
					links[ref] = append(links[ref], ga.addr)
				}
			}
		}
	}

	return links
}

type editGA struct {
	elem *xmlElem
	addr cemi.GroupAddr
}

// groupAddresses returns the group addresses of the project by short ID (GA-1).
func (e *Editor) groupAddresses() map[string]editGA {
	gas := make(map[string]editGA)

	if ranges := e.zero.root.path("Project", "Installations", "Installation", "GroupAddresses"); ranges != nil {
		ranges.walk(func(c *xmlElem) {
			if c.name.Local != "GroupAddress" {
				return
			}

			n, err := strconv.Atoi(c.attr("Address"))
			if err != nil {
				return
			}

			_, id, _ := strings.Cut(c.attr("Id"), "_")
			gas[id] = editGA{elem: c, addr: cemi.GroupAddr(n)}
		})
	}

	return gas
}

var refPattern = regexp.MustCompile(`^(?:.*_)?(U?P-\d+_R-\d+)$`)
var paramPattern = regexp.MustCompile(`^(?:.*_)?(U?P-\d+)$`)

// resolve finds the parameter reference of a key: the short or full ParameterRef ID, the
// parameter ID, its Name or its Text. Of several, the one shown is taken.
func (a *Application) resolve(key string, shown map[string]bool) (string, error) {
	var refs []string

	if m := refPattern.FindStringSubmatch(key); m != nil {
		if _, ok := a.paramRefs[a.full(m[1])]; !ok {
			return "", fmt.Errorf("knxproj: %s has no parameter %s", a.Name, key)
		}

		return a.full(m[1]), nil
	}

	for i := range a.x.Static.ParameterRefs {
		r := &a.x.Static.ParameterRefs[i]
		p := a.params[r.RefID]

		switch m := paramPattern.FindStringSubmatch(key); {
		case m != nil:
			if r.RefID == a.full(m[1]) {
				refs = append(refs, r.ID)
			}
		case p != nil && (strings.EqualFold(p.Name, key) || strings.EqualFold(p.Text, key) ||
			r.Text != nil && strings.EqualFold(*r.Text, key)):
			refs = append(refs, r.ID)
		}
	}

	if len(refs) > 1 {
		var visible []string
		for _, r := range refs {
			if shown[r] {
				visible = append(visible, r)
			}
		}

		if len(visible) == 1 {
			refs = visible
		}
	}

	switch len(refs) {
	case 0:
		return "", fmt.Errorf("knxproj: %s has no parameter %q", a.Name, key)
	case 1:
		return refs[0], nil
	}

	for i := range refs {
		refs[i] = a.short(refs[i])
	}

	return "", fmt.Errorf("knxproj: %d parameters %q in %s: give one of %s", len(refs), key, a.Name, strings.Join(refs, ", "))
}

// coerce checks a value for the type of a parameter reference and returns it as the project keeps
// it: the value of a choice for its text too.
func (a *Application) coerce(ref, value string) (string, error) {
	p := a.params[a.paramRefs[ref].RefID]
	if p == nil {
		return "", fmt.Errorf("knxproj: %s: no parameter", a.short(ref))
	}

	t := a.types[p.Type]
	if t == nil {
		return "", fmt.Errorf("knxproj: %s: unknown type %s", a.short(ref), p.Type)
	}

	inRange := func(v float64, min, max string) error {
		if lo, err := strconv.ParseFloat(min, 64); err == nil && v < lo {
			return fmt.Errorf("knxproj: %s (%s): %v is below %s", a.short(ref), p.Name, value, min)
		}

		if hi, err := strconv.ParseFloat(max, 64); err == nil && v > hi {
			return fmt.Errorf("knxproj: %s (%s): %v is above %s", a.short(ref), p.Name, value, max)
		}

		return nil
	}

	switch {
	case t.Restriction != nil:
		var texts []string

		for _, en := range t.Restriction.Enumerations {
			if en.Value == value {
				return value, nil
			}
		}

		for _, en := range t.Restriction.Enumerations {
			if strings.EqualFold(en.Text, value) {
				return en.Value, nil
			}

			texts = append(texts, en.Value+" ("+en.Text+")")
		}

		return "", fmt.Errorf("knxproj: %s (%s): %q is none of %s", a.short(ref), p.Name, value, strings.Join(texts, ", "))

	case t.Number != nil:
		var v float64
		var err error

		if t.Number.Type == "float" {
			v, err = strconv.ParseFloat(value, 64)
		} else {
			var n int64
			n, err = strconv.ParseInt(value, 10, 64)
			v = float64(n)
		}

		if err != nil {
			return "", fmt.Errorf("knxproj: %s (%s): %q is not a number", a.short(ref), p.Name, value)
		}

		return value, inRange(v, t.Number.Min, t.Number.Max)

	case t.Time != nil:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return "", fmt.Errorf("knxproj: %s (%s): %q is not a whole number of %s", a.short(ref), p.Name, value, t.Time.Unit)
		}

		return value, inRange(float64(n), t.Time.Min, t.Time.Max)

	case t.Float != nil:
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", fmt.Errorf("knxproj: %s (%s): %q is not a number", a.short(ref), p.Name, value)
		}

		return value, inRange(v, t.Float.Min, t.Float.Max)

	case t.Text != nil:
		if len(value) > t.Text.SizeInBit/8 {
			return "", fmt.Errorf("knxproj: %s (%s): more than %d bytes", a.short(ref), p.Name, t.Text.SizeInBit/8)
		}

		return value, nil
	}

	return "", fmt.Errorf("knxproj: %s (%s): its type cannot be set", a.short(ref), p.Name)
}

// calculation returns the ParameterCalculation that a parameter reference is an input (L) or
// output (R) of.
func (a *Application) calculation(ref string) (calc *xCalculation, output bool) {
	for i := range a.x.Static.Calculations {
		c := &a.x.Static.Calculations[i]

		for _, r := range c.R {
			if r.RefID == ref {
				return c, true
			}
		}

		for _, l := range c.L {
			if l.RefID == ref {
				return c, false
			}
		}
	}

	return nil, false
}

// SetParameters sets parameters of a device in order, as in its Parameters window: each must be
// shown when it is set, and the Assigns of the branches that open run after each.
//
// The scripts of ParameterCalculations are not run: when an input of one changes, its outputs
// must be among the settings (computed by hand), or SetParameters fails. With force, hidden and
// read-only parameters can be set too.
func (e *Editor) SetParameters(addr cemi.IndividualAddr, settings []Setting, force bool) ([]Changed, error) {
	d, err := e.device(addr)
	if err != nil {
		return nil, err
	}

	a := d.app
	values := d.values()
	original := values
	explicit := make(map[string]bool)

	var changed []Changed
	var touched []string

	for _, s := range settings {
		shown := a.evaluate(values).shownParams()

		ref, err := a.resolve(s.Key, shown)
		if err != nil {
			return nil, err
		}

		info := a.describeParameter(ref, nil, "", false)
		calc, output := a.calculation(ref)

		switch {
		case force, output:
		case !shown[ref]:
			return nil, fmt.Errorf("knxproj: %s: %s (%s) is not shown with the parameters as they are: set the ones that show it first", addr, info.Ref, info.Text)
		case info.Access == "None" || info.Access == "Read":
			return nil, fmt.Errorf("knxproj: %s: %s (%s) cannot be changed (access %s)", addr, info.Ref, info.Text, info.Access)
		}

		v, err := a.coerce(ref, s.Value)
		if err != nil {
			return nil, err
		}

		explicit[ref] = true
		c := Changed{Ref: info.Ref, Text: info.Text, Value: v, By: "set"}
		if calc != nil {
			c.Calculation = calc.Name
		}

		changed = append(changed, c)
		touched = append(touched, ref)

		var log []change
		var ok bool

		values, log, _, ok = a.apply(values, map[string]string{ref: v}, false)
		if !ok {
			return nil, fmt.Errorf("knxproj: %s: the Assigns after %s do not settle", addr, info.Ref)
		}

		for _, l := range log {
			c := Changed{Ref: a.short(l.ref), Text: a.describeParameter(l.ref, nil, "", false).Text, Value: l.value, By: "assign"}
			if calc, _ := a.calculation(l.ref); calc != nil {
				c.Calculation = calc.Name
			}

			changed = append(changed, c)
			touched = append(touched, l.ref)
		}
	}

	if err := a.checkCalculations(original, values, explicit); err != nil {
		return nil, fmt.Errorf("knxproj: %s: %w", addr, err)
	}

	d.store(values, touched)
	e.writeTree(d, values)
	e.touch(d, "ParametersLoaded")

	return changed, nil
}

// checkCalculations fails if an input of a ParameterCalculation changed and not all its outputs
// were set.
func (a *Application) checkCalculations(before, after map[string]string, explicit map[string]bool) error {
	for i := range a.x.Static.Calculations {
		c := &a.x.Static.Calculations[i]

		changed := false
		for _, l := range c.L {
			changed = changed || a.value(l.RefID, before) != a.value(l.RefID, after)
		}

		if !changed {
			continue
		}

		var missing []string
		for _, r := range c.R {
			if !explicit[r.RefID] {
				missing = append(missing, a.short(r.RefID))
			}
		}

		if len(missing) > 0 {
			return fmt.Errorf("an input of the calculation %q (%s) changed, whose script is not run: set its outputs %s as the script would",
				c.Name, c.Language, strings.Join(missing, ", "))
		}
	}

	return nil
}

// OpenParameters does what opening the Parameters window of a device does in ETS: the Assigns of
// all active branches run, and the GroupObjectTree is written, without which ETS shows no group
// objects of the device. AddDevice does it for a new device.
func (e *Editor) OpenParameters(addr cemi.IndividualAddr) ([]Changed, error) {
	d, err := e.device(addr)
	if err != nil {
		return nil, err
	}

	a := d.app
	values := d.values()

	after, log, _, ok := a.apply(values, nil, true)
	if !ok {
		return nil, fmt.Errorf("knxproj: %s: the Assigns do not settle", addr)
	}

	if err := a.checkCalculations(values, after, nil); err != nil {
		return nil, fmt.Errorf("knxproj: %s: %w", addr, err)
	}

	var changed []Changed
	var touched []string

	for _, l := range log {
		changed = append(changed, Changed{Ref: a.short(l.ref), Text: a.describeParameter(l.ref, nil, "", false).Text, Value: l.value, By: "assign"})
		touched = append(touched, l.ref)
	}

	if len(touched) > 0 {
		d.store(after, touched)
	}

	e.writeTree(d, after)
	e.touch(d, "")

	return changed, nil
}

// writeTree writes the GroupObjectTree of a device for its values.
func (e *Editor) writeTree(d *editDevice, values map[string]string) {
	d.elem.remove(func(c *xmlElem) bool { return c.name.Local == "GroupObjectTree" })

	root := d.app.objectTree(values)
	if len(root.objects) == 0 && len(root.nodes) == 0 {
		return
	}

	var build func(n *treeNode, el *xmlElem, depth int)

	build = func(n *treeNode, el *xmlElem, depth int) {
		if len(n.objects) > 0 {
			el.setAttr("GroupObjectInstances", strings.Join(n.objects, " "))
		}

		if len(n.nodes) == 0 {
			return
		}

		nodes := newElem("Nodes")
		el.add(nodes, depth)

		for _, c := range n.nodes {
			node := newElem("Node", "Type", c.kind, "RefId", c.ref)
			build(c, node, depth+2)
			nodes.add(node, depth+1)
		}
	}

	tree := newElem("GroupObjectTree")
	build(root, tree, d.depth+1)

	d.insertChild(tree)
}

// insertChild adds a child to the device in the place of its name.
func (d *editDevice) insertChild(c *xmlElem) {
	i := slices.Index(deviceChildren, c.name.Local)

	var before *xmlElem
	for _, next := range deviceChildren[i+1:] {
		if before = d.elem.child(next); before != nil {
			break
		}
	}

	d.elem.insert(c, d.depth, before)
}

// groupRanges returns the GroupRanges of the installation.
func (e *Editor) groupRanges() (*xmlElem, error) {
	inst := e.zero.root.path("Project", "Installations", "Installation")
	if inst == nil {
		return nil, fmt.Errorf("knxproj: the project has no installation")
	}

	gas := inst.child("GroupAddresses")
	if gas == nil {
		gas = newElem("GroupAddresses")
		inst.insert(gas, 3, inst.child("Trades"))
	}

	ranges := gas.child("GroupRanges")
	if ranges == nil {
		ranges = newElem("GroupRanges")
		gas.add(ranges, 4)
	}

	return ranges, nil
}

// AddGroupRange adds a main group (middle < 0) or a middle group of a main group, which must be
// there.
func (e *Editor) AddGroupRange(main, middle int, name string) error {
	if main < 0 || main > 31 || middle > 7 {
		return fmt.Errorf("knxproj: no group range %d/%d", main, middle)
	}

	ranges, err := e.groupRanges()
	if err != nil {
		return err
	}

	start, end, parent, depth := main*2048, main*2048+2047, ranges, 5

	if middle >= 0 {
		parent = findRange(ranges, start, end)
		if parent == nil {
			return fmt.Errorf("knxproj: add the main group %d before %d/%d", main, main, middle)
		}

		start, end, depth = main*2048+middle*256, main*2048+middle*256+255, 6
	}

	if start == 0 {
		start = 1 // 0/0/0 is not a group address
	}

	if findRange(parent, start, end) != nil {
		return fmt.Errorf("knxproj: the group range %s is there", rangeName(main, middle))
	}

	r := newElem("GroupRange", "Id", e.nextID(e.idPrefix()+"_GR-"), "RangeStart", strconv.Itoa(start),
		"RangeEnd", strconv.Itoa(end), "Name", name, "Puid", e.newPuid())
	r.open(depth + 1)

	var before *xmlElem
	for _, c := range parent.children("GroupRange") {
		if n, _ := strconv.Atoi(c.attr("RangeStart")); n > start {
			before = c
			break
		}
	}

	parent.insert(r, depth, before)
	e.touch(nil, "")

	return nil
}

func rangeName(main, middle int) string {
	if middle < 0 {
		return strconv.Itoa(main)
	}

	return fmt.Sprintf("%d/%d", main, middle)
}

// findRange returns the child GroupRange of e with the start and end.
func findRange(e *xmlElem, start, end int) *xmlElem {
	for _, c := range e.children("GroupRange") {
		s, _ := strconv.Atoi(c.attr("RangeStart"))
		t, _ := strconv.Atoi(c.attr("RangeEnd"))

		if (s == start || s == 1 && start == 0) && t == end {
			return c
		}
	}

	return nil
}

// AddGroupAddress adds a group address to the narrowest group range that has room for it. The
// datapoint type is "1.001", "9" or as ETS writes it, DPST-1-1; empty for none.
func (e *Editor) AddGroupAddress(ga cemi.GroupAddr, name, dpt string) error {
	if ga == 0 {
		return fmt.Errorf("knxproj: 0/0/0 is not a group address")
	}

	for _, have := range e.groupAddresses() {
		if have.addr == ga {
			return fmt.Errorf("knxproj: the group address %s is there", ga)
		}
	}

	ranges, err := e.groupRanges()
	if err != nil {
		return err
	}

	n := int(ga)
	parent, depth := (*xmlElem)(nil), 0

	var find func(el *xmlElem, d int)

	find = func(el *xmlElem, d int) {
		for _, c := range el.children("GroupRange") {
			s, _ := strconv.Atoi(c.attr("RangeStart"))
			t, _ := strconv.Atoi(c.attr("RangeEnd"))

			if s <= n && n <= t {
				parent, depth = c, d
				find(c, d+1)
			}
		}
	}

	find(ranges, 6)

	if parent == nil {
		return fmt.Errorf("knxproj: no group range has %s: add one", ga)
	}

	t, err := datapointType(dpt)
	if err != nil {
		return err
	}

	attrs := []string{"Id", e.nextID(e.idPrefix() + "_GA-"), "Address", strconv.Itoa(n), "Name", name}
	if t != "" {
		attrs = append(attrs, "DatapointType", t)
	}

	el := newElem("GroupAddress", append(attrs, "Puid", e.newPuid())...)

	var before *xmlElem
	for _, c := range parent.children("GroupAddress") {
		if m, _ := strconv.Atoi(c.attr("Address")); m > n {
			before = c
			break
		}
	}

	if len(parent.children("")) == 0 {
		parent.items = nil // an empty range was written with an end tag
		parent.add(el, depth)
	} else {
		parent.insert(el, depth, before)
	}

	e.touch(nil, "")

	return nil
}

var dptPattern = regexp.MustCompile(`^(\d+)(?:\.(\d+))?$`)

// datapointType returns a datapoint type as the project writes it.
func datapointType(s string) (string, error) {
	if s == "" || strings.HasPrefix(s, "DPT-") || strings.HasPrefix(s, "DPST-") {
		return s, nil
	}

	m := dptPattern.FindStringSubmatch(s)
	if m == nil {
		return "", fmt.Errorf("knxproj: datapoint type %q: want 1.001, 9 or DPST-1-1", s)
	}

	main, _ := strconv.Atoi(m[1])
	if m[2] == "" {
		return fmt.Sprintf("DPT-%d", main), nil
	}

	sub, _ := strconv.Atoi(m[2])

	return fmt.Sprintf("DPST-%d-%d", main, sub), nil
}

// Link links a group object of a device with a group address, as the last one or, with sending,
// as the first one, which the object sends to. The object is its number or its ComObjectRef ID,
// and must be in use with the parameters of the device.
func (e *Editor) Link(addr cemi.IndividualAddr, object string, ga cemi.GroupAddr, sending bool) error {
	return e.link(addr, object, ga, true, sending)
}

// Unlink removes a group address from the links of a group object.
func (e *Editor) Unlink(addr cemi.IndividualAddr, object string, ga cemi.GroupAddr) error {
	return e.link(addr, object, ga, false, false)
}

func (e *Editor) link(addr cemi.IndividualAddr, object string, ga cemi.GroupAddr, add, sending bool) error {
	d, err := e.device(addr)
	if err != nil {
		return err
	}

	a := d.app

	var gaID string
	for id, have := range e.groupAddresses() {
		if have.addr == ga {
			gaID = id
		}
	}

	if gaID == "" {
		return fmt.Errorf("knxproj: no group address %s", ga)
	}

	ref, err := a.resolveObject(object, a.evaluate(d.values()))
	if err != nil {
		return fmt.Errorf("knxproj: %s: %w", addr, err)
	}

	short := a.short(ref)
	block := d.child("ComObjectInstanceRefs", add)

	var inst *xmlElem
	if block != nil {
		for _, r := range block.children("ComObjectInstanceRef") {
			if a.full(r.attr("RefId")) == ref {
				inst = r
			}
		}
	}

	if inst == nil {
		if !add {
			return fmt.Errorf("knxproj: %s: object %s has no links", addr, object)
		}

		inst = newElem("ComObjectInstanceRef", "RefId", short)
		if ch := a.channelOf[ref]; ch != "" {
			inst.setAttr("ChannelId", a.short(ch))
		}

		block.add(inst, d.depth+1)
	}

	links := strings.Fields(inst.attr("Links"))
	i := slices.Index(links, gaID)

	switch {
	case add && i >= 0 && (!sending || i == 0):
		return nil
	case add && i >= 0:
		links = append([]string{gaID}, slices.Delete(links, i, i+1)...)
	case add && sending:
		links = append([]string{gaID}, links...)
	case add:
		links = append(links, gaID)
	case i < 0:
		return fmt.Errorf("knxproj: %s: object %s is not linked with %s", addr, object, ga)
	default:
		links = slices.Delete(links, i, i+1)
	}

	if len(links) > 0 {
		inst.setAttr("Links", strings.Join(links, " "))
	} else {
		inst.removeAttr("Links")
	}

	e.touch(d, "CommunicationPartLoaded")

	return nil
}

// resolveObject finds a group object reference in use: by its number or its ComObjectRef ID.
func (a *Application) resolveObject(object string, ev *evaluation) (string, error) {
	var found []string

	n, numErr := strconv.Atoi(object)

	for _, s := range ev.objects {
		if slices.Contains(found, s.ref) {
			continue
		}

		switch {
		case numErr == nil:
			if r := a.objRefs[s.ref]; r != nil && a.objects[r.RefID] != nil && a.objects[r.RefID].Number == n {
				found = append(found, s.ref)
			}
		case a.full(object) == s.ref:
			found = append(found, s.ref)
		}
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf("group object %s is not in use with the parameters of the device", object)
	case 1:
		return found[0], nil
	}

	for i := range found {
		found[i] = a.short(found[i])
	}

	return "", fmt.Errorf("group object %s is in use %d times: give one of %s", object, len(found), strings.Join(found, ", "))
}
