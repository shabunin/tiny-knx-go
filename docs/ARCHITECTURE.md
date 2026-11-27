# Architecture

tiny-knx-go is a protocol-level KNX stack for building KNX devices in Go, on Linux and on
microcontrollers (TinyGo). It is to Go what the Tasmota/esp-knx-ip and thelsing/OpenKNX stacks are to
Arduino, with the bus connection and the configuration source kept pluggable.

## Two modules

The repository holds two Go modules, and the dependency goes one way:

- **tiny-knx-go** (the root): the stack, for TinyGo and the host: `cemi`, `apdu`, `dpt`,
  `transport`, `secure`, `knxnet`, the links, `baos`, `device` with `device/ets` (the device side
  of an ETS download) and the management services of `mgmt` (scan, properties, individual
  addresses, programming mode). `make tinygo-test` and `make tinygo-build` keep it TinyGo
  compatible.
- **go2knx** (`go2knx/`, `github.com/shabunin/tiny-knx-go/go2knx`): commissioning and device
  management on a host, built on the stack: ETS projects and product databases
  (`go2knx/ets/knxproj`, `go2knx/ets/product`), load procedures and verification (`go2knx/load`),
  the commands (`go2knx/cmd/…`: knxprog, knxedit, knxmon, knxgw, baosctl, knxvbus) and their
  internal packages (gateway, sdk, vbus). Its go.mod replaces the stack with `../`, so the two
  are changed together; a tag of the stack is needed before go2knx can be installed with
  `go install`.

Below, paths of go2knx are given from `go2knx/`, and `mgmt.Download`/`mgmt.Verify` of earlier
items are now `load.Download`/`load.Verify`.

## Principles

1. **Protocol only in the core.** No `reflect`, no `net`, no third-party modules. Anything
   platform-specific (serial ports, sockets, flash) is injected.
2. **The bus connection is a plug-in.** Every medium implements `link.Link`. Media differ in how a
   frame gets confirmed (a BAOS module sends L_Data.con, a TP-UART reports the bus ACK, an IP
   router confirms nothing); the driver hides that, so `Send` means "confirmed by the bus"
   everywhere.
3. **Protocol state machines do no I/O.** The transport layer and the device runtime take events
   (frame received, time passed) and return frames to send. Timers are tested with a fake clock;
   the runner that connects them to a `Link` is a few lines.
4. **Configuration is data.** At runtime a device needs its individual address, its group objects
   and the group addresses linked to them. That is a plain Go struct, filled by code, a JSON file,
   a web UI, or (later) an ETS download. The core never knows which.

## Layers

```
 your device (switch actuator, sensor, gateway…)
 ─────────────────────────────────────────────────────────
 device     group objects, flags, prog mode,            done
            answers DeviceDescriptorRead / IA programming
 config     device.Config ← code | JSON | web UI | ets    done
 transport  T_Connect/T_Data/T_ACK state machine, Client done
 apdu       application services incl. 10-bit APCI       done
 dpt        datapoint encoding                            done
 cemi       cEMI frames, M_Prop*, M_Reset                 done
 knxnet     KNXnet/IP packets, tunnel client and server   done
            (no I/O)
 mgmt       line scan, property reader                    done
 baos       ObjectServer protocol 1.x/2.x (BAOS mode)     done
 ─────────────────────────────────────────────────────────
 link       Link interface                                done
   ft12       BAOS / kBerry over FT1.2 (cEMI LL mode)      done
   tpuart     NCN5120 / TP-UART2                           done (checked on an NCN5120)
   usb        KNX USB interfaces (HID), cEMI or EMI2       done (Linux: usbfs; checked on a Zennio)
   knxip      KNXnet/IP routing, tunnelling client/server  done (uses net; TinyGo: the client)
   mock       in-memory bus for tests and knxvbus          done
 ─────────────────────────────────────────────────────────
 port       io.ReadWriter: machine.UART (TinyGo), serial.Open (Linux), net.Conn
```

## ETS programming

ETS support lives in a separate package (`device/ets`), not in the core. `device` offers the building
blocks: interface objects with properties (`AddInterfaceObject`), memory services (`SetMemory`)
and `Bind`, which sets the flags and group addresses of the group objects. `ets.Attach` adds the
System B (0x07B0) objects of the thelsing stack: 1 group address table, 2 association table,
3 group object table, 4 application program. Each has the load state machine of
PID_LOAD_STATE_CONTROL with relative segment allocation; once all four are loaded, the tables are
turned into bindings and the application reads its parameters with `Param`. The image is persisted
through a `Storage` interface (flash on a microcontroller, a file on Linux). Devices that are
configured another way never link it.

