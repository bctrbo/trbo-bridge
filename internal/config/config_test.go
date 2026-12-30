package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func example(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../examples/bridge.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestExampleIsValid(t *testing.T) {
	c, err := Parse(example(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultsFillMissing(t *testing.T) {
	c, err := Parse([]byte("schema: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.LocalPort != 62032 || c.Talkgroup.Slot != 2 || c.ASL.PrivateNode != 1998 || c.Vocoder.Type != "emulator" {
		t.Errorf("defaults not applied: %+v", c)
	}
}

func TestParseRejects(t *testing.T) {
	for name, doc := range map[string]string{
		"unknown key":   "schema: 1\nidentity: { calsign: X }\n",
		"wrong schema":  "schema: 2\n",
		"no schema":     "identity: { callsign: VE7KA }\n",
		"password here": "schema: 1\nserver: { password: hunter2 }\n",
	} {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: parsed without error", name)
		}
	}
}

func fieldErrs(t *testing.T, c Config) map[string]bool {
	t.Helper()
	err := c.Validate()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want ValidationError, got %v", err)
	}
	keys := map[string]bool{}
	for _, f := range ve.Fields {
		keys[f.Key] = true
	}
	return keys
}

func TestValidateCatches(t *testing.T) {
	base, err := Parse(example(t))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		key string
		mod func(*Config)
	}{
		{"identity.source_id", func(c *Config) { c.Identity.SourceID = 16777216 }},
		{"identity.source_id", func(c *Config) { c.Identity.RadioID = 302700001 }}, // 9 digits, no source_id
		{"identity.radio_id", func(c *Config) { c.Identity.RadioID = 0 }},
		{"identity.radio_id", func(c *Config) { c.Identity.RadioID = 4294967296 }},
		{"identity.callsign", func(c *Config) { c.Identity.Callsign = "ve7ka" }},
		{"identity.location", func(c *Config) { c.Identity.Location = "a\nb" }},
		{"server.address", func(c *Config) { c.Server.Address = "" }},
		{"server.port", func(c *Config) { c.Server.Port = 70000 }},
		{"server.local_port", func(c *Config) { c.Server.LocalPort = 31100 }},
		{"talkgroup.slot", func(c *Config) { c.Talkgroup.Slot = 3 }},
		{"talkgroup.slot", func(c *Config) { c.Talkgroup.Slot = 1 }}, // MMDVM_Bridge drops TS1
		{"talkgroup.color_code", func(c *Config) { c.Talkgroup.ColorCode = 16 }},
		{"talkgroup.min_tx_ms", func(c *Config) { c.Talkgroup.MinTxMS = 20000 }},
		{"audio.to_dmr.mode", func(c *Config) { c.Audio.ToDMR.Mode = "AUDIO_USE_AGC" }},
		{"audio.to_analog.gain", func(c *Config) { c.Audio.ToAnalog.Gain = 6 }},
		{"audio.to_analog.agc", func(c *Config) { c.Audio.ToAnalog.AGC = []int{1} }},
		{"asl.private_node", func(c *Config) { c.ASL.PrivateNode = c.ASL.RadioNode }},
		{"vocoder.type", func(c *Config) { c.Vocoder.Type = "thumb" }},
		{"vocoder.dv3000.baud", func(c *Config) { c.Vocoder.Type = "dv3000"; c.Vocoder.DV3000.Baud = 9600 }},
	}
	for _, tc := range cases {
		c := base
		c.Audio.ToAnalog.AGC = append([]int(nil), base.Audio.ToAnalog.AGC...)
		tc.mod(&c)
		if !fieldErrs(t, c)[tc.key] {
			t.Errorf("no error reported for %s", tc.key)
		}
	}
}

func TestSetKeepsCommentsAndValidates(t *testing.T) {
	doc := example(t)
	out, c, err := Set(doc, "talkgroup.tg", "3027999")
	if err != nil {
		t.Fatal(err)
	}
	if c.Talkgroup.TG != 3027999 {
		t.Errorf("tg = %d", c.Talkgroup.TG)
	}
	if !strings.Contains(string(out), "# Analog_Bridge txTg") {
		t.Error("line comment lost")
	}
	if !strings.Contains(string(out), "# trbo-bridge configuration") {
		t.Error("head comment lost")
	}

	out, c, err = Set(out, "audio.to_analog.agc", "[-15, 8, 200]")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Audio.ToAnalog.AGC; len(got) != 3 || got[0] != -15 {
		t.Errorf("agc = %v", got)
	}
	if _, _, err := Set(out, "identity.location", "Mt Seymour, BC"); err != nil {
		t.Error(err)
	}

	for key, val := range map[string]string{
		"talkgroup.slot":    "3",       // invalid value
		"talkgroup.slott":   "1",       // unknown key
		"schema":            "2",       // not settable
		"server.password":   "hunter2", // no such key, ever
		"identity.dmr_id":   "abc",     // wrong type
		"talkgroup.tg.deep": "1",       // through a leaf
	} {
		if _, _, err := Set(out, key, val); err == nil {
			t.Errorf("Set(%s=%s) succeeded", key, val)
		}
	}
}

func TestGet(t *testing.T) {
	c, _ := Parse(example(t))
	v, err := Get(c, "talkgroup.slot")
	if err != nil || v != 2 {
		t.Errorf("talkgroup.slot = %v, %v", v, err)
	}
	if _, err := Get(c, "nope"); err == nil {
		t.Error("unknown key returned no error")
	}
}

func TestSecretRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "server.secret")
	if err := WriteSecret(p, "pa ss#word;"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", st.Mode().Perm())
	}
	got, err := ReadSecret(p)
	if err != nil || got != "pa ss#word;" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", " lead", "trail ", "new\nline"} {
		if err := WriteSecret(p, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestIdentityDerivation(t *testing.T) {
	cases := []struct {
		id       Identity
		src, rpt int64
	}{
		{Identity{RadioID: 13027998}, 13027998, 13027999},
		{Identity{RadioID: 302700001, SourceID: 3027000}, 3027000, 302700001},
		{Identity{RadioID: 4294967295, SourceID: 3027000}, 3027000, 4294967295},
	}
	for _, c := range cases {
		if c.id.Source() != c.src || c.id.RepeaterField() != c.rpt {
			t.Errorf("%+v: source %d repeater %d, want %d %d", c.id, c.id.Source(), c.id.RepeaterField(), c.src, c.rpt)
		}
		if c.id.Source() == c.id.RepeaterField() {
			t.Errorf("%+v: source equals repeater field (Analog_Bridge exit 254)", c.id)
		}
	}
}
