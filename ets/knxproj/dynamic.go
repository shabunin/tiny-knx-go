package knxproj

import (
	"maps"
	"strconv"
	"strings"
)

// The Dynamic section of an application program decides, with the parameter values of a device,
// which parameters ETS shows and which group objects the device has. The rules here are those
// that coil-claude-skills (knxproj_app.py) checked against ETS 6.3 on several hundred devices:
//
//   - a choose takes the value of its parameter only if the parameter is shown (an active
//     ParameterRefRef), internal (no ParameterRefRef anywhere) or stored for the device; a
//     parameter that is shown elsewhere but hidden now, without a stored value, matches no test,
//     only the default when;
//   - since that depends on what is shown, the evaluation repeats until it no longer changes;
//   - ETS runs the Assigns of a when that becomes active, and of all active whens when the
//     Parameters window of the device is opened;
//   - the GroupObjectTree has a node for each active Channel with a text and each ParameterBlock
//     with ShowInComObjectTree, each group object on the nearest node.

// An evaluation is what the Dynamic section shows for some parameter values.
type evaluation struct {
	params  []shown // ParameterRefRefs, in the order shown
	objects []shown // ComObjectRefRefs
	blocks  []string

	whens   map[*xNode]bool // active whens
	assigns []assignment

	// active is the set of shown parameters of the pass before, nil in the first one.
	active map[string]bool

	// modules is set if the section has modules, which are not evaluated.
	modules bool
}

// shown is a parameter or group object reference with the blocks and channels it is in.
type shown struct {
	ref  string
	path []string
}

// An assignment is an Assign of the Dynamic section and the when it is in (nil outside of any).
type assignment struct {
	when *xNode
	node *xNode
}

// shownParams returns the set of the parameter references shown.
func (ev *evaluation) shownParams() map[string]bool {
	m := make(map[string]bool, len(ev.params))
	for _, s := range ev.params {
		m[s.ref] = true
	}

	return m
}

// evaluate evaluates the Dynamic section for values, by ParameterRef ID; the values not given
// are the defaults.
func (a *Application) evaluate(values map[string]string) *evaluation {
	a.index()

	var ev *evaluation
	var active map[string]bool

	for pass := 0; pass < 8; pass++ {
		ev = &evaluation{whens: make(map[*xNode]bool), active: active}
		a.walk(&a.x.Dynamic, values, nil, nil, ev)

		shown := ev.shownParams()
		if active != nil && maps.Equal(shown, active) {
			break
		}

		active = shown
	}

	return ev
}

func (a *Application) walk(n *xNode, values map[string]string, path []string, when *xNode, ev *evaluation) {
	for i := range n.Children {
		k := &n.Children[i]

		switch k.XMLName.Local {
		case "choose":
			for _, w := range a.activeWhens(k, values, ev.active) {
				ev.whens[w] = true
				a.walk(w, values, path, w, ev)
			}

		case "ParameterRefRef":
			ev.params = append(ev.params, shown{ref: k.attr("RefId"), path: path})

		case "ComObjectRefRef":
			ev.objects = append(ev.objects, shown{ref: k.attr("RefId"), path: path})

		case "Assign":
			ev.assigns = append(ev.assigns, assignment{when: when, node: k})

		case "Channel", "ParameterBlock":
			if id := k.attr("ParamRefId"); id != "" {
				ev.blocks = append(ev.blocks, id)
			}

			text := k.attr("Text")
			if text == "" {
				text = k.attr("Name")
			}

			a.walk(k, values, append(path[:len(path):len(path)], text), when, ev)

		case "Module", "Repeat":
			ev.modules = true

		default:
			a.walk(k, values, path, when, ev)
		}
	}
}

// activeWhens returns the whens of a choose that match the value of its parameter, or its
// default when if none does.
func (a *Application) activeWhens(choose *xNode, values map[string]string, active map[string]bool) []*xNode {
	value, ok := a.chooseValue(choose.attr("ParamRefId"), values, active)

	var whens []*xNode

	if ok {
		for i := range choose.Children {
			w := &choose.Children[i]
			if w.XMLName.Local == "when" && w.attr("test") != "" && matches(w.attr("test"), value) {
				whens = append(whens, w)
			}
		}
	}

	if len(whens) == 0 {
		for i := range choose.Children {
			w := &choose.Children[i]
			if w.XMLName.Local == "when" && w.attr("test") == "" && strings.EqualFold(w.attr("default"), "true") {
				whens = append(whens, w)
			}
		}
	}

	return whens
}

