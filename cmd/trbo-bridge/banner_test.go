package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

func testConfig() config.Config {
	c := config.Defaults()
	c.ASL.RadioNode, c.Talkgroup.TG, c.Server.Address = 1999, 8772, "ng1.bctrbo.net"
	return c
}

// Every line of a box is the same width, so its right edge is straight.
func checkBox(t *testing.T, s string) {
	t.Helper()
	lines := strings.Split(s, "\n")
	w := utf8.RuneCountInString(lines[0])
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n != w {
			t.Errorf("line %d is %d wide, want %d: %q", i, n, w, l)
		}
	}
	if !strings.HasPrefix(lines[0], "╭") || !strings.HasPrefix(lines[len(lines)-1], "╰") {
		t.Errorf("not a box:\n%s", s)
	}
}

func TestNextSteps(t *testing.T) {
	a := webAddrs{IPs: []string{"192.0.2.5"}, Names: []string{"node.local"}, SelfSigned: true}
	s := nextSteps(testConfig(), a, nil, false)
	checkBox(t, s)
	for _, want := range []string{"installed and running", "https://192.0.2.5/asl-web-ui/trbo-bridge/",
		"https://node.local/asl-web-ui/trbo-bridge/", "Bridge node 1998 ⇄ radio node 1999", "TG 8772, slot 2 on ng1.bctrbo.net",
		"self-signed", "sudo trbo-bridge doctor", guideURL} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q:\n%s", want, s)
		}
	}
	if strings.Index(s, "192.0.2.5") > strings.Index(s, "node.local") {
		t.Error("the IP address should come first")
	}

	s = nextSteps(testConfig(), webAddrs{}, []string{"not logged in"}, true)
	if !strings.Contains(s, "check the warnings above") || !strings.Contains(s, "<this node's address>") {
		t.Errorf("warning or fallback address missing:\n%s", s)
	}
	if strings.Contains(s, "self-signed") {
		t.Error("self-signed note without a self-signed certificate")
	}
	plain := strings.NewReplacer("\x1b[1m", "", "\x1b[1;32m", "", "\x1b[1;33m", "", "\x1b[1;36m", "", "\x1b[0m", "").Replace(s)
	checkBox(t, plain) // colour does not move the right edge
}

// Both boxes fit an 80-column terminal (with a typical LAN address).
func TestBoxesFit80(t *testing.T) {
	a := webAddrs{IPs: []string{"192.168.100.200"}, Names: []string{"node.local"}, SelfSigned: true}
	for _, s := range []string{welcome(), nextSteps(testConfig(), a, nil, false)} {
		if w := utf8.RuneCountInString(strings.SplitN(s, "\n", 2)[0]); w > 80 {
			t.Errorf("box is %d wide", w)
		}
	}
}

func TestWelcome(t *testing.T) {
	checkBox(t, welcome())
}
