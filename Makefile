PACKAGES := ./cemi ./dpt ./apdu ./baos ./internal/util ./link/ft12 ./link/mock ./link/tpuart ./transport ./knxnet ./secure
# Packages whose tests do not fit the 256 KB flash of cortex-m-qemu run on riscv-qemu instead, with
# the single-core scheduler of the real boards (riscv-qemu defaults to "cores", which is very slow
# with many timers).
LARGE    := ./device ./mgmt ./device/ets
BOARDS   := pico esp32-coreboard-v2 xiao-esp32c3
BUILD    := build

.PHONY: check test tinygo-test tinygo-build clean

check: test tinygo-test tinygo-build

# Regular Go tests on the host: the stack, then go2knx (its own module, in go2knx/).
test:
	go vet ./...
	go test -race ./...
	cd go2knx && go vet ./... && go test -race ./...

# Run the unit tests on an emulated ARM Cortex-M and RISC-V (needs qemu-system-arm and
# qemu-system-riscv32).
tinygo-test:
	for p in $(PACKAGES); do tinygo test -target=cortex-m-qemu $$p || exit 1; done
	tinygo test -target=cortex-m-qemu -tags knxnet_packets ./knxnet
	for p in $(LARGE); do tinygo test -target=riscv-qemu -scheduler=tasks $$p || exit 1; done
	tinygo run -target=cortex-m-qemu ./examples/smoke

# Compile firmware for real boards to make sure the core stays TinyGo compatible.
tinygo-build:
	mkdir -p $(BUILD)
	for b in $(BOARDS); do tinygo build -target=$$b -o $(BUILD)/smoke-$$b.bin ./examples/smoke || exit 1; done
	tinygo build -target=pico -o $(BUILD)/pico-kberry.uf2 ./examples/pico-kberry
	cd examples/cardputer && tinygo build -target=m5stamp-s3a -o ../../$(BUILD)/cardputer.bin .

clean:
	rm -rf $(BUILD)
