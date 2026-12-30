package wizard

import (
	"bufio"
	"errors"
	"strings"
	"testing"

	"github.com/bctrbo/trbo-bridge/examples"
	"github.com/bctrbo/trbo-bridge/internal/config"
)

func script(answers string, pws ...string) (IO, *strings.Builder) {
	out := &strings.Builder{}
	i := 0
	return IO{In: bufio.NewReader(strings.NewReader(answers)), Out: out, ReadPassword: func() (string, error) {
		if i >= len(pws) {
			return "", errors.New("no more passwords")
		}
		i++
		return pws[i-1], nil
	}}, out
}

var hints = Hints{LocalNodes: []int{1999}, Resolve: func(string) error { return nil }}

func TestFreshInstall(t *testing.T) {
	answers := strings.Join([]string{
		"ve7cnc",         // callsign (upper-cased)
		"13027998",       // radio_id
		"BC: test bench", // location with a colon: must be quoted in yaml
		"",               // description (optional)
		"ng1.bctrbo.net", // server
		"70000",          // bad port
		"56001",          // port
		"8772",           // tg
		"",               // cc default 1
		"",               // min tx default
		"1234",           // radio node not on server
		"",               // radio node default (only node: 1999)
		"",               // private default 1998
		"",               // confirm
	}, "\n") + "\n"
	w, out := script(answers, "pw one", "pw two", "s3cret", "s3cret")
	res, err := Run(w, config.Defaults(), hints, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	c := res.Cfg
	if c.Identity.Callsign != "VE7CNC" || c.Identity.RadioID != 13027998 || c.Server.Port != 56001 ||
		c.Talkgroup.Slot != 2 || c.ASL.RadioNode != 1999 || c.ASL.PrivateNode != 1998 || res.Secret != "s3cret" {
		t.Errorf("cfg %+v secret %q", c, res.Secret)
	}
	for _, want := range []string{"the two entries differ", "not on this server (found: 1999)", "Summary"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "s3cret") {
		t.Error("password echoed")
	}
	// The commented example, filled in, parses to the same config and keeps its comments.
	doc, got, err := config.SetMany(examples.Bridge, res.Changes)
	if err != nil {
		t.Fatal(err)
	}
	if got.Identity != c.Identity || got.Server.Address != "ng1.bctrbo.net" || got.Vocoder.Type != "emulator" {
		t.Errorf("yaml round trip: %+v", got.Identity)
	}
	if !strings.Contains(string(doc), "# ") || strings.Contains(string(doc), "s3cret") {
		t.Error("comments lost or secret in yaml")
	}
}

func TestConfigureOnlyChanges(t *testing.T) {
	start, err := config.Parse(examples.Bridge)
	if err != nil {
		t.Fatal(err)
	}
	h := hints
	h.LocalNodes, h.OwnPrivate = []int{1998, 1999}, 1998
	// Accept everything but the talkgroup; keep the password.
	answers := strings.Repeat("\n", 6) + "91\n" + strings.Repeat("\n", 4) + "n\n\n"
	w, out := script(answers)
	res, err := Run(w, start, h, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(res.Changes) != 1 || res.Changes[0] != (config.KV{Key: "talkgroup.tg", Value: "91"}) || res.Secret != "" {
		t.Errorf("changes %v secret %q\n%s", res.Changes, res.Secret, out)
	}
}

// A bridge.yaml from a version that allowed TS1 is moved to TS2, and the summary says so.
func TestConfigureMovesTS1ToTS2(t *testing.T) {
	start, err := config.Parse(examples.Bridge)
	if err != nil {
		t.Fatal(err)
	}
	start.Talkgroup.Slot = 1
	h := hints
	h.LocalNodes, h.OwnPrivate = []int{1998, 1999}, 1998
	w, out := script(strings.Repeat("\n", 11) + "n\n\n")
	res, err := Run(w, start, h, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(res.Changes) != 1 || res.Changes[0] != (config.KV{Key: "talkgroup.slot", Value: "2"}) {
		t.Errorf("changes %v\n%s", res.Changes, out)
	}
	if strings.Contains(out.String(), "Timeslot") || !strings.Contains(out.String(), "talkgroup.slot") {
		t.Errorf("asked for the slot, or did not show the change:\n%s", out)
	}
}

func TestLongRadioIDAsksSourceID(t *testing.T) {
	answers := "VE7CNC\n302712301\n99999999\n3027123\n\n\nhost\n62031\n91\n\n\n\n\n\n"
	w, out := script(answers, "x", "x")
	res, err := Run(w, config.Defaults(), hints, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if res.Cfg.Identity.SourceID != 3027123 || res.Cfg.Identity.Source() != 3027123 {
		t.Errorf("%+v\n%s", res.Cfg.Identity, out)
	}
}

func TestDeclineAborts(t *testing.T) {
	start, _ := config.Parse(examples.Bridge)
	h := hints
	h.LocalNodes, h.OwnPrivate = []int{1998, 1999}, 1998
	w, _ := script(strings.Repeat("\n", 6) + "91\n" + strings.Repeat("\n", 4) + "n\nn\n")
	if _, err := Run(w, start, h, false); !errors.Is(err, ErrAborted) {
		t.Errorf("got %v", err)
	}
}
