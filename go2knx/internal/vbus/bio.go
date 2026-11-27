package vbus

import (
	"fmt"
	"strings"
	"time"

	"github.com/shabunin/tiny-knx-go/device"
	"github.com/shabunin/tiny-knx-go/dpt"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio"
	"github.com/shabunin/tiny-knx-go/go2knx/products/bio/tkbio4"
)

// A Contacts is the application of a device with binary inputs, whose contacts knxvbus closes and
// opens.
type Contacts interface {
	App

	// SetContact closes or opens the contact of channel ch, from 1.
	SetContact(ch int, closed bool) error

	// Contact reports whether the contact of channel ch is closed.
	Contact(ch int) bool
}

// bioModule is the binary input/output module of products/bio. It reads its parameters with the
// code generated for the firmware (tkbio4), as a TinyGo device would.
type bioModule struct {
	base

	params tkbio4.Params

	// Guarded by mu.
	contact  [bio.Channels]bool // the contacts as knxvbus sets them
	stable   [bio.Channels]bool // after debouncing
	debounce [bio.Channels]*time.Timer
	relay    [bio.Channels]bool // the outputs, on or off
	stairs   [bio.Channels]*time.Timer
	running  chan struct{} // closed when the configuration changes
}

func newBIO(c config) *bioModule {
	m := &bioModule{base: base{config: c}, params: tkbio4.Params{Segment: c.params}}

	for ch := 1; ch <= bio.Channels; ch++ {
		m.object(tkbio4.ObjOutputSwitch(ch)).OnChange(func(o *device.Object) {
			if m.params.Function(ch) == tkbio4.FunctionOutput {
				m.switchOutput(ch, boolValue(o))
			}
		})
	}

	return m
}

// Configure sets the outputs to their state after bus voltage recovery and starts the heartbeat
// and the cyclic sending of the inputs, after the startup delay.
func (m *bioModule) Configure() {
	p := m.params

	m.mu.Lock()
	if m.running != nil {
		close(m.running)
	}

	running := make(chan struct{})
	m.running = running

	for i := range m.stairs {
		if m.stairs[i] != nil {
			m.stairs[i].Stop()
			m.stairs[i] = nil
		}
	}
	m.mu.Unlock()

	var functions []string

	for ch := 1; ch <= bio.Channels; ch++ {
		switch p.Function(ch) {
		case tkbio4.FunctionInput:
			functions = append(functions, fmt.Sprintf("%d input", ch))

			m.mu.Lock()
			m.stable[ch-1] = m.contact[ch-1]
			m.mu.Unlock()

			if p.Cyclic(ch) == tkbio4.EnabledEnabled {
				o := m.object(tkbio4.ObjInputSwitch(ch))
				m.every(running, time.Duration(p.Cycle(ch))*time.Second, func() { o.SetValue(o.Value()) })
			}

		case tkbio4.FunctionOutput:
			functions = append(functions, fmt.Sprintf("%d output", ch))

			m.mu.Lock()
			on := m.relay[ch-1]
			m.mu.Unlock()

			switch p.Recovery(ch) {
			case tkbio4.RecoveryOff:
				on = false
			case tkbio4.RecoveryOn:
				on = true
			}

			m.switchOutput(ch, on)

		default:
			functions = append(functions, fmt.Sprintf("%d disabled", ch))
		}
	}

	if p.HeartbeatEnabled() == tkbio4.EnabledEnabled {
		o := m.object(tkbio4.ObjHeartbeat)
		m.every(running, time.Duration(p.HeartbeatPeriod())*time.Second, func() { o.Set(dpt.DPT_1017(true)) })
	}

	m.logf("channels %s", strings.Join(functions, ", "))
}

// every calls f each period after the startup delay, until the configuration changes.
func (m *bioModule) every(running chan struct{}, period time.Duration, f func()) {
	delay := time.Duration(m.params.StartupDelay()) * time.Second

	go func() {
		select {
		case <-time.After(delay):
		case <-running:
			return
		case <-m.stop:
			return
		}

		t := time.NewTicker(period)
		defer t.Stop()

		for {
			f()

			select {
			case <-t.C:
			case <-running:
				return
			case <-m.stop:
				return
			}
		}
	}()
}

