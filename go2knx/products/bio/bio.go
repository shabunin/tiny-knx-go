// Package bio is a binary input/output module with four channels, each one an input (a contact
// that switches) or an output (a relay that is switched), chosen in ETS. bio.star describes it in
// Starlark (package ets/product/script); this package gives Go programs the product and the names
// of its parameters and objects, and tkbio4 is its firmware side, generated from the description.
//
// An input sends on closing and on opening what its parameters say (on, off, toggle), after a
// debounce time, optionally its state cyclically, and can be locked. An output follows its switch
// object, reports its state, comes back after bus voltage recovery off, on or as before, and can
// switch itself off after a staircase time. The module can send a heartbeat.
package bio

//go:generate go run ../../cmd/knxprod -go tkbio4/tkbio4.go bio.star

import (
	_ "embed"
	"fmt"

	"github.com/shabunin/tiny-knx-go/go2knx/ets/product/script"
)

// Channels is the number of channels (CHANNELS of bio.star, as are the constants below).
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
// is "Ch2Function", as the template of the channels names them.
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

//go:embed bio.star
var description string

// Product is the module, described in bio.star.
var Product = script.MustLoad("bio.star", description)

// Object returns the index (number - 1) of the named group object.
func Object(name string) int {
	for _, o := range Product.GroupObjects() {
		if o.Name == name {
			return o.Number - 1
		}
	}

	panic("bio: no group object " + name)
}