// chooseValue returns the value of a parameter reference for a choose, and false if ETS takes it
// for not set: the parameter is shown somewhere, but not now, and has no stored value.
func (a *Application) chooseValue(ref string, values map[string]string, active map[string]bool) (string, bool) {
	if _, ok := a.paramRefs[ref]; !ok {
		return "", false
	}

	if _, stored := values[ref]; active == nil || active[ref] || stored || a.refCount[ref] == 0 {
		return a.value(ref, values), true
	}

	return "", false
}

// value returns the value of a parameter reference: the one given, else the default of the
// reference, else that of the parameter.
func (a *Application) value(ref string, values map[string]string) string {
	if v, ok := values[ref]; ok {
		return v
	}

	return a.defaultValue(ref)
}

// defaultValue returns the default of a parameter reference.
func (a *Application) defaultValue(ref string) string {
	a.index()

	r, ok := a.paramRefs[ref]
	if !ok {
		return ""
	}

	if r.Value != nil {
		return *r.Value
	}

	if p, ok := a.params[r.RefID]; ok {
		return p.Value
	}

	return ""
}

// A change is a parameter value that a change of others brought: an Assign.
type change struct {
	ref, value string
}

// apply returns values with changes and the Assigns that ETS runs then: those of the whens that
// become active, until nothing changes. With fresh, all active whens count as new, as when the
// Parameters window of the device is opened. The Assigns' changes are returned too.
func (a *Application) apply(values, changes map[string]string, fresh bool) (map[string]string, []change, *evaluation, bool) {
	before := a.evaluate(values)
	if fresh {
		before.whens = map[*xNode]bool{}
	}

	now := maps.Clone(values)
	maps.Copy(now, changes)

	var log []change

	for round := 0; round < 32; round++ {
		after := a.evaluate(now)
		applied := false

		for _, as := range after.assigns {
			if as.when == nil || before.whens[as.when] || !after.whens[as.when] {
				continue
			}

			target := as.node.attr("TargetParamRefRef")
			if _, ok := a.paramRefs[target]; !ok {
				continue
			}

			v, ok := "", false
			for _, at := range as.node.Attrs {
				if at.Name.Local == "Value" {
					v, ok = at.Value, true
				}
			}

			if !ok {
				src := as.node.attr("SourceParamRefRef")
				if _, known := a.paramRefs[src]; !known {
					continue
				}

				v = a.value(src, now)
			}

			if a.value(target, now) == v {
				continue
			}

			now[target] = v
			log = append(log, change{ref: target, value: v})
			applied = true
		}

		before = after

		if !applied {
			return now, log, after, true
		}
	}

	return now, log, nil, false
}

// A treeNode is a node of the GroupObjectTree of a device: a Channel or a Folder.
type treeNode struct {
	kind, ref string // short IDs, as in the project
	objects   []string
	nodes     []*treeNode
}

// objectTree returns the GroupObjectTree of a device with values, as ETS writes it.
func (a *Application) objectTree(values map[string]string) *treeNode {
	active := a.evaluate(values).shownParams()
	root := &treeNode{kind: "Root"}

	var walk func(n *xNode, at *treeNode)

	walk = func(n *xNode, at *treeNode) {
		for i := range n.Children {
			k := &n.Children[i]

			switch k.XMLName.Local {
			case "choose":
				for _, w := range a.activeWhens(k, values, active) {
					walk(w, at)
				}

			case "ComObjectRefRef":
				at.objects = append(at.objects, a.short(k.attr("RefId")))

			case "Channel":
				if k.attr("Text") == "" {
					walk(k, at)
					continue
				}

				node := &treeNode{kind: "Channel", ref: a.short(k.attr("Id"))}
				at.nodes = append(at.nodes, node)
				walk(k, node)

			case "ParameterBlock":
				if !strings.EqualFold(k.attr("ShowInComObjectTree"), "true") {
					walk(k, at)
					continue
				}

				node := &treeNode{kind: "Folder", ref: a.short(k.attr("Id"))}
				at.nodes = append(at.nodes, node)
				walk(k, node)

			default:
				walk(k, at)
			}
		}
	}

	walk(&a.x.Dynamic, root)

	// Folders without objects are not written, channels are.
	var prune func(n *treeNode) bool

	prune = func(n *treeNode) bool {
		var kept []*treeNode

		for _, c := range n.nodes {
			if prune(c) || c.kind == "Channel" {
				kept = append(kept, c)
			}
		}

		n.nodes = kept

		return len(n.objects) > 0 || len(n.nodes) > 0
	}

	prune(root)

	return root
}

// short returns an ID of the application without the application's prefix, as the project keeps
// references: M-0071_A-4241-16-CD69_O-1_R-506 → O-1_R-506.
func (a *Application) short(id string) string {
	return strings.TrimPrefix(id, a.ID+"_")
}

