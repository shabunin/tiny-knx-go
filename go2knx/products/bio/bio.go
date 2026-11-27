// Package bio describes a binary input/output module with four channels, each one an input (a
// contact that switches) or an output (a relay that is switched), chosen in ETS.
//
// An input sends on closing and on opening what its parameters say (on, off, toggle), after a
// debounce time, optionally its state cyclically, and can be locked. An output follows its switch
// object, reports its state, comes back after bus voltage recovery off, on or as before, and can
// switch itself off after a staircase time. The module can send a heartbeat.
package bio

import (
	"fmt"

	"github.com/shabunin/tiny-knx-go/device"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
)

// Channels is the number of channels.
const Channels = 4

// Functions of a channel (parameter Function).
const (
	Disabled = 0
	Input    = 1
	Output   = 2
)

// Actions of an input on closing and on opening.
const (
	Nothing = 0
	On      = 1
	Off     = 2
	Toggle  = 3
)

// States of an output after bus voltage recovery.
const (
	RecoverOff  = 0
	RecoverOn   = 1
	RecoverLast = 2
)

// Param returns the name of a parameter of channel ch (1 to Channels), e.g. Param(2, "Function")
// is "Ch2Function".
func Param(ch int, name string) string {
	return fmt.Sprintf("Ch%d%s", ch, name)
}

// Names of the group objects of channel ch.
func InputSwitch(ch int) string  { return fmt.Sprintf("Input %d: Switch", ch) }
func InputLock(ch int) string    { return fmt.Sprintf("Input %d: Lock", ch) }
func OutputSwitch(ch int) string { return fmt.Sprintf("Output %d: Switch", ch) }
func OutputStatus(ch int) string { return fmt.Sprintf("Output %d: Status", ch) }

// Heartbeat is the name of the heartbeat object.
const Heartbeat = "Heartbeat"

const (
	c = device.FlagCommunicate
	r = device.FlagRead
	w = device.FlagWrite
	t = device.FlagTransmit
	u = device.FlagUpdate
)

// Product is the module.
var Product = describe()

func describe() *product.Product {
	p := &product.Product{Name: "Binary input/output 4-fold", OrderNumber: "TKBIO4", Application: 0x7406, Version: 0x10}

	enabled := product.Enum("Enabled", 1, product.Option{Value: 0, Text: "Disabled"}, product.Option{Value: 1, Text: "Enabled"})
	seconds := product.Number("Seconds", 16, 1, 65535)
	debounce := product.Number("Debounce", 16, 0, 1000)

	function := product.Enum("Function", 2,
		product.Option{Value: Disabled, Text: "Disabled"},
		product.Option{Value: Input, Text: "Input"},
		product.Option{Value: Output, Text: "Output"})
	contact := product.Enum("Contact", 1,
		product.Option{Value: 0, Text: "Normally open"},
		product.Option{Value: 1, Text: "Normally closed"})
	action := product.Enum("Action", 2,
		product.Option{Value: Nothing, Text: "Nothing"},
		product.Option{Value: On, Text: "On"},
		product.Option{Value: Off, Text: "Off"},
		product.Option{Value: Toggle, Text: "Toggle"})
	recovery := product.Enum("Recovery", 2,
		product.Option{Value: RecoverOff, Text: "Off"},
		product.Option{Value: RecoverOn, Text: "On"},
		product.Option{Value: RecoverLast, Text: "As before"})

	g := p.Block("General")
	g.Param("StartupDelay", "Startup delay (s)", product.Number("Delay", 8, 0, 60), 2)
	heartbeat := g.Param("HeartbeatEnabled", "Heartbeat", enabled, 0)
	g.When(heartbeat, 1, func(b *product.Block) {
		b.Param("HeartbeatPeriod", "Heartbeat period (s)", seconds, 60)
		b.Object(Heartbeat, "Trigger", "1.017", c|t)
	})

	for ch := 1; ch <= Channels; ch++ {
		b := p.Channel(fmt.Sprintf("Channel %d", ch))
		f := b.Param(Param(ch, "Function"), "Function", function, Disabled)

		b.When(f, Input, func(b *product.Block) {
			b.Param(Param(ch, "Contact"), "Contact", contact, 0)
			b.Param(Param(ch, "Closing"), "On closing", action, On)
			b.Param(Param(ch, "Opening"), "On opening", action, Off)
			b.Param(Param(ch, "Debounce"), "Debounce time (ms)", debounce, 30)
			cyclic := b.Param(Param(ch, "Cyclic"), "Send the state cyclically", enabled, 0)
			b.When(cyclic, 1, func(b *product.Block) {
				b.Param(Param(ch, "Cycle"), "Cycle time (s)", seconds, 300)
			})

			// Status telegrams of the switched devices update the object, so that toggling follows them.
			b.Object(InputSwitch(ch), "On/Off", "1.001", c|w|t|u)
			b.Object(InputLock(ch), "Lock", "1.003", c|w)
		})

		b.When(f, Output, func(b *product.Block) {
			b.Param(Param(ch, "Relay"), "Relay", contact, 0)
			b.Param(Param(ch, "Recovery"), "State after bus voltage recovery", recovery, RecoverOff)
			staircase := b.Param(Param(ch, "Staircase"), "Staircase function", enabled, 0)
			b.When(staircase, 1, func(b *product.Block) {
				b.Param(Param(ch, "StaircaseTime"), "Staircase time (s)", seconds, 60)
			})

			b.Object(OutputSwitch(ch), "On/Off", "1.001", c|w)
			b.Object(OutputStatus(ch), "On/Off", "1.001", c|r|t)
		})
	}

	if err := p.Check(); err != nil {
		panic(err)
	}

	return p
}

// Object returns the index (number - 1) of the named group object.
func Object(name string) int {
	for _, o := range Product.GroupObjects() {
		if o.Name == name {
			return o.Number - 1
		}
	}

	panic("bio: no group object " + name)
}
