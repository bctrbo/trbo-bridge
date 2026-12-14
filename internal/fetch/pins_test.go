package fetch

import (
	"strings"
	"testing"
)

func TestLoadPins(t *testing.T) {
	p, err := LoadPins()
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		var n int
		for _, f := range p.Files {
			if f.Arch == arch {
				n++
			}
		}
		if n != 2 { // Analog_Bridge, MMDVM_Bridge
			t.Errorf("%s: want 2 DVSwitch files, got %d", arch, n)
		}
	}
	u := p.URL(p.Files[0])
	if !strings.HasPrefix(u, "https://raw.githubusercontent.com/DVSwitch/Analog_Bridge/dbc4c58f") {
		t.Errorf("URL: %s", u)
	}
}
