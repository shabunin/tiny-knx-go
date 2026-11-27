package raw

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

// The product databases of other manufacturers in knxprojects/, which the repository does not have.
var databases = []string{
	"../../../knxprojects/APEKCG2TP01.knxprod",
	"../../../knxprojects/Quad_Plus_1.6_EIFAItR_ETS5_Cert.knxprod",
}

// files returns the XML files of the manufacturer folder of a product database.
func files(t *testing.T, name string) map[string][]byte {
	t.Helper()

	z, err := zip.OpenReader(name)
	if err != nil {
		t.Skip(err)
	}
	defer z.Close()

	m := map[string][]byte{}

	for _, f := range z.File {
		if !strings.HasPrefix(f.Name, "M-") || !strings.HasSuffix(f.Name, ".xml") {
			continue
		}

		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}

		data, err := io.ReadAll(r)
		r.Close()

		if err != nil {
			t.Fatal(err)
		}

		m[f.Name] = data
	}

	return m
}

func TestRoundTrip(t *testing.T) {
	for _, db := range databases {
		for name, data := range files(t, db) {
			a, err := Parse(data)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}

			b, err := Parse(a.Bytes())
			if err != nil {
				t.Fatalf("%s written: %v", name, err)
			}

			if d := Diff(a, b); d != "" {
				t.Errorf("%s: %s", name, d)
			}

			if out := a.Bytes(); !bytes.Equal(out, data) {
				i := 0
				for i < len(out) && i < len(data) && out[i] == data[i] {
					i++
				}

				t.Errorf("%s: written differs from byte %d: %q, was %q", name, i, clip(string(out[i:])), clip(string(data[i:])))
			}

			t.Logf("%s: %d elements", name, a.Count())
		}
	}
}

func TestDiff(t *testing.T) {
	a, _ := Parse([]byte(`<a x="1" y="2"><b Id="B">t</b><c /></a>`))

	for src, want := range map[string]string{
		`<a y="2" x="1"><b Id="B">t</b><c/></a>`:        "",
		`<a x="1" y="3"><b Id="B">t</b><c /></a>`:       `/a: attribute y="2", other "3"`,
		`<a x="1" y="2"><b Id="B">u</b><c /></a>`:       `/a/b[B]: text "t", other "u"`,
		`<a x="1" y="2"><b Id="B">t</b></a>`:            "/a: 2 children, other 1",
		`<a x="1" y="2" z="0"><b Id="B">t</b><c /></a>`: `/a: the other has attribute z="0"`,
	} {
		b, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}

		if got := Diff(a, b); got != want {
			t.Errorf("Diff with %s = %q, want %q", src, got, want)
		}
	}
}