The first ETS target is `knx-demo-tp.knxprod` from the thelsing stack (manufacturer 0x00FA,
application 0xABCE version 0x79). `device/ets/download_test.go` replays such a download on the mock bus;
`cmd/knxvbus -ets` hosts the device for a real ETS, which programs its address and downloads the
application. Seen in that download: ETS reads the description of PID_TABLE of the association
table to learn its format (PDT_GENERIC_04: TSAP and ASAP of 16 bits) and gives up without it;
it ignores HARDWARE_TYPE (zeros); it switches on verify mode through DEVICE_CONTROL and writes at
most 12 bytes per MemoryWrite (MAX_APDU_LENGTH 15); it unloads objects 5 to 1 (and accepts that
there is no object 5), starts loading and allocates the tables in the order 4, 3, 1, 2, writes
them, and completes them in the order 4, 3, 2, 1. A partial download unloads only the application
program, starts loading it, reads PID_TABLE_REFERENCE and writes the parameters there without
allocating the segment again, so unloading keeps the segment (the thelsing stack frees it and
fails here).
With several addresses per object, ETS writes one association per object first (its sending
address) and the other links after them, e.g. (1,1) (2,2) (3,3) (4,4) (5,2) (2,3), so the first
address found for an object is its sending address. Not done: master reset does not clear the tables, the priority in the group
object table is ignored.

## Roadmap

1. ✅ Port `cemi` and `dpt` from knx-go; TinyGo CI (host tests, QEMU tests, board builds).
2. ✅ `link` interface, FT1.2 / BAOS driver, Linux serial ports, `knxmon`, Pico + kBerry example.
3. ✅ `apdu`: typed encode/decode for the application services that devices and tools need
   (GroupValue*, IndividualAddress*, SerialNumber*, ADC*, Memory*, DeviceDescriptor*, Restart,
   Authorize/Key, PropertyValue*, PropertyDescription*); others decode as `apdu.Unknown`.
4. ✅ `transport`: the KNX 03_03_04 connection state machine (one `Conn` for both the device and the
   client side), `transport.Client` for tools, `link/mock`, `knxmon -info`.
5. ✅ `device`: group objects with C/R/W/T/U/I flags, `device.Config` (JSON), prog mode, IA
   programming (also by serial number), device object properties, DeviceDescriptorRead, Restart.
   First real device: switch actuator on Pico + kBerry.
6. ✅ `knxnet` (KNXnet/IP packets, search/description, tunnelling client state machine),
   `link/knxip` (tunnelling client with reconnect, routing with busy/rate handling),
   `link/tpuart` (TP-UART2, NCN5120/21/30), `knxmon -tunnel/-router/-tpuart`. A device takes over
   the address of a link that assigns one (tunnel).
7. ✅ Client tools: `mgmt.Scan` (parallel line scan on `transport.Conn`s, fast on acknowledged
   media), `mgmt.ReadProperties` (all interface objects, descriptions and values),
   `knxip.Search` (KNXnet/IP discovery), `knxmon -scan/-props/-search`.
8. ✅ ETS: `knxnet.Server` and `knxip.TunnelServer` (KNXnet/IP interface: search, extended search,
   description, tunnelling and device management connections), `cmd/knxvbus` (virtual line served
   to ETS), interface objects and memory services in `device`, `ets` (System B tables, load state
   machine, parameters, persistence). ETS finds the interface, programs the individual address and
   downloads the application of knx-demo-tp; the configuration survives a restart. Also tested
   with a replayed download and with Calimero/xknx as clients.
   `ets/product` describes a product once for both sides, in Go or in Starlark
   (`ets/product/script`, the same builder), as kScript does in Python:
   pages, channels, parameter types, group objects and `When` dependencies, with the memory layout
   and object numbers following from the description. It writes the product database, which
   `cmd/knxprod/knxprod-sign.ps1` signs with the installed ETS into a .knxprod that ETS 6.3
   imports, and generates the firmware side as a Go package that TinyGo compiles: group objects,
   enumerations and typed parameter getters, by channel for a channel template (`products/bio`, a
   4-channel binary input/output module described in `bio.star`, and its generated `tkbio4`).
   `knxvbus -sim` hosts a small installation built on it (`internal/vbus`: switch, dimmer, push
   buttons, thermostat, heating actuator, the binary I/O module, and rooms that the heating
   warms). `ets/product/decompile` turns an unencrypted product database into a Starlark script
   of element constructors (`ets/product/raw` keeps the XML byte for byte) that compiles back to
   the same files: refs by parameter name and object number in the dynamic part, parts that repeat
   but for their numbers as functions of an index, checked by compiling before it is written
   (Zennio QUAD Plus: 48,569 lines plain, 31,538 with 21 functions; ekinex APEKCG2TP01: 34,554 and
   26,593 with 34).
