# go2knx

```
  ()-()
   \"/_
    '  )
```

Commissioning and device management for KNX on a host, built on the
[tiny-knx-go](../README.md) stack: ETS projects and product databases, downloads and verification
without ETS, editing and configuring projects, and the bus tools. A module of its own
(`github.com/shabunin/tiny-knx-go/go2knx`); commands below run in this folder.

## Packages

| Package | Description |
| :--- | :--- |
| `ets/knxproj` | Reads ETS projects (.knxproj): devices, group addresses, parameters; computes what ETS downloads into System B devices (tables, parameter segments, the merged load procedure of knx_master.xml) and BIM M112 devices (absolute segments with tables and parameters, the application's load procedure), with the Dynamic section and unions; edits projects without ETS (Editor: imports product databases, adds devices, sets parameters, group addresses and links, writes unchanged files back byte for byte) |
| `ets/product` | Describes the ETS product of a device in Go, as kScript does in Python: parameter pages, channels, parameter types, group objects and what depends on which parameter (`When`), with the memory layout and object numbers following from the description; writes the product database (the manufacturer folder of a .knxprod) and gives the firmware its group objects and parameters |
| `ets/product/script` | Describes products in Starlark, as kScript does in Python, with the builder of `ets/product`; or writes the XML of a product database element by element, which the decompiler does |
| `ets/product/raw` | The XML of product databases as a tree of elements of any schema: parses, writes the same bytes back, compares two trees |
| `ets/product/decompile` | Turns a product database (.knxprod) into a Starlark script that compiles back to the same files, byte for byte: parameters and objects by name in the dynamic part, with their texts in comments, repeated channels and blocks as functions of their index |
| `products/bio` | A binary input/output module with four channels, each an input or an output, described in `bio.star`; `tkbio4` is its firmware side, generated from the description |
| `load` | Runs load procedures (downloads, with the memory-mapped load state machines of BIM M112 and extended memory services) and compares a device with a download (Verify) |

**Commands** (Linux)

| Command | Description |
| :--- | :--- |
| `cmd/knxmon` | Bus tool over kBerry, TP-UART, KNXnet/IP tunnel or routing: monitor, group reads/writes, line scan, device properties and memory, programming mode on/off over the bus, KNXnet/IP search; `-baos` talks to an ObjectServer on a serial port, `tcp://`, `udp://` (KNXnet/IP) or `unix:` |
| `cmd/knxgw` | Gateway between media, like ffmpeg: inputs kBerry/EMI2, TP-UART, tunnel, routing; outputs KNXnet/IP interface, routing, monitor. BAOS mode serves the ObjectServer like an IP BAOS over TCP, KNXnet/IP (found by search) or a unix socket, and the datapoints as JSON like dobaos; `baos_auto` switches a module between both modes |
| `cmd/baosctl` | REPL for the JSON datapoints of knxgw, a port of dobaos.tool, with history, line editing and completion |
| `cmd/knxprog` | Programs devices from an ETS project without ETS: assigns individual addresses (`-part ia` only that) and downloads applications, parameters and group addresses (full or partial) of System B devices and, experimentally, BIM M112 devices (0701), over any medium of knxgw; `-verify` compares a device with the project without writing |
| `cmd/knxedit` | Edits ETS projects without ETS: imports a product database (.knxprod) as ETS converts it, adds a device by order number, with its serial number, sets parameters as the Parameters window (dynamic section, Assigns), adds group ranges and group addresses, links group objects; `-describe` prints a device's parameters and objects; `knxproj-sign.ps1` signs the result on Windows with the installed ETS's signing library |
| `cmd/knxprod` | Writes the product database of products described in Starlark (`.star`) or Go, and their firmware side as Go code (`-go`); `knxprod-sign.ps1` signs it on Windows with the installed ETS's signing library and packs the .knxprod that ETS imports; `-decompile` turns a .knxprod into a Starlark script |
| `cmd/knxvbus` | Virtual KNX line with devices, served as a KNXnet/IP interface that ETS finds and tunnels to; simulated switch, dimmer, push buttons, thermostat and heating |

**Internal**, shared by the commands

| Package | Description |
| :--- | :--- |
| `internal/gateway` | The media of knxgw and knxvbus: specs, opening lines, bridging, the BAOS hub, the ObjectServer over TCP, unix sockets and KNXnet/IP, switching a module between modes |
| `internal/sdk` | The JSON API of the datapoints: server, client, values by DPT, names |
| `internal/vbus` | The simulated installation of knxvbus |
| `internal/pretty`, `internal/logo` | Printing telegrams for monitors; the logo of the commands |

## Trying it with a kBerry

On a Raspberry Pi with the kBerry on the GPIO header (serial console disabled, UART enabled):

```sh
GOOS=linux GOARCH=arm64 go build ./cmd/knxmon   # GOARCH=arm GOARM=6 for 32-bit Raspberry Pi OS
./knxmon -port /dev/serial0                     # watch the bus
./knxmon -port /dev/serial0 -write 1/1/1=1      # switch something on
./knxmon -port /dev/serial0 -info 1.1.3         # connect to a device, read mask, serial, order no.
./knxmon -port /dev/serial0 -address 1.1.250    # change the kBerry's own individual address
./knxmon -tunnel 192.168.1.10                   # through a KNXnet/IP interface or router
./knxmon -router -iface eth0 -address 1.1.254   # KNXnet/IP routing (multicast 224.0.23.12)
./knxmon -port /dev/ttyUSB0 -tpuart             # TP-UART / NCN5120 (-chip tpuart2 for Siemens)
./knxmon -port /dev/ttyKNX -tpuart -baud 38400 -parity none  # NCN5120 strapped for 38400 8N1 (Wiren Board)
./knxmon -usb auto                              # KNX USB interface (root, or a udev rule for its usbfs node)
./knxmon -search                                # find KNXnet/IP interfaces and routers
./knxmon -port /dev/serial0 -scan 1.1           # list the devices of line 1.1
./knxmon -port /dev/serial0 -props 1.1.3        # dump all interface objects and properties
./knxmon -port /dev/serial0 -progmode           # list the devices whose programming button is on
./knxmon -port /dev/serial0 -key ffffffff -memory 1.1.3:4000:40   # dump memory (authorized)
./knxmon -port /dev/ttyUSB0                     # an older EMI2 interface (RS-232 BAOS, BCU2)
./knxmon -port /dev/serial0 -baos               # BAOS mode: the module's datapoints and values
./knxmon -port /dev/serial0 -baos -set 2=01 -get 1   # set and send DP 2, read DP 1 from the bus
```

A BAOS module has two modes. In data link layer mode it passes telegrams, which is what `knxmon`,
`knxvbus -serial` and devices on a kBerry use; the module's own KNX stack then stays silent on the
bus. In BAOS mode the module is a device of its own: ETS loads its application, which links its
datapoints to group addresses, and a client reads and writes datapoints through the ObjectServer
protocol (package `baos`, `knxmon -baos`). Links switch the module to data link layer mode and back
to the mode it was in when they close (knxmon does so on Ctrl-C): kBerry modules through the cEMI
communication mode (0x00 link layer, 0xF0 BAOS), EMI2 modules (BAOS 820) with PEI_Switch.


## A gateway between media

`knxgw` connects inputs, which reach a real line, to outputs, which serve it, like ffmpeg does with
streams. In link mode the inputs pass telegrams, are bridged to each other and serve as one line:

```sh
knxgw -i ft12:/dev/ttyAMA0 -o knxip:wlan0                   # kBerry as a KNXnet/IP interface
knxgw -i ft12:/dev/ttyUSB0?device -o knxip:eth0 -o monitor  # an EMI2 module, hosted as a device
knxgw -i 'tpuart:/dev/ttyUSB0?address=1.1.250' -o knxip:eth0 -o routing:eth0
knxgw -i usb: -o knxip:eth0                                 # a KNX USB interface
knxgw -i tunnel:192.168.1.112 -o 'knxip:wlan0?port=3672&name=via the Pi'
knxgw -i routing:eth0 -o 'knxip:eth0?tunnels=1.1.250,1.1.251'  # tunnelling for a KNX IP router
```

In BAOS mode the input is the ObjectServer of a BAOS module, and `-o baos` serves it over TCP port
12004 like an IP BAOS, to any number of clients; all of them get the value indications:

```sh
knxgw -i baos:/dev/ttyAMA0 -o baos:wlan0 -o monitor   # on the Pi
knxgw -i baos:tcp://192.168.2.29 -o monitor           # anywhere else
```

`-o baos:/PATH` serves the same frames on a unix socket, for programs on the same host. `-o knxip`
serves the ObjectServer over KNXnet/IP (UDP, connection type 0xF0), where clients find it by search
as they find an IP BAOS; `baos:udp://HOST` and `knxmon -port udp://HOST -baos` connect to it, or to
an IP BAOS:

```sh
knxgw -i baos:/dev/ttyAMA0 -o knxip:wlan0 -o baos:wlan0
knxmon -search -iface eth0              # ... "tiny-knx-go gateway"  core v2, device management v1, ObjectServer 2.0
knxmon -port udp://192.168.2.29 -baos
```

`baos_auto` makes a module both, like an IP BAOS: it stays in ObjectServer mode until ETS opens a
tunnel of a knxip output, switches to data link layer mode for the tunnel, and goes back to
ObjectServer mode 5 seconds (`?idle=`) after the last tunnel closed. The knxip output serves the
ObjectServer as well. While ETS has the line, the
ObjectServer clients are disconnected and new ones turned away; `p` switches the programming mode
in either mode (server item 15 in ObjectServer mode).

```sh
knxgw -i baos_auto:/dev/ttyAMA0 -o knxip:wlan0 -o baos:wlan0 -o baos:/run/knxgw.sock
```

### Datapoints as JSON, like dobaos

`-o json:/PATH` serves the datapoints on a unix socket with the JSON API of
[dobaos](https://github.com/cougalix/dobaos), without Redis: one JSON object per line each way,
and the response repeats the `id` of the request. Values are converted by their DPT, in the formats
of dobaos (DPT 1 `true`, DPT 9 `21.5`, DPT 10 `{"day":1,"hour":12,"minutes":30,"seconds":0}`, ...),
with the data in base64 as `raw`. `?names=FILE` keeps names of datapoints (`{"room_temperature": 8}`),
which requests take instead of IDs; the methods `set name`, `get name` and `remove name` change it.

```text
-> {"id": 1, "method": "get value", "payload": [1, "room_temperature"]}
<- {"id": 1, "method": "success", "payload": [{"id": 1, "value": true, "raw": "AQ=="}, {"id": 8, "value": 21.5, "raw": "DDM="}]}
<- {"method": "datapoint value", "payload": [{"id": 8, "value": 21.6, "raw": "DDg="}]}
```

| method | payload | |
| :--- | :--- | :--- |
| `get description` | `null`/`"*"`, ID, name or array | type (the main DPT, e.g. `9`; `0` if unknown), size in bits, priority (`0` system … `3` low), flags, name |
| `get value` | the same | values read from the module |
| `get stored` | the same | values as last known, without asking the module |
| `set value` | `{"id", "value"}` or `{"id", "raw"}`, or an array | set and send to the bus |
| `put value` | the same | set without sending |
| `read value` | IDs | send GroupValueRead; the responses come as broadcasts |
| `get programming mode`, `set programming mode` | `true`/`false` | |
| `get name`, `set name`, `remove name` | ID or name; `{"id", "name"}`; IDs or names | |
| `get server items`, `version`, `reset` | | `reset` reloads the datapoints |
| `binary request` | an ObjectServer request in base64 | the response in base64 |

Errors are dobaos's codes, e.g. `{"id": 2, "method": "error", "payload": "ERR_DATAPOINT_NOT_FOUND"}`;
in `baos_auto` mode, while a tunnel is open, `ERR_NO_OBJECT_SERVER`. Every client gets the
broadcasts `datapoint value` (from the bus, and after `set value`/`put value`) and `server item`.

`baosctl` is a REPL for it, a Go port of dobaos.tool with its commands and output: `watch 1: red`
colors a datapoint's values (or hides them), `name 8: temperature` names one (kept in the names
file). It has history (up, down, kept in `~/.config/baosctl/history`), line editing and completion
of commands (tab). With arguments it runs one command, e.g. `baosctl get 1 2`.

```text
$ baosctl -s /run/knxgw.json
baos> description *
#8 <temperature>, dpt9, 16 bits, prio: low, flags: [C-WT-]
baos> set [temperature: 22.5, 1: true]
01:01:30.706,    id: 8 <temperature>, value: 22.5, raw: [12,101] [0x0c65]
baos> set 9: {day: 1, hour: 12, minutes: 30, seconds: 0}
baos> raw 6: 0x1234
baos> get *
baos> progmode true
```

ETS reaches a kBerry itself through the tunnel of its address: the module answers frames to its
own address from the serial side, in data link layer mode too. So ETS can assign its address and
download its BAOS application through the gateway on that very module; `p` on standard input
switches its programming mode (PID_PROG_MODE of its device object). An EMI2 module (BAOS 820) does
not answer that way, and `?device` hosts a device with its mask and serial number for it instead.

`knxgw -h` lists all media and their options. Inputs must reach different lines, or frames loop;
routing ignores the echo of its own multicast, so it can be both an input and an output.

## A virtual bus for ETS

`knxvbus` runs devices on an in-memory line and serves it as a KNXnet/IP interface on the LAN.
ETS (or `knxmon -tunnel`, Calimero, xknx) finds it by search and connects by tunnelling; each
tunnel is a participant of the line with its own address (1.1.250–253 by default).

```sh
go run ./cmd/knxvbus -iface eth0 -devices 1.1.1 -ets 15.15.255 -monitor
```

Type `p 2` and Enter to press the programming button of device 2, `l` to list the devices.

With `-serial`, the virtual line is connected to a real one through a kBerry or an EMI2 interface,
which makes `knxvbus` a KNXnet/IP gateway to the real bus. The module only acknowledges frames to
its own address, so the tunnel gets that address:

```sh
knxvbus -iface eth0 -serial /dev/ttyAMA0 -devices '' -monitor   # on a Raspberry Pi with a kBerry
knxmon -tunnel 192.168.1.112 -props 1.1.4                       # a real device, from another machine
```

With `-tunnel`, the line is connected through a tunnel to another interface instead, for example to
reach that Raspberry Pi from a network that only this machine can reach. Several `knxvbus` can run
on one machine with different `-port`s; ETS finds them all.

```sh
knxvbus -iface wlan0 -port 3672 -tunnel 192.168.1.112 -devices '' -name "real bus via the Pi"
```

`-module-device` hosts the module itself as device 1 with its mask version and serial number, so
that ETS can assign it an address through another interface on the line: `p 1` switches its
programming mode, and the new address is written to the module. EMI2 modules that refuse the
memory write get their address over the bus instead, by serial number:

```sh
knxmon -tunnel 192.168.1.112 -serial-address 00c501004122:1.4.2
```

`-trace` prints every KNXnet/IP packet. `-iface` must be the interface on the network of the ETS
computer: the server answers connections only on its address there.

Devices given with `-ets` are the "Temperatursensor TP" of the thelsing stack's
`examples/knx-demo/knx-demo-tp.xml`: import it into ETS, program the individual address and
download the application. Their configuration is saved in `knxvbus-data/`.

Current ETS versions refuse to import the `.knxprod` that comes with the thelsing stack ("No valid
license found to test the unregistered product(s)"). Mark the product and its application as
registered in the XML, as the OpenKNX templates do, and convert it with
[OpenKNXproducer](https://github.com/OpenKNX/OpenKNXproducer) on the ETS computer, which signs it
with the DLLs of the installed ETS:

```xml
<Product Id="M-00FA_H-0124-0_P-IA4313" ...>
  <RegistrationInfo RegistrationStatus="Registered" />
</Product>
...
<Hardware2Program Id="M-00FA_H-0124-0_HP-ABCE-79-0000" MediumTypes="MT-0">
  <ApplicationProgramRef RefId="M-00FA_A-ABCE-79-0000" />
  <RegistrationInfo RegistrationStatus="Registered" RegistrationNumber="0001/0121" />
</Hardware2Program>
```

```
OpenKNXproducer-x64.exe knxprod -o knx-demo-tp.knxprod knx-demo-tp.xml
```

### Product databases

A product is a Starlark script (Python-like, `ets/product/script`) or Go code (`ets/product`),
the same builder either way: loops make the channels, `when` what a parameter puts in use, and
the parameters are laid out (bit fields packed) and the group objects numbered in the order of
the description, so that the firmware, which reads its parameters by name, cannot disagree with
ETS. A mistake shows where it is, with the traceback of the script. From
`products/bio/bio.star`, whose channels are made from one template:

```python
p = product(name = "Binary input/output 4-fold", order_number = "TKBIO4", application = 0x7406, version = 0x10)
function = enum("Function", 2, [(DISABLED, "Disabled"), (INPUT, "Input"), (OUTPUT, "Output")])

def channel(ch, b):
    f = b.param("Function", "Function", function, DISABLED)   # Ch1Function, Ch2Function, ...

    def as_input(b):
        b.param("Contact", "Contact", contact, 0)
        ...
        b.object("Input %d: Switch" % ch, "On/Off", "1.001", "CWTU")

    b.when(f, INPUT, as_input)
    b.when(f, OUTPUT, as_output)

p.channels(CHANNELS, "Channel %d", channel)
```

`load("types.star", "enabled")` shares types between scripts. A Go program embeds its script
(`script.MustLoad`), as `products/bio` does.

`knxprod -go` generates the firmware side of a product, a package that TinyGo compiles and that
imports only package `device`: the group objects for `device.Config` with their indexes, a Go type
for each enumeration, and a method for each parameter, by channel for a template
(`go generate ./products/bio` writes `products/bio/tkbio4` from `bio.star`):

```go
d, _ := device.New(identity, device.Config{Address: addr, Objects: tkbio4.Objects()})
e, _ := ets.Attach(d, storage)
p := tkbio4.Params{Segment: e}

if p.Function(2) == tkbio4.FunctionOutput && p.Staircase(2) == tkbio4.EnabledEnabled {
	d.Objects()[tkbio4.ObjOutputSwitch(2)].OnChange(...) // switch off after p.StaircaseTime(2) s
}
```

`knxprod` writes the folder of the product database with knx_master.xml from another product
database of the same schema (project/20, as the databases for ETS 5.7 and 6.0 have it); on
the ETS computer, `knxprod-sign.ps1` hashes the application programs (their IDs get the
fingerprint, M-00FA_A-7406-10-0000 becomes M-00FA_A-7406-10-6663), signs the hardware, patches the
catalog and signs the folder, as the converter of ETS does:

```sh
go run ./cmd/knxprod -master knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o tkbio4 products/bio/bio.star
powershell -NoProfile -ExecutionPolicy Bypass -File knxprod-sign.ps1 tkbio4 TKBIO4.knxprod
```

`-zip` packs the folder unsigned, which `knxedit -import` takes as well.

### Decompiling product databases

`knxprod -decompile` turns a product database into a Starlark script, with the long texts
(segment data, scripts) in files next to it; `knxprod` compiles the script back to the files of
the database, the same bytes as long as it is not changed. Each element of the XML is a call with
its attributes as arguments; in the dynamic part parameters and group objects are referred to
by name, with their texts and those of the values of `when` in comments, and parts that repeat but
for their numbers (the channels of four inputs, their parameters and objects) are functions of
their index:

```python
# 4 runs of 6 from ComObject: oBin[0].o, oBin[1].o, oBin[2].o, oBin[3].o; i from 0
def com_object_o_bin_o(i):
    return [
        ComObject(Id = "@O-%d" % (171 + 6 * i), Name = "oBin[%d].oBlock" % i, Text = "[I%d] Input Lock" % (1 + i), Number = 171 + 6 * i, ...),
        ...
    ]

# 4 choose: eInputCfg[0], eInputCfg[1], eInputCfg[2], eInputCfg[3]; i from 0
def choose_e_input_cfg(i):
    return choose(ParamRefId = ref("eInputCfg[%d]" % i))(
        when(test = "1")(  # Binary Input
            Channel(Id = "@CH-%d" % (1 + i), Name = "Input %d - Binary Input" % (1 + i), ...)(
                ...
                ParameterRefRef(RefId = ref("bin[%d].eType" % i)),  # Type
                choose(ParamRefId = ref("bin[%d].eType" % i))(  # Type
                    when(test = "0")(  # Push Button
```

```sh
go run ./cmd/knxprod -decompile -o quad knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod
go run ./cmd/knxprod -master knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o quad-xml quad/Quad_Plus_1.6_EIFAItR_ETS5_Cert.star
```

The decompiler compiles the script it writes and compares it with the database; should a name or
a function not give the same XML, it writes the script without them. Signing a changed product
of another manufacturer (its IDs stay those of the manufacturer) has not been tried. Encrypted
product databases are not supported.

### A simulated installation

`-sim` adds devices that ETS programs from their own products: a 2-fold switch actuator with
staircase function, a dimmer, a 4-fold push button, a room thermostat (PI or two-point), a
heating actuator and the binary input/output module of `products/bio`, whose application reads its
parameters with the generated `tkbio4`, as a TinyGo firmware does. Heating actuators warm one of four simulated rooms, thermostats measure it; with
all heaters off a room cools down to 5 °C, 2000 W keep it at 30 °C. `-speed` runs the rooms faster
than real time (5 by default).

```sh
go run ./cmd/knxprod -master knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod -o tkgsim \
  switch dimmer buttons thermostat heater bio
go run ./cmd/knxvbus -iface eth0 -sim switch,dimmer,buttons,thermostat,heater,bio -monitor
```

Sign the folder with `knxprod-sign.ps1` on the ETS computer and import the `.knxprod` (catalog
section "tiny-knx-go"). Every simulated device starts at 15.15.255, or at the address given as
`dimmer@1.1.20`; program them one by one with `p N`. Parameters and group objects are those of
`internal/vbus/products.go`; a device keeps its defaults until ETS downloads its application.

Without ETS, group addresses for the objects of a device follow its type, in the order of its
objects (`-` skips one); the objects then have the flags of the product. A dimmer, and a
thermostat that controls a heater:

```sh
go run ./cmd/knxvbus -iface eth0 -devices '' -monitor \
  -sim 'dimmer@1.1.20=1/1/1 1/1/2 1/1/3 1/1/4 1/1/5,thermostat@1.1.30=1/3/1 1/3/2 1/3/3 -,heater@1.1.31=1/3/3 - 1/3/4'
```

Commands for the simulation:

```
l                  devices with their state, and the room temperatures
b 3 1              short press of button 1 of device 3
b 3 2 long 1.5     hold button 2 for 1.5 s (dims if its function is dimming)
t 1 17             set room 1 to 17 °C, e.g. after opening a window
i 6 1              close or open the contact of input 1 of device 6
i 6 1 closed       close it (open: open it)
```

### KNX IP Secure

With `-password`, the interface needs a secure session (KNX IP Secure) for tunnelling and device
management, and rejects plain connections. knxvbus takes connections over UDP and TCP; ETS opens
secure sessions only over TCP, and authenticates as the management user 1. The management user 1 and one tunnelling user
per tunnel (2 and up) share the password; `-auth` sets the device authentication code with which
the interface proves itself.

```sh
go run ./cmd/knxvbus -iface eth0 -sim switch -password tinyknx -auth tinyauth
go run ./cmd/knxmon -tunnel 192.168.1.10 -password tinyknx -auth tinyauth -write 1/0/1=1
```
