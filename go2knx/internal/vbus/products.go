// Package vbus simulates a small installation for knxvbus: a switch actuator, a dimmer, push
// buttons, a thermostat, a heating actuator and a binary input/output module, all programmable
// by ETS, and the rooms whose
// temperature the heating changes and the thermostats measure.
package vbus

import (
	"fmt"

	"github.com/shabunin/tiny-knx-go/device"
	"github.com/shabunin/tiny-knx-go/go2knx/ets/product"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio"
)

const (
	c = device.FlagCommunicate
	r = device.FlagRead
	w = device.FlagWrite
	t = device.FlagTransmit
	u = device.FlagUpdate
)

var (
	enabled = []product.Option{{Value: 0, Text: "Disabled"}, {Value: 1, Text: "Enabled"}}
	rooms   = []product.Option{{Value: 1, Text: "Room 1"}, {Value: 2, Text: "Room 2"}, {Value: 3, Text: "Room 3"}, {Value: 4, Text: "Room 4"}}
)

// enum and number make a type of its own for a parameter, named after it, as the products had
// before types were shared.
func enum(name string, options ...product.Option) *product.Type {
	return product.Enum(name, 8, options...)
}

func number(name string, bits, min, max int) *product.Type {
	return product.Number(name, bits, min, max)
}

// Switch is a 2-fold switch actuator with a staircase function.
var Switch = func() *product.Product {
	p := &product.Product{Name: "Switch actuator 2-fold", OrderNumber: "TKGSA2", Application: 0x7401, Version: 0x10}

	for _, name := range []string{"A", "B"} {
		b := p.Block("Channel " + name)
		b.Param(name+"restart", "State after bus voltage recovery", enum(name+"restart", product.Option{Value: 0, Text: "Off"}, product.Option{Value: 1, Text: "On"}), 0)
		b.Param(name+"staircase", "Staircase function", enum(name+"staircase", enabled...), 0)
		b.Param(name+"time", "Staircase time (s)", number(name+"time", 16, 1, 3600), 60)
		b.Object(name+": Switch", "On/Off", "1.001", c|w)
		b.Object(name+": Status", "On/Off", "1.001", c|r|t)
	}

	return p
}()

// Dimmer is a universal dimmer with one channel.
var Dimmer = func() *product.Product {
	p := &product.Product{Name: "Dimming actuator 1-fold", OrderNumber: "TKGDA1", Application: 0x7402, Version: 0x10}

	b := p.Block("Dimmer")
	b.Param("on", "Brightness when switched on (%)", number("on", 8, 1, 100), 100)
	b.Param("min", "Minimum brightness (%)", number("min", 8, 1, 50), 5)
	b.Param("speed", "Dimming time 0-100 % (s)", number("speed", 8, 1, 30), 4)
	b.Object("Switch", "On/Off", "1.001", c|w)
	b.Object("Dimming", "Relative dimming", "3.007", c|w)
	b.Object("Brightness", "Absolute value", "5.001", c|w)
	b.Object("Status switch", "On/Off", "1.001", c|r|t)
	b.Object("Status brightness", "Value", "5.001", c|r|t)

	return p
}()

// Functions of a push button.
const (
	buttonDisabled = iota
	buttonToggle
	buttonOn
	buttonOff
	buttonDim
)

// Buttons is a push button with four buttons, each switching, or switching and dimming.
var Buttons = func() *product.Product {
	p := &product.Product{Name: "Push button 4-fold", OrderNumber: "TKGPB4", Application: 0x7403, Version: 0x10}

	for i := 0; i < 4; i++ {
		prefix := fmt.Sprintf("B%d", i+1)
		b := p.Block(fmt.Sprintf("Button %d", i+1))
		b.Param(prefix+"function", "Function", enum(prefix+"function",
			product.Option{Value: buttonDisabled, Text: "Disabled"},
			product.Option{Value: buttonToggle, Text: "Switch: toggle"},
			product.Option{Value: buttonOn, Text: "Switch: on"},
			product.Option{Value: buttonOff, Text: "Switch: off"},
			product.Option{Value: buttonDim, Text: "Dimming: short toggle, long dim"}), buttonToggle)

		// Status telegrams update the switch object, so that toggling follows the actuator.
		b.Object(prefix+": Switch", "On/Off", "1.001", c|w|t|u)
		b.Object(prefix+": Dimming", "Relative dimming", "3.007", c|t)
	}

	return p
}()

// Thermostat is a room temperature controller with a continuous (PI) or two-point output.
var Thermostat = func() *product.Product {
	p := &product.Product{Name: "Room thermostat", OrderNumber: "TKGRT1", Application: 0x7404, Version: 0x10}

	b := p.Block("Thermostat")
	b.Param("setpoint", "Setpoint after restart (°C)", number("setpoint", 8, 5, 30), 21)
	b.Param("control", "Control", enum("control",
		product.Option{Value: 0, Text: "Continuous (PI), 0-100 %"}, product.Option{Value: 1, Text: "Two-point, on/off"}), 0)
	b.Param("hysteresis", "Two-point hysteresis (0.1 K)", number("hysteresis", 8, 1, 20), 5)
	b.Param("change", "Send temperature on change of", enum("change",
		product.Option{Value: 0, Text: "Disabled"}, product.Option{Value: 1, Text: "0.1 K"},
		product.Option{Value: 2, Text: "0.2 K"}, product.Option{Value: 5, Text: "0.5 K"}), 2)
	b.Param("cycle", "Send temperature cyclically", enum("cycle",
		product.Option{Value: 0, Text: "Disabled"}, product.Option{Value: 1, Text: "Every minute"},
		product.Option{Value: 5, Text: "Every 5 minutes"}), 0)
	b.Param("room", "Simulated room", enum("room", rooms...), 1)
	b.Object("Actual temperature", "Temperature", "9.001", c|r|t)
	b.Object("Setpoint", "Temperature", "9.001", c|r|w|t)
	b.Object("Heating output", "Continuous control value", "5.001", c|r|t)
	b.Object("Heating on/off", "Two-point control value", "1.001", c|r|t)

	return p
}()

// Heater is a heating actuator: a valve driven by a continuous or a switching control value.
var Heater = func() *product.Product {
	p := &product.Product{Name: "Heating actuator 1-fold", OrderNumber: "TKGHA1", Application: 0x7405, Version: 0x10}

	b := p.Block("Heating")
	b.Param("power", "Heating power", enum("power",
		product.Option{Value: 1, Text: "1000 W"}, product.Option{Value: 2, Text: "2000 W"}, product.Option{Value: 3, Text: "3000 W"}), 2)
	b.Param("room", "Simulated room", enum("room", rooms...), 1)
	b.Object("Control value", "Valve position", "5.001", c|w)
	b.Object("Switching", "On/Off", "1.001", c|w)
	b.Object("Status valve", "Valve position", "5.001", c|r|t)

	return p
}()

// Products are the simulated device types by the names knxvbus uses for them.
var Products = map[string]*product.Product{
	"switch":     Switch,
	"dimmer":     Dimmer,
	"buttons":    Buttons,
	"thermostat": Thermostat,
	"heater":     Heater,
	"bio":        bio.Product,
}