9. ✅ BAOS mode: `baos` (ObjectServer protocol 1.x and 2.x: server items, datapoint descriptions,
   values, commands, parameters, indications; version detection and switching from link layer
   mode), `knxmon -baos`. `link/ft12` restores the module's mode on `Close`. Tested with a kBerry
   (2.0) and a BAOS Module 820 (1.x).
10. ✅ `cmd/knxgw`: one gateway for all media (`internal/gateway`, shared with knxvbus). Link mode
    bridges any number of inputs (ft12, tpuart, tunnel, routing) and serves them as KNXnet/IP
    tunnelling servers, routing or a monitor; the serial module can be hosted as a device. BAOS
    mode serves the ObjectServer over TCP (port 12004, frames 06 20 F0 80) to several clients,
    each of which gets all indications, and connects to one as a client (`baos:tcp://`). Tested
    with a kBerry on a Raspberry Pi over Wi-Fi in both modes, and with a second gateway chained to
    it by tunnel that serves the line again by routing. `baos_auto` (`gateway.AutoModule`) keeps
    a module in ObjectServer mode and switches it to data link layer mode while a tunnel is open,
    like an IP BAOS; the ObjectServer is also served on a unix socket. Tested with the kBerry and
    the Serial BAOS 870: tunnel sessions of knxmon, then the ObjectServer back after the idle time,
    and the modules did not restart. `internal/sdk` serves the datapoints as JSON with the API of
    dobaos (`-o json:`, `cmd/baosctl`).
11. ✅ The ObjectServer over KNXnet/IP, like an IP BAOS: `knxnet.Server` serves connections of type
    0xF0 (ObjectServer requests 0xF080 and acknowledgements 0xF081, header version 2.0) next to
    tunnels, and search responses carry the service family 0xF0 and the manufacturer DIB (0xFE,
    00C5, record 01 04 F0 and the version, 0x10 or 0x20). Without tunnels a server announces
    three families, so that the DIB comes at offset 76 as the ObjectServer protocol shows it.
    `knxnet.Tunnel` opens such connections too, and `knxip.DialObjectServer` is a
    `baos.Transport` over them (`baos:udp://`, `knxmon -port udp://HOST -baos`). A request in the
    other protocol version than the module's gets "service not supported" at once instead of the
    silence of a module, so that clients detect the version without waiting for a timeout.
    `knxgw` serves the ObjectServer at its knxip outputs in BAOS and auto mode. Tested with the
    BAOS Module 820 (1.x) through `knxgw -o knxip`: found by `knxmon -search`, datapoints read
    over UDP. Not yet tested with a real IP BAOS or its clients; the version of the service family
    (the major protocol version) is a guess.