// full returns the ID of the application for a short one.
func (a *Application) full(id string) string {
	if strings.HasPrefix(id, a.ID+"_") {
		return id
	}

	return a.ID + "_" + id
}

// A usage is what the Dynamic section of an application program puts in use for a device, with
// its parameter values: the parameter references and group object references that ETS shows.
type usage struct {
	params  map[string]bool // ParameterRef IDs
	objects map[string]bool // ComObjectRef IDs

	// hasObjects is set if the Dynamic section chooses group object references at all.
	hasObjects bool
}

// usage evaluates the Dynamic section with the parameter values of the device.
func (d *Device) usage(a *Application) *usage {
	ev := a.evaluate(d.values(a))
	u := &usage{params: ev.shownParams(), objects: make(map[string]bool)}

	for _, id := range ev.blocks {
		u.params[id] = true
	}

	for _, o := range ev.objects {
		u.objects[o.ref] = true
	}

	u.hasObjects = a.objectRefRefs > 0

	return u
}

// values returns the stored parameter values of the device by full ParameterRef ID.
func (d *Device) values(a *Application) map[string]string {
	values := make(map[string]string, len(d.params))
	for ref, v := range d.params {
		values[a.full(ref)] = v
	}

	return values
}

// index builds the maps of the application.
func (a *Application) index() {
	if a.params != nil {
		return
	}

	st := &a.x.Static
	a.params = make(map[string]*xParameter)
	a.paramRefs = make(map[string]*xParameterRef)
	a.types = make(map[string]*xParameterType)
	a.objRefs = make(map[string]*xComObject)
	a.objects = make(map[string]*xComObject)
	a.refCount = make(map[string]int)
	a.channelOf = make(map[string]string)

	for i := range st.Parameters {
		a.params[st.Parameters[i].ID] = &st.Parameters[i]
	}

	for i := range st.Unions {
		for j := range st.Unions[i].Parameters {
			p := &st.Unions[i].Parameters[j]
			a.params[p.ID] = p
		}
	}

	for i := range st.ParameterRefs {
		a.paramRefs[st.ParameterRefs[i].ID] = &st.ParameterRefs[i]
	}

	for i := range st.ParameterTypes {
		a.types[st.ParameterTypes[i].ID] = &st.ParameterTypes[i]
	}

	for i := range st.ComObjectTable.ComObjects {
		a.objects[st.ComObjectTable.ComObjects[i].ID] = &st.ComObjectTable.ComObjects[i]
	}

	for i := range st.ComObjectRefs {
		a.objRefs[st.ComObjectRefs[i].ID] = &st.ComObjectRefs[i]
	}

	// The channels of the group object references: those in one channel only, as ETS writes the
	// ChannelId of a link.
	channels := make(map[string]map[string]bool)

	var walk func(n *xNode, channel string)

	walk = func(n *xNode, channel string) {
		for i := range n.Children {
			k := &n.Children[i]

			switch k.XMLName.Local {
			case "ParameterRefRef":
				a.refCount[k.attr("RefId")]++
			case "ComObjectRefRef":
				a.objectRefRefs++

				if channel != "" {
					ref := k.attr("RefId")
					if channels[ref] == nil {
						channels[ref] = make(map[string]bool)
					}

					channels[ref][channel] = true
				}
			case "Channel":
				walk(k, k.attr("Id"))
				continue
			}

			walk(k, channel)
		}
	}

	walk(&a.x.Dynamic, "")

	for ref, cs := range channels {
		if len(cs) == 1 {
			for c := range cs {
				a.channelOf[ref] = c
			}
		}
	}
}

// matches reports whether a value passes the test of a when: values separated by spaces, each
// possibly with a relational operator (<, <=, >, >=, !=, =).
func matches(test, value string) bool {
	for _, t := range strings.Fields(test) {
		op := "="

		for _, o := range []string{"<=", ">=", "!=", "<", ">", "="} {
			if strings.HasPrefix(t, o) {
				op, t = o, t[len(o):]
				break
			}
		}

		v, err1 := strconv.ParseFloat(value, 64)
		w, err2 := strconv.ParseFloat(t, 64)

		if err1 != nil || err2 != nil {
			if op == "=" && value == t || op == "!=" && value != t {
				return true
			}

			continue
		}

		switch {
		case op == "=" && v == w, op == "!=" && v != w, op == "<" && v < w, op == "<=" && v <= w,
			op == ">" && v > w, op == ">=" && v >= w:
			return true
		}
	}

	return false
}
