# tiny-knx-go

```
  ()-()
   \"/_
    '  )
```

KNX protocol stack for Go and [TinyGo](https://tinygo.org): cEMI frames, datapoints, transport,
KNXnet/IP and Secure, links to the bus and KNX devices, with no dependencies, on a server or on a
microcontroller.

Derived from [vapourismo/knx-go](https://github.com/vapourismo/knx-go) (MIT). The design and
roadmap are in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Packages

✓ marks the packages whose tests also run under TinyGo on an emulated microcontroller
(`make check`).

**Protocol core**

| Package | Description | TinyGo |
| :--- | :--- | :---: |
| `cemi` | cEMI frames: L_Data, L_Raw, L_Busmon, property services, addresses, control fields, TPDU/APCI | ✓ |
| `apdu` | Application layer services: group values, properties, memory, device descriptor… | ✓ |
| `transport` | Transport connections: a state machine without I/O, and a client for tools | ✓ |
| `dpt` | Datapoint types (DPT 1, 3, 5–14, 16–18, 20, 28, 232, 242, 251) | ✓ |
| `knxnet` | KNXnet/IP packets, the tunnelling client and server state machines without I/O, KNX IP Secure sessions, ObjectServer connections of an IP BAOS | ✓ |
| `secure` | KNX Data Secure (A_SecureService, AES-128 CCM, sync requests) and the cryptography of KNX IP Secure | ✓ |

**Devices and ETS**

| Package | Description | TinyGo |
| :--- | :--- | :---: |
| `device` | A KNX device: group objects with flags, programming mode, individual address programming, interface objects and properties, memory services | ✓ |
| `device/ets` | Makes a device programmable by ETS as a System B device (07B0): table objects, load state machine, memory, parameters, persistence | ✓ |
| `mgmt` | Management services for tools: line scan, reading all properties of a device, assigning individual addresses (programming mode or serial number), programming mode over the bus | ✓ |

**Links to the bus**

| Package | Description | TinyGo |
| :--- | :--- | :---: |
| `link` | Interface between the protocol stack and a bus connection | ✓ |
| `link/mock` | In-memory bus for tests | ✓ |
| `link/ft12` | BAOS modules (kBerry) and older EMI2 interfaces over FT1.2 serial, in data link layer mode; the protocol is detected, module restarts are survived | ✓ |
| `link/tpuart` | TP-UART2 and NCN5120/5121/5130 transceivers | ✓ |
| `link/usb` | KNX USB interfaces (cEMI or EMI2 in HID reports); on Linux through usbfs, without hidraw or libusb | |
| `link/knxip` | KNXnet/IP tunnelling client and server, routing and discovery over UDP and TCP, the ObjectServer over KNXnet/IP as client and server (uses `net`) | |
| `baos` | BAOS mode: the ObjectServer protocol (versions 1 and 2) of Weinzierl modules, whose datapoints ETS configures | ✓ |
| `serial` | Opens serial ports on Linux with the standard library only | |

**Internal**

| Package | Description |
| :--- | :--- |
| `internal/util` | Helpers |

**Examples**

| Path | Description |
| :--- | :--- |
| `examples/pico-kberry` | Switch actuator: Pico + kBerry, LED on 1/1/1, status on 1/1/2, programming button |
| `examples/cardputer` | Pocket KNX tool on the M5Stack Cardputer (ESP32-S3): a tunnel over Wi-Fi, the bus on its screen, group reads and writes from its keyboard. A module of its own, for the TinyGo drivers |
| `examples/smoke` | Encodes a frame and a value; `make check` builds it for the Pico, ESP32 and ESP32-C3 and runs it on an emulated Cortex-M |

The core packages use no `reflect`, no `net` and no third-party modules. Only `link/knxip`,
`link/usb` and `serial` use the operating system.

## go2knx

Commissioning and device management on a host live in [go2knx/](go2knx/README.md), a module of
its own built on these packages: ETS projects and product databases, downloads without ETS
(`knxprog`), editing projects (`knxedit`), and the tools `knxmon`, `knxgw`, `baosctl` and
`knxvbus`.

## Differences from knx-go

- `dpt.Produce` uses constructor functions instead of `reflect`.
- The ISO 8859-1 string helpers (and with them `golang.org/x/text`) are gone; nothing in `cemi` or
  `dpt` used them.
- Fixed: a TPDU shorter than its length byte was accepted and zero-padded, while a frame with
  bytes after the TPDU was rejected.
- Fixed: `ControlField2.Hops()` read the wrong bits.
- Fixed: `LRawInd.MessageCode()` returned the L_Raw.con code.
- Added: cEMI management messages (M_PropRead, M_PropWrite, M_PropInfo, M_Reset).

`secure` is checked against the examples of AN158 and AN159 and against telegrams of an ETS project
that xknx and calimero test with.

## Trying it on a microcontroller

On a Pico wired to the kBerry (GP0 → kBerry RX, GP1 ← kBerry TX, 3V3, GND; optional programming
button GP15 → GND and LED on GP14):

```sh
tinygo flash -target=pico ./examples/pico-kberry
```

On an M5Stack Cardputer, the tunnel client works over Wi-Fi (TinyGo 0.44 or later). It shows the
telegrams of the line and takes `w 1/1/1 on`, `w 1/1/3 40%`, `w 1/3/2 21.5` and `r 1/3/1`:

```sh
cd examples/cardputer
tinygo flash -target=m5stamp-s3a -port /dev/ttyACM0 \
  -ldflags "-X main.ssid=SSID -X main.password=PASSWORD -X main.gateway=192.168.1.10" .
```

With `-X main.knxPassword=...` (and optionally `main.knxUser=2`, `main.knxAuth=CODE`) it opens a
KNX IP Secure tunnel, e.g. to `knxvbus -password ...`.

The settings are saved in flash, with the keys derived from the KNX passwords instead of the
passwords (PBKDF2 takes about 6 s per key there), so they are computed once. A build without
`-ldflags` asks for them; they can be changed on the keyboard at any time: `ssid NAME`,
`wifipass PW`, `gw HOST[:PORT]`, `user N`, `knxpass PW|-`, `auth CODE|-`, `show`, `save`, `reboot`.
Every command can also be typed on its USB serial console (115200 baud).

## Making a device programmable by ETS

```go
d, _ := device.New(device.Identity{SerialNumber: serial, OrderNumber: "IA4313"}, device.Config{
	Objects: []device.ObjectConfig{{Name: "current", DPT: "9.001"}, {Name: "max", DPT: "9.001"},
		{Name: "min", DPT: "9.001"}, {Name: "reset", DPT: "1.017"}}, // ComObject numbers 1–4
})
e, _ := ets.Attach(d, storage) // package device/ets; storage keeps the download, e.g. in flash or a file
e.OnConfigured(func() { delay := e.Param(0); _ = delay })
d.Run(l)
```

ETS writes the group addresses, flags and parameters; the firmware defines the group objects in
the order of the product database. The serial number must start with the manufacturer ID of the
product.

## Writing a device

```go
d, _ := device.New(device.Identity{SerialNumber: serial, OrderNumber: "MY-SWITCH"}, device.Config{
	Objects: []device.ObjectConfig{
		{Name: "switch", DPT: "1.001", Flags: device.FlagCommunicate | device.FlagWrite,
			Addresses: []cemi.GroupAddr{cemi.NewGroupAddr3(1, 1, 1)}},
		{Name: "status", DPT: "1.001", Flags: device.FlagCommunicate | device.FlagRead | device.FlagTransmit,
			Addresses: []cemi.GroupAddr{cemi.NewGroupAddr3(1, 1, 2)}},
	},
})

d.Object("switch").OnChange(func(o *device.Object) {
	var on dpt.DPT_1001
	o.Get(&on)
	relay.Set(bool(on))
	d.Object("status").Set(on) // sent to 1/1/2
})

d.Run(l) // l from e.g. ft12.Open(uart, ft12.DefaultConfig)
```

`device.Config` is plain data with JSON tags (`"address": "1.1.50"`, `"flags": "CWT"`,
`"addresses": ["1/1/1"]`). Save `d.Config()` in `OnAddressChange` to keep an address assigned by ETS.

## Development

```sh
make test          # go vet + go test on the host, of the stack and of go2knx
make tinygo-test   # unit tests on emulated Cortex-M and RISC-V (tinygo, qemu-system-arm/-riscv32)
make tinygo-build  # firmware for pico, esp32-coreboard-v2 and xiao-esp32c3
make check         # all of the above
```
