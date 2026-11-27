# A binary input/output module with four channels, each disabled, an input (a contact that
# switches) or an output (a relay that is switched), chosen in ETS. See package script of
# ets/product for the functions.

p = product(name = "Binary input/output 4-fold", order_number = "TKBIO4", application = 0x7406, version = 0x10)

CHANNELS = 4

# Functions of a channel, actions of an input, states of an output after bus voltage recovery.
DISABLED, INPUT, OUTPUT = 0, 1, 2
NOTHING, ON, OFF, TOGGLE = 0, 1, 2, 3
RECOVER_OFF, RECOVER_ON, RECOVER_LAST = 0, 1, 2

enabled = enum("Enabled", 1, [(0, "Disabled"), (1, "Enabled")])
seconds = number("Seconds", 16, 1, 65535)
debounce = number("Debounce", 16, 0, 1000)

function = enum("Function", 2, [(DISABLED, "Disabled"), (INPUT, "Input"), (OUTPUT, "Output")])
contact = enum("Contact", 1, [(0, "Normally open"), (1, "Normally closed")])
action = enum("Action", 2, [(NOTHING, "Nothing"), (ON, "On"), (OFF, "Off"), (TOGGLE, "Toggle")])
recovery = enum("Recovery", 2, [(RECOVER_OFF, "Off"), (RECOVER_ON, "On"), (RECOVER_LAST, "As before")])

g = p.page("General")
g.param("StartupDelay", "Startup delay (s)", number("Delay", 8, 0, 60), 2)
heartbeat = g.param("HeartbeatEnabled", "Heartbeat", enabled, 0)

def with_heartbeat(b):
    b.param("HeartbeatPeriod", "Heartbeat period (s)", seconds, 60)
    b.object("Heartbeat", "Trigger", "1.017", "CT")

g.when(heartbeat, 1, with_heartbeat)

def channel(ch, b):
    f = b.param("Function", "Function", function, DISABLED)

    def as_input(b):
        b.param("Contact", "Contact", contact, 0)
        b.param("Closing", "On closing", action, ON)
        b.param("Opening", "On opening", action, OFF)
        b.param("Debounce", "Debounce time (ms)", debounce, 30)
        cyclic = b.param("Cyclic", "Send the state cyclically", enabled, 0)
        b.when(cyclic, 1, lambda b: b.param("Cycle", "Cycle time (s)", seconds, 300))

        # Status telegrams of the switched devices update the object, so that toggling follows them.
        b.object("Input %d: Switch" % ch, "On/Off", "1.001", "CWTU")
        b.object("Input %d: Lock" % ch, "Lock", "1.003", "CW")

    def as_output(b):
        b.param("Relay", "Relay", contact, 0)
        b.param("Recovery", "State after bus voltage recovery", recovery, RECOVER_OFF)
        staircase = b.param("Staircase", "Staircase function", enabled, 0)
        b.when(staircase, 1, lambda b: b.param("StaircaseTime", "Staircase time (s)", seconds, 60))

        b.object("Output %d: Switch" % ch, "On/Off", "1.001", "CW")
        b.object("Output %d: Status" % ch, "On/Off", "1.001", "CRT")

    b.when(f, INPUT, as_input)
    b.when(f, OUTPUT, as_output)

p.channels(CHANNELS, "Channel %d", channel)
