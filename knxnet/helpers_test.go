package knxnet

import (
	"encoding/hex"
	"strings"
	"time"
)

// Helpers of the tests in both TinyGo binaries (see knxnet_test.go).

var t0 = time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)

func mustHex(s string) []byte {
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		panic(err)
	}

	return b
}