func (m *bioModule) SetContact(ch int, closed bool) error {
	if ch < 1 || ch > bio.Channels {
		return fmt.Errorf("no channel %d", ch)
	}

	p := m.params

	m.mu.Lock()
	m.contact[ch-1] = closed

	if m.debounce[ch-1] != nil {
		m.debounce[ch-1].Stop()
	}

	m.debounce[ch-1] = time.AfterFunc(time.Duration(p.Debounce(ch))*time.Millisecond, func() { m.debounced(ch) })
	m.mu.Unlock()

	if p.Function(ch) != tkbio4.FunctionInput {
		m.logf("contact %d %s, but channel %d is not an input", ch, openClosed(closed), ch)
	}

	return nil
}

func (m *bioModule) Contact(ch int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.contact[ch-1]
}

// debounced acts on a contact that kept its state for the debounce time.
func (m *bioModule) debounced(ch int) {
	p := m.params

	m.mu.Lock()
	closed := m.contact[ch-1]
	changed := closed != m.stable[ch-1]
	m.stable[ch-1] = closed
	m.mu.Unlock()

	if !changed || p.Function(ch) != tkbio4.FunctionInput {
		return
	}

	if boolValue(m.object(tkbio4.ObjInputLock(ch))) {
		m.logf("input %d %s: locked", ch, openClosed(closed))
		return
	}

	// A normally closed contact is active while it is open.
	active := closed != (p.Contact(ch) == tkbio4.ContactNormallyClosed)

	action := p.Opening(ch)
	if active {
		action = p.Closing(ch)
	}

	sw := m.object(tkbio4.ObjInputSwitch(ch))

	switch action {
	case tkbio4.ActionOn:
		sw.Set(dpt.DPT_1001(true))
	case tkbio4.ActionOff:
		sw.Set(dpt.DPT_1001(false))
	case tkbio4.ActionToggle:
		sw.Set(dpt.DPT_1001(!boolValue(sw)))
	default:
		m.logf("input %d %s: nothing to send", ch, openClosed(closed))
		return
	}

	m.logf("input %d %s: switch %s", ch, openClosed(closed), onOff(boolValue(sw)))
}

// switchOutput switches the relay of channel ch and reports its state; with the staircase
// function, it switches off again after the staircase time.
func (m *bioModule) switchOutput(ch int, on bool) {
	p := m.params

	m.mu.Lock()
	changed := m.relay[ch-1] != on
	m.relay[ch-1] = on

	if m.stairs[ch-1] != nil {
		m.stairs[ch-1].Stop()
		m.stairs[ch-1] = nil
	}

	staircase := ""
	if on && p.Staircase(ch) == tkbio4.EnabledEnabled {
		d := time.Duration(p.StaircaseTime(ch)) * time.Second
		m.stairs[ch-1] = time.AfterFunc(d, func() {
			m.object(tkbio4.ObjOutputSwitch(ch)).Store(dpt.DPT_1001(false))
			m.switchOutput(ch, false)
		})
		staircase = fmt.Sprintf(" for %v", d)
	}
	m.mu.Unlock()

	if changed || staircase != "" {
		relay := map[bool]string{true: "closed", false: "open"}[on != (p.Relay(ch) == tkbio4.ContactNormallyClosed)]
		m.logf("output %d %s%s (relay %s)", ch, onOff(on), staircase, relay)
	}

	m.object(tkbio4.ObjOutputStatus(ch)).Set(dpt.DPT_1001(on))
}

func (m *bioModule) Status() string {
	p := m.params

	m.mu.Lock()
	defer m.mu.Unlock()

	var parts []string

	for ch := 1; ch <= bio.Channels; ch++ {
		switch p.Function(ch) {
		case tkbio4.FunctionInput:
			parts = append(parts, fmt.Sprintf("%d input %s", ch, openClosed(m.contact[ch-1])))
		case tkbio4.FunctionOutput:
			parts = append(parts, fmt.Sprintf("%d output %s", ch, onOff(m.relay[ch-1])))
		default:
			parts = append(parts, fmt.Sprintf("%d disabled", ch))
		}
	}

	return strings.Join(parts, ", ")
}

func (m *bioModule) Stop() {
	m.mu.Lock()
	for i := range m.stairs {
		if m.stairs[i] != nil {
			m.stairs[i].Stop()
		}

		if m.debounce[i] != nil {
			m.debounce[i].Stop()
		}
	}
	m.mu.Unlock()

	m.base.Stop()
}

func openClosed(closed bool) string {
	if closed {
		return "closed"
	}

	return "open"
}
