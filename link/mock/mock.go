// Package mock provides an in-memory KNX bus for tests.
package mock

import (
	"sync"

	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/link"
)

// A Bus connects Links like a twisted pair line: a frame sent by one link is received by all
// others.
type Bus struct {
	mu    sync.Mutex
	links []*Link

	// Drop, if set, is called for every frame and may discard it. Dropped frames are still
	// confirmed to the sender, like a frame that was lost after the bus acknowledged it.
	Drop func(from cemi.IndividualAddr, frame *cemi.LData) bool

	// ConfirmAll confirms frames to absent devices too, like KNXnet/IP routing, which has no
	// acknowledgements.
	ConfirmAll bool
}

// NewBus creates an empty bus.
func NewBus() *Bus {
	return &Bus{}
}

// A Link is a device attached to a Bus.
type Link struct {
	bus     *Bus
	addr    cemi.IndividualAddr
	inbound chan *cemi.LDataInd
	once    sync.Once
	closed  bool
	dropped int
	uplink  bool
	forward func(*cemi.LDataReq) error
}

var (
	_ link.Link          = (*Link)(nil)
	_ link.Addresser     = (*Link)(nil)
	_ link.AddressSetter = (*Link)(nil)
)

// Attach adds a device with the given individual address to the bus.
func (bus *Bus) Attach(addr cemi.IndividualAddr) *Link {
	l := &Link{bus: bus, addr: addr, inbound: make(chan *cemi.LDataInd, 64)}

	bus.mu.Lock()
	bus.links = append(bus.links, l)
	bus.mu.Unlock()

	return l
}

// AttachUplink adds a link to another medium, such as a gateway to a real twisted pair line. Frames
// to individual addresses that no other link has are confirmed and go to the uplink only; frames
// between links of the bus do not reach it.
func (bus *Bus) AttachUplink() *Link {
	l := bus.Attach(0)
	l.uplink = true

	return l
}

// AttachForwarder adds an uplink like AttachUplink, whose frames do not go to its Inbound but to
// forward, which Send calls in the sender's goroutine after the links of the bus got the frame.
// Send then returns what forward returned, so that the sender learns whether the other medium
// confirmed the frame, as through a real interface; with several forwarders, a frame is confirmed if
// one of them confirmed it. forward may be called from several goroutines at once.
func (bus *Bus) AttachForwarder(forward func(*cemi.LDataReq) error) *Link {
	l := bus.AttachUplink()
	l.forward = forward

	return l
}

// Address returns the individual address of the link.
func (l *Link) Address() cemi.IndividualAddr {
	l.bus.mu.Lock()
	defer l.bus.mu.Unlock()

	return l.addr
}

// SetAddress changes the individual address of the link.
func (l *Link) SetAddress(addr cemi.IndividualAddr) error {
	l.bus.mu.Lock()
	l.addr = addr
	l.bus.mu.Unlock()

	return nil
}

// Send delivers the frame to all other links. Frames to an individual address are confirmed only
// if a link with that address is attached, or with ConfirmAll. A source address of 0.0.0 is
// replaced by the link's address, as a real interface does.
func (l *Link) Send(req *cemi.LDataReq) error {
	bus := l.bus

	bus.mu.Lock()

	frame, forwards, err := l.send(req)

	bus.mu.Unlock()

	// The other medium confirms the frame, outside the lock: its answers come back through Send.
	for _, forward := range forwards {
		if err = forward(&cemi.LDataReq{LData: frame}); err == nil {
			return nil
		}
	}

	return err
}

// send delivers the frame to the links of the bus, with the bus locked. It returns the frame as
// sent and the forwarders that it is for.
func (l *Link) send(req *cemi.LDataReq) (cemi.LData, []func(*cemi.LDataReq) error, error) {
	bus := l.bus

	if l.closed {
		return cemi.LData{}, nil, link.ErrClosed
	}

	frame := req.LData
	if frame.Source == 0 {
		frame.Source = l.addr
	}

	reachable := frame.Control2.IsGroupAddr() || bus.ConfirmAll
	local := false // the destination is a link of the bus

	for _, other := range bus.links {
		if other == l || other.closed || frame.Control2.IsGroupAddr() {
			continue
		}

		if other.addr == cemi.IndividualAddr(frame.Destination) && !other.uplink {
			reachable, local = true, true
		}

		if other.uplink {
			reachable = true
		}
	}

	// Frames from the uplink were on the other medium already: everyone sees them, like on a twisted
	// pair line.
	if !reachable && !l.uplink {
		return frame, nil, link.ErrNotConfirmed
	}

	if bus.Drop != nil && bus.Drop(l.addr, &frame) {
		return frame, nil, nil
	}

	// Every receiver gets its own copy, decoded from the wire format.
	wire := make([]byte, cemi.Size(&cemi.LDataInd{LData: frame}))
	cemi.Pack(wire, &cemi.LDataInd{LData: frame})

	var forwards []func(*cemi.LDataReq) error

	for _, other := range bus.links {
		if other == l || other.closed || (other.uplink && local) {
			continue
		}

		if other.forward != nil {
			forwards = append(forwards, other.forward)
			continue
		}

		var msg cemi.Message
		if _, err := cemi.Unpack(wire, &msg); err != nil {
			return frame, nil, err
		}

		select {
		case other.inbound <- msg.(*cemi.LDataInd):
		default:
			other.dropped++
		}
	}

	if !reachable {
		return frame, nil, link.ErrNotConfirmed
	}

	return frame, forwards, nil
}

// Dropped returns the number of frames this link missed because its inbound queue was full.
func (l *Link) Dropped() int {
	l.bus.mu.Lock()
	defer l.bus.mu.Unlock()

	return l.dropped
}

// Inbound returns the frames received from the bus.
func (l *Link) Inbound() <-chan *cemi.LDataInd {
	return l.inbound
}

// Close detaches the link from the bus.
func (l *Link) Close() error {
	l.once.Do(func() {
		bus := l.bus
		bus.mu.Lock()
		l.closed = true
		close(l.inbound)

		for i, other := range bus.links {
			if other == l {
				bus.links = append(bus.links[:i], bus.links[i+1:]...)
				break
			}
		}

		bus.mu.Unlock()
	})

	return nil
}