12. ✅ Downloads without ETS: `ets/knxproj` reads a project archive and computes for a System B
    device (07B0) the address table, the association table in the order ETS writes it (the
    sending address of each object first, by object number, then the other links by object and
    address, as read from devices that ETS loaded), the group object table and the parameter
    segments, with the load procedure of the mask version from knx_master.xml and the
    application's steps merged into it (full `ap1`, partial `par`, `grp`, `par,grp`).
    `mgmt.Download` runs the steps over a `transport.Client`, `mgmt.AssignAddress` assigns an
    address in programming mode or by serial number, `cmd/knxprog` does both. Tested with the
    ETS 6 projects of knx-demo and the five devices of `knxvbus -sim` (knxprojects/): on the mock
    bus, and over KNXnet/IP against fresh `knxvbus` lines, where the devices worked as configured.
    Not yet compared with an image that ETS downloaded, nor tried on a real device. Assumed: the
    first link of an object is its sending address; the table sizes in the mask's
    LdCtrlRelSegment are placeholders; LdCtrlCompareProp after LdCtrlLoadImageProp compares with
    the loaded value; steps for load state machines the application does not use (5) may fail.

    The Dynamic section is evaluated (choose/when with value lists and relational tests): it
    picks the ComObjectRef of each group object (an object without one in use gets descriptor
    0000 in System B, as ETS loaded a kBerry; without choices of objects at all, the first
    reference), and
    the member of each union that is written (the one in use, else DefaultUnionParameter, else a
    lone member). Parameters out of unions are all written, in use or not. Text parameters follow
    TextParameterEncoding (iso-8859-1). LdCtrlWriteProp/LoadImageProp take StartElement and Count
    (the PID_MCB_TABLE writes of the BAOS 83x application).

    BIM M112 (mask version 0701, PropertyMappedLsms 0), full downloads of ProductProcedure
    applications: each LdCtrlAbsSegment, LdCtrlTaskSegment, LdCtrlTaskPtr, LdCtrlTaskCtrl1/2 is
    an additional load control (event 3), and the absolute segments with data, tables or
    parameters are written before the LdCtrlLoadCompleted of their load state machine (segments
    with nothing in them, the RAM of the values, are only allocated). The load state machines are
    memory-mapped: an 11-octet record at 0104h (state machine in the high nibble of the first
    octet, event in the low one; an additional control has its type in octet 1, a reserved
    octet, then the fields as in PID_LOAD_STATE_CONTROL), the states read at B6EAh–B6EDh. The
    layout is the one of xknx-editor, checked there against ETS dumps of an MV-0701 device. The
    task segment is address, PEI type, manufacturer, application number, version. Tables, as
    read from the applications' seed data: address table = count with the individual address,
    the individual address (not written: a download must not change it), group addresses;
    association table = count, (TSAP, ASAP) octets, in the order of System B (assumed);
    group object table = count, RAM flags pointer (2), then pointer (2), configuration, type per
    object; only the configuration octet is set (U7 T6 W4 R3 C2, priority 1–0, bit 5 the
    memory type kept), an object not in use loses its communication flag (as xknx-editor
    found). Not yet checked on a device: `knxprog` downloads 0701 devices only with
    `-experimental`; `knxprog -verify` (mgmt.Verify) reads what a full download writes, EEPROM
    segments, System B tables and segments through PID_TABLE_REFERENCE and the program version,
    and reports the differing bytes, to compare with a device that ETS programmed first.
    Checked on a real kBerry (1.4.1, BAOS 83x 1.0, 1000 objects, programmed by ETS 6): no
    difference. Memory services carry 12 bytes by default, what a standard frame holds: a device
    with a long MAX_APDU_LENGTH (the kBerry's) answers a longer MemoryRead with an extended
    frame, which an EMI2 module, a TP-UART link or a standard-frame tunnel does not pass, and the
    read gets no response; `knxprog -max-data` raises it for a line that passes extended frames.

    Not supported: BIM M112 partial downloads, mask 0705 (property-mapped), System 1 and BCU 2,
    parameters in properties other than a hidden check, writing the firmware code of a
    "Parameters+APP" segment, modules (ETS 5.7+), password-protected
    projects.

    First check of a BIM M112 against ETS (Zennio QUAD 1.4.3, `-verify`): 7 of 9 segments
    differ. Past the end of a segment's data the device has FF (erased flash) where knxprog
    writes 00, so ETS writes only the data, not the whole segment; the configuration octets of
    the group object table and table entries at 4000h and 4200h differ too. `knxprog -verify
    -dump DIR` saves both sides of each differing region for the analysis.

13. ✅ Editing projects without ETS: `ets/knxproj.Editor` (`cmd/knxedit`) imports a product
    database (.knxprod) into a project archive and adds device instances. The data of the
    manufacturer is converted as ETS converts it (recipe of the knxproj skill of
    coil-claude-skills, from a Zennio product database against the same product in an ETS 6.3
    export): the root `<KNX>` of the project's files (schema, CreatedBy, ToolVersion), only the
    languages of the project, LF in text (scripts) and CRLF between elements, no
    VisibleDescription of products (attribute and translation). The signature of the product
    database is left out: it is not valid in a project. For a manufacturer the project has, new
    application programs are added and Hardware.xml and Catalog.xml merged element by element
    (by Id, RefId, Identifier, AttributeName). The project's knx_master.xml is kept and must know
    the manufacturer and the mask versions. A device goes into the first segment of its line
    (area, line and segment added if missing), with the next DI number and Puid, LastUsedPuid
    and LastModified of project.xml, its serial number and IndividualAddressLoaded if given, the
    default parameters, no links, an empty `<Security />` (without it ETS takes the device for
    one from another tool and switches Secure on) and no GroupObjectTree (ETS shows the group
    objects once the parameters are opened). Changed XML is written from a raw-token tree
    (xmltree.go) that keeps the bytes of all text, prefixes, attribute order, the byte order mark
    and CRLF; unchanged entries of the archive are copied compressed as they were, the others
    written with their sizes in the header (no data descriptors), so a pass without changes gives
    the archive byte for byte (tested on the ETS 6 exports in knxprojects/).

    Signatures: ETS checks each folder against its .signature (RSA in ETS; ETS reports "no valid
    signature" or "invalid import data"). `go2knx/cmd/knxedit/knxproj-sign.ps1` signs on Windows with the
    installed ETS: CheckDirectorySignature and SignDirectory of Knx.Ets.XmlSigning.dll (non-public
    static, through reflection in Windows PowerShell 5.1), the signature without its BOM, only the
    folders that do not check. Checked 2026-11-26: the Ekinex EK-CG2-TP (APEKCG2TP01, ETS 5.7
    data) added at 1.4.4 of realtinyknx, signed with ETS 6.3.7959, all four folders
    SignatureFoundAndValid. Parameter types TypeTime (a count of its unit) and TypeFloat "DPT 9"
    (2-octet float, rounded, the smallest exponent) are downloaded since. ETS 6.3 imported it.

14. ✅ Configuring devices without ETS (2026-11-27): the Editor sets parameters (`SetParameters`),
    does what opening the Parameters window does (`OpenParameters`, also after `AddDevice`), adds
    group ranges and group addresses and links group objects (`Link`, the first group address the
    sending one), and describes a device (`Describe`, `knxedit -describe`). The Dynamic section is
    evaluated with the rules of coil-claude-skills (knxproj_app.py, checked against ETS on several
    hundred devices), in dynamic.go, for downloads too: a choose takes the value of a parameter
    only if it is shown, internal (no ParameterRefRef) or stored, else only its default when,
    repeated until it no longer changes; the Assigns of whens that become active run (of all
    active whens when the window opens); the project keeps only values other than the default
    (ParameterInstanceRef); the GroupObjectTree has a node for each active Channel with a text and
    each ParameterBlock with ShowInComObjectTree, folders without objects left out; the
    ChannelId of a link is the one Channel of the object. A parameter must be shown when it is
    set, so settings go in order. ParameterCalculation scripts (JavaScript, VBScript) are not
    run: if an input of one changes, its outputs must be set too, or the change is refused (QUAD
    Plus: GnrBin, input n binary → P-9 gnrBin_virtual = 1). After a change ETS's load flag of the
    device goes (ParametersLoaded, CommunicationPartLoaded). A hidden parameter in a property
    (QUAD Plus CheckHWType, 0/78 HARDWARE_TYPE) is a check at the start of the download, as ETS
    compares it (coil-claude-skills, Ekinex). A usage with no object in use no longer takes all
    objects for in use (the fallback is for applications without ComObjectRefRefs).

    Checked 2026-11-27 on line 1.4 (realtinyknx-prog.knxproj, signed for ETS): the kBerry
    (BAOS 83x) got datapoints 12–15 (DPT 1) linked with 1/0/1, 1/1/1, 1/0/10 and 1/1/2, partial
    download (par,grp) 1m54s and `-verify` equal; the ekinex EK-CG2-TP input 1 sends cyclically
    (30 s) to 1/0/1, LED L1 from the bus on 1/0/10, full download 2m4s; on the bus 1.4.4 sends
    1/0/1 every 30.0 s and the kBerry's ObjectServer shows DP 12 Off and DP 14 On after a write
    of 1/0/10. Load procedure details found on the kBerry: LdCtrlWriteProp of PID_MCB_TABLE with
    Verify="false" is answered with no elements, and its LdCtrlLoadImageProp is rejected (object 4
    has no PID 27): both are not errors, as for ETS.

    The QUAD Plus 1.6 (M-0071_A-4241-16-CD69) has one relative segment "Parameters+APP" of
    410763 bytes: parameters in 0–2100, the rest firmware code, of which the Mask selects 41 KB
    in 7 ranges (4 above 64 KB). ETS 6.3 downloaded it through knxgw on the Pi (the gateway's
    monitor logs each MemoryExtWrite), 74 s: it read the program version and load state first,
    found the application loaded, and wrote only the parameters (2100 bytes) and the three
    tables (626, 6, 10), all with MemoryExtWrite of 10 bytes (SupportsExtendedMemoryServices),
    without reading back. Compared byte for byte with our image, which then gave three rules:
    (1) a segment whose Mask leaves bytes out gets only its parameters written, with a check of
    the program version on the device first (writing the code, for another application, is not
    supported); (2) with DownloadInvisibleParameters="Background", parameters that the Dynamic
    section shows but not with these values keep the segment's data (the unused sensor function
    of input 1: 588 bytes), internal ones are written. ETS 6.3 downloaded the TKBIO4 of
    `products/bio` (no option, the schema's default DefaultValue) in the same way: the hidden
    parameters stayed 0, the Fill of its relative segment, not their defaults; so the rule now
    holds for every application (it was only for "Background" before, and the Ekinex verified
    equal with all written: whether ETS or knxprog wrote it last is not known); (3) a group object in use without a group address has no
    communication flag (the input lock, 1300 for 1700). `-verify` of 1.4.5 then gave the
    device equal (2758 bytes with MemoryExtRead, 58 s), the kBerry and Ekinex still equal, and
    the heartbeat on 1/1/1 every 30 s reaches kBerry datapoint 13. Verify compares a segment
    up to the end of its parameters and data: the Ekinex writes its own state after them.

## Hardware notes

- BAOS modules (kBerry = BAOS 838): 19200 baud, 8 data bits, even parity, 1 stop bit. The driver
  switches the module to data link layer mode by writing `PID_COMM_MODE` (52) = 0 on the cEMI
  server object, and does it again after the module resets. `Close` writes back the mode it found,
  usually 0xF0, the BAOS (ObjectServer) mode; the Weinzierl SDK names the modes Link 0x00,
  Busmonitor 0x01, Raw 0x02, 0x06, 0xF0 and None 0xFF. In link layer mode the module's own stack
  does not answer on the bus (no DeviceDescriptorResponse to ETS) and it ignores ObjectServer
  requests; in BAOS mode it answers ETS as a device (mask 07B0, order number "838"). From the
  serial side, its stack does answer in link layer mode: an L_Data.req to its own address (source
  0.0.0, which it fills in) comes back as L_Data.ind with source and destination both its address,
  e.g. `11 00 b0 60 0000 1401 01 43 00` (DeviceDescriptorRead) → `29 00 b0 60 1401 1401 03 43 40 07
  b0`, and broadcasts it sends are answered too (IndividualAddressResponse in programming mode,
  PID_PROG_MODE 54). That is how ETS programs a kBerry through a tunnel on that kBerry (as
  dobaosll's llnet did). The BAOS 820 over EMI2 does not: T_Connect to itself is not confirmed.
- BAOS Module 820 (RS-232, BCU2 mask 0701): EMI2 for link layer mode, ObjectServer protocol 1.x in
  normal mode on the same FT1.2 line; each version ignores requests of the other, which is how
  `baos.NewClient` detects it. It has 250 datapoints and a 240-byte buffer, and reports the first ID
  it could not take in a negative response (buffer too small at the 79th description, bad ID 251).
  It ignores PC_GetValue/PC_SetValue, so its individual address is assigned over the bus, e.g.
  `knxmon -serial-address`; `SetAddress` returns `ErrAddressIgnored` (checked on the module).
  Version 2 (kBerry) rejects server item ranges that start after its last item (17) and answers
  "no element" for datapoint ranges without configured datapoints.
- TinyGo's `machine.UART.Read` returns immediately when no data is buffered; the FT1.2 driver
  polls it every millisecond.
- Under TinyGo, `link/knxip` has only the tunnelling and ObjectServer clients: TinyGo's `net` has
  no multicast. Its UDP sockets are connected (netdev), so the client sends everything to the
  control endpoint and takes every packet as the server's; servers that want data at another
  endpoint don't work. Checked on a Cardputer (ESP32-S3, espradio) with a knxvbus tunnel, also
  in a KNX IP Secure session with device authentication (X25519 and the hardware RNG of
  crypto/rand work; PBKDF2 of a password takes about 6 s there).
- Frames we originate use control field 0xBC (low priority), the value ETS uses
  (`cemi.Control1Request`).
- A BAOS module occupies one individual address and only acknowledges and forwards point-to-point
  frames for it. A device on a kBerry therefore uses the module's address: `device.Run` sets it
  through `ft12.Link.SetAddress`, which writes `PID_SUBNET_ADDR` (57) and `PID_DEVICE_ADDR` (58) of
  the device object, and only when the address differs. Checked on a kBerry: the address changes
  and survives reopening the module.
- KNXnet/IP was tested against Calimero server 3.0 (tunnelling, and routing as a KNX IP router)
  and xknx 4.0 (routing): group telegrams both ways, and `knxmon -info` through a Calimero tunnel to
  a `device` on routing. The tunnel uses route-back HPAIs (0.0.0.0:0), which works through NAT.
- Line scans: on TP (directly, through a BAOS module or a tunnel to a TP interface) an absent device
  costs one unacknowledged T_Connect. Without acknowledgements (routing, Calimero's virtual subnet)
  every address waits for the transport timeouts; 256 addresses take about 30 s with 16 probes in
  parallel.
- Calimero server 3.0-M2 quirk: after a client has read the association table object of
  Calimero's own device (7.1.0), Calimero stops forwarding that tunnel address's frames to other
  devices. Seen with `knxmon -props 7.1.0`; a new tunnel address works again.
- Go's `net.ListenMulticastUDP` disables multicast loopback, so `knxip.Router` sends from a second
  socket; otherwise programs on the same host would not see each other's frames.
- TP-UART: behaviour follows the thelsing stack (echo filtering, no acknowledgement while
  sending, U_SetAddress on both chips). Checked on the NCN5120 of a Wiren Board 7 KNX module
  (WBE2-I-KNX), which is strapped for 38400 baud and 8 bits without parity (`knxmon -tpuart
  -baud 38400 -parity none`; NCN512x pins select 8N1 or 8E1 apart from the speed). With even
  parity the chip still answers a reset but rejects frames (U_State.ind with errors, no
  L_Data.con), while receiving seems to work. Reset, address, receiving, sending with L_Data.con
  and the echo of our own frames, group reads (responses within 20 ms) and writes (a setpoint of
  a Zennio HVAC interface moved and back, with its status following), a line scan and device
  information (transport connections) all work. A TP-UART2 has not been tried. By default every group telegram is
  acknowledged; set `tpuart.Config.AcceptGroup` to acknowledge only the device's group addresses.
- KNX USB: on Linux `link/usb` claims the HID interface through usbfs ioctls (detaching usbhid
  until Close), so it needs neither hidraw, which e.g. the Wiren Board kernel lacks, nor libusb.
  Checked on a Zennio KNX-USB Interface (28c2:0002) on a Wiren Board 7: it supports cEMI only
  (device feature 1 = 0x0004), does not answer feature 2 (descriptor type 0) and sometimes not
  the first request after the interface was claimed, rejects reading PID_DEVICE_DESCRIPTOR, and
  accepts PID_COMM_MODE. Group reads, writes (the Zennio HVAC setpoint again) and monitoring work,
  alongside knxd on the NCN5120 of the same line.
- `knxip.TunnelServer` follows the thelsing stack: tunnel connections (link layer only) and
  device management connections, whose M_PropRead requests are answered from the server
  description (serial number, address, tunnel addresses, name, MAC). Group frames go to every tunnel
  except the sender, individual frames only to the tunnel with that address. Searches are answered
  on the routing multicast group, extended searches (KNXnet/IP 2, ETS 6) with an extended response.
  The control socket uses SO_REUSEADDR so that it shares port 3671 with routing participants on
  the same host. Tested with `knxmon` (search, scan, info, group writes), xknx 4.0 (gateway scan,
  tunnel) and Calimero 3.0 as a client (IA programming of a device in programming mode, line scan).
  On the in-memory bus a device answers before `Send` returns, so each tunnel holds back received
  frames until the L_Data.con of its own frame is out; Calimero ignores a T_ACK that arrives before
  the confirmation.
- Linux pseudo-terminals ignore parity, so `socat` pty pairs work for testing without hardware.
