package dpt

import (
	"fmt"
	"reflect"
	"testing"
)

func TestDPT_242600(t *testing.T) {
	var buf []byte
	var dst DPT_242600
	sources := []DPT_242600{
		{X: 0, Y: 0, YBrightness: 1, ColorValid: true, BrightnessValid: true},
		{X: 65535, Y: 1, YBrightness: 255, ColorValid: true, BrightnessValid: true},
		{X: 32767, Y: 32767, YBrightness: 127, ColorValid: true, BrightnessValid: true},
		{X: 6553, Y: 58981, YBrightness: 127, ColorValid: true, BrightnessValid: true},
	}

	for _, src := range sources {
		buf = src.Pack()
		err := dst.Unpack(buf)

		if err != nil {
			t.Error(err)
		}

		if !reflect.DeepEqual(src, dst) {
			fmt.Printf("%+v\n", src)
			fmt.Printf("%+v\n", dst)
			t.Errorf("Value \"%s\" after pack/unpack for DPT_242600 differs. Original value was \"%v\"!", dst, src)
		}
	}

	for _, bad := range []byte{4, 8, 0xff} {
		var b0, b1 bool
		if err := unpackB2(bad, &b0, &b1); err != ErrBadReservedBits {
			t.Errorf("unpackB2(%#x) = %v, want %v", bad, err, ErrBadReservedBits)
		}
	}
}
