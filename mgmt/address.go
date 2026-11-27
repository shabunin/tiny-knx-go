package mgmt

import (
	"errors"
	"fmt"
	"time"

	"github.com/shabunin/tiny-knx-go/apdu"
	"github.com/shabunin/tiny-knx-go/cemi"
	"github.com/shabunin/tiny-knx-go/link"
	"github.com/shabunin/tiny-knx-go/transport"
)

// ErrAddressInUse is returned by AssignAddress if another device answers at the address.
var ErrAddressInUse = errors.New("mgmt: the address is in use by another device")

// AssignConfig configures AssignAddress.
type AssignConfig struct {
	// Serial, if set, assigns the address to the device with this serial number, without
	// programming mode. Otherwise exactly one device must be in programming mode.
	Serial *apdu.SerialNumber

	// Wait is how long to collect the answers to a broadcast; 0 means 2 seconds.
	Wait time.Duration
}

// AssignAddress gives the device in programming mode (or with config.Serial) the individual
// address addr, like ETS: it finds the device, checks that no other device has addr, writes the
// address and reads it back. Nothing else may read l's inbound frames meanwhile. A device that
// already has addr is left as it is.
func AssignAddress(l link.Link, addr cemi.IndividualAddr, config AssignConfig) error {
	wait := config.Wait
	if wait <= 0 {
		wait = 2 * time.Second
	}

	var read apdu.APDU = apdu.IndividualAddressRead{}
	if config.Serial != nil {
		read = apdu.IndividualAddressSerialNumberRead{SerialNumber: *config.Serial}
	}

	found, err := askAll(l, read, wait, config.Serial)
	if err != nil {
		return err
	}

	switch {
	case len(found) == 0 && config.Serial != nil:
		return fmt.Errorf("mgmt: no device with serial number %x", config.Serial[:])
	case len(found) == 0:
		return errors.New("mgmt: no device in programming mode")
	case len(found) > 1:
		return fmt.Errorf("mgmt: %d devices answer: %v", len(found), found)
	case found[0] == addr:
		return nil
	}

	if used, err := answers(l, addr); err != nil {
		return err
	} else if used {
		return fmt.Errorf("%w: %v", ErrAddressInUse, addr)
	}

	var write apdu.APDU = apdu.IndividualAddressWrite{Address: addr}
	if config.Serial != nil {
		write = apdu.IndividualAddressSerialNumberWrite{SerialNumber: *config.Serial, Address: addr}
	}

	if err := broadcast(l, write); err != nil {
		return err
	}

	found, err = askAll(l, read, wait, config.Serial)
	if err != nil {
		return err
	}

	if len(found) != 1 || found[0] != addr {
		return fmt.Errorf("mgmt: after writing the address, the device answers from %v", found)
	}

	return nil
}

// answers reports whether a device accepts a connection at addr and returns its descriptor.
func answers(l link.Link, addr cemi.IndividualAddr) (bool, error) {
	c := transport.NewClient(l, transport.DefaultConfig)
	defer c.Close()

	c.ResponseTimeout = time.Second

	if err := c.Connect(addr); err != nil {
		return false, nil
	}
	defer c.Disconnect()

	_, err := c.DeviceDescriptor()

	return err == nil, nil
}

// askAll broadcasts a read and collects the addresses of the devices that answer within wait.
func askAll(l link.Link, read apdu.APDU, wait time.Duration, serial *apdu.SerialNumber) ([]cemi.IndividualAddr, error) {
	if err := broadcast(l, read); err != nil {
		return nil, err
	}

	var found []cemi.IndividualAddr

	seen := make(map[cemi.IndividualAddr]bool)
	timeout := time.After(wait)

	for {
		select {
		case ind, open := <-l.Inbound():
			if !open {
				return nil, link.ErrClosed
			}

			app, ok := ind.Data.(*cemi.AppData)
			if !ok || seen[ind.Source] {
				continue
			}

			switch a, _ := apdu.Decode(app); a := a.(type) {
			case apdu.IndividualAddressResponse:
				if serial != nil {
					continue
				}
			case apdu.IndividualAddressSerialNumberResponse:
				if serial == nil || a.SerialNumber != *serial {
					continue
				}
			default:
				continue
			}

			seen[ind.Source] = true
			found = append(found, ind.Source)

		case <-timeout:
			return found, nil
		}
	}
}

func broadcast(l link.Link, a apdu.APDU) error {
	return l.Send(&cemi.LDataReq{LData: cemi.LData{
		Control1: cemi.Control1Request(cemi.PrioSystem),
		Control2: cemi.Control2GroupAddr | cemi.Control2Hops(6),
		Data:     apdu.Encode(a),
	}})
}

// pidProgMode is PID_PROGMODE of the device object.
const pidProgMode = 54

// SetProgrammingMode switches the programming mode of the device at addr on or off over the bus,
// through PID_PROGMODE of its device object (mask versions 07B0, 091A and later).
func SetProgrammingMode(l link.Link, addr cemi.IndividualAddr, on bool) error {
	c := transport.NewClient(l, transport.DefaultConfig)
	defer c.Close()

	if err := c.Connect(addr); err != nil {
		return err
	}
	defer c.Disconnect()

	var v byte
	if on {
		v = 1
	}

	got, err := c.WriteProperty(0, pidProgMode, 1, 1, []byte{v})
	if err != nil {
		return fmt.Errorf("mgmt: writing the programming mode of %v: %w", addr, err)
	}

	if len(got) != 1 || got[0]&1 != v {
		return fmt.Errorf("mgmt: %v answers programming mode % x", addr, got)
	}

	return nil
}
