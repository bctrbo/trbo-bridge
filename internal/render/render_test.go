package render

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
)

var update = flag.Bool("update", false, "rewrite golden files")

const testSecret = "s3cret-Pa55"

func load(t *testing.T, path string) config.Config {
	t.Helper()
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func pins(t *testing.T) fetch.Pins {
	t.Helper()
	p, err := fetch.LoadPins()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestGolden renders each case in testdata/<case>/bridge.yaml and compares
// every file with testdata/<case>/golden/. Run `go test ./internal/render -update`
// after an intended change, and review the diff.
func TestGolden(t *testing.T) {
	cases, err := filepath.Glob("testdata/*/bridge.yaml")
	if err != nil || len(cases) == 0 {
		t.Fatalf("no test cases: %v", err)
	}
	for _, in := range cases {
		dir := filepath.Dir(in)
		t.Run(filepath.Base(dir), func(t *testing.T) {
			files, err := Render(load(t, in), testSecret, pins(t))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				golden := filepath.Join(dir, "golden", strings.TrimPrefix(f.Path, "/"))
				if *update {
					if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(golden, f.Content, 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("%s: %v (run with -update)", f.Path, err)
				}
				if !bytes.Equal(f.Content, want) {
					t.Errorf("%s differs from %s", f.Path, golden)
				}
			}
		})
	}
}

func TestEveryFileHasHeader(t *testing.T) {
	files, err := Render(load(t, "testdata/emulator/bridge.yaml"), testSecret, pins(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		first, _, _ := strings.Cut(string(f.Content), "\n")
		if !strings.Contains(first, Header) {
			t.Errorf("%s: first line lacks the managed-by header: %q", f.Path, first)
		}
	}
}

// The password may appear only in MMDVM_Bridge.ini, and that file must be 0600.
func TestSecretOnlyInMMDVMIni(t *testing.T) {
	files, err := Render(load(t, "testdata/emulator/bridge.yaml"), testSecret, pins(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		has := bytes.Contains(f.Content, []byte(testSecret))
		if has != f.Secret {
			t.Errorf("%s: contains secret=%v, marked secret=%v", f.Path, has, f.Secret)
		}
		if f.Secret && f.Mode != 0o600 {
			t.Errorf("%s: secret file mode %o, want 600", f.Path, f.Mode)
		}
	}
}

// Ports must be mirrored: Analog_Bridge TLV tx = DVSwitch.ini rx and the other way
// round; Analog_Bridge USRP rx/tx = Asterisk rxchannel second/third field... as M0 verified.
func TestPortsMirror(t *testing.T) {
	files, err := Render(load(t, "testdata/emulator/bridge.yaml"), testSecret, pins(t))
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) string {
		for _, f := range files {
			if f.Path == path {
				return string(f.Content)
			}
		}
		t.Fatalf("no %s", path)
		return ""
	}
	ab := get("/opt/Analog_Bridge/Analog_Bridge.ini")
	dvs := get("/opt/MMDVM_Bridge/DVSwitch.ini")
	rpt := get("/etc/asterisk/custom/rpt/trbo-bridge.conf")
	for _, want := range []struct{ file, text string }{
		{ab, "txPort = 31103"}, {ab, "rxPort = 31100"}, {dvs, "txPort = 31100"}, {dvs, "rxPort = 31103"},
		{ab, "txPort = 32001"}, {ab, "rxPort = 34001"}, {rpt, "rxchannel = USRP/127.0.0.1:34001:32001"},
	} {
		if !strings.Contains(want.file, want.text) {
			t.Errorf("missing %q", want.text)
		}
	}
}

func TestRenderRefusesInvalid(t *testing.T) {
	c := load(t, "testdata/emulator/bridge.yaml")
	c.Identity.RadioID = 302700001 // too long to be a source ID, and no source_id
	if _, err := Render(c, testSecret, pins(t)); err == nil {
		t.Error("rendered a config with a 9-digit radio_id and no source_id")
	}
	if _, err := Render(load(t, "testdata/emulator/bridge.yaml"), "bad\nsecret", pins(t)); err == nil {
		t.Error("rendered with a secret containing a newline")
	}
}
