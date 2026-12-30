package main

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/web"
)

const guideURL = "https://github.com/bctrbo/trbo-bridge/blob/main/docs/user-guide.md"

// boxLine is one line of a box. style is "", "bold", "ok", "warn" or "link".
type boxLine struct {
	text, style string
}

var ansiStyle = map[string]string{"bold": "\x1b[1m", "ok": "\x1b[1;32m", "warn": "\x1b[1;33m", "link": "\x1b[1;36m"}

// box draws lines in a rounded box, as wide as the longest line. With ansi,
// styled lines are coloured; the padding is worked out on the plain text.
func box(lines []boxLine, ansi bool) string {
	w := 0
	for _, l := range lines {
		w = max(w, utf8.RuneCountInString(l.text))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "╭%s╮\n", strings.Repeat("─", w+4))
	for _, l := range lines {
		t := l.text
		if s := ansiStyle[l.style]; ansi && s != "" && t != "" {
			t = s + t + "\x1b[0m"
		}
		fmt.Fprintf(&b, "│  %s%s  │\n", t, strings.Repeat(" ", w-utf8.RuneCountInString(l.text)))
	}
	fmt.Fprintf(&b, "╰%s╯", strings.Repeat("─", w+4))
	return b.String()
}

// useANSI: colour only on a terminal, and never with NO_COLOR or TERM=dumb.
func useANSI() bool {
	return term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// welcome is shown before the first-install questions.
func welcome() string {
	return box([]boxLine{
		{"trbo-bridge setup", "bold"},
		{"Links an AllStarLink node to one DMR talkgroup.", ""},
		{"", ""},
		{"Have your DMR network registration at hand:", ""},
		{"  radio ID, server address and port, password and talkgroup (on TS2).", ""},
		{"", ""},
		{"Press Enter to accept a [default]. Nothing is saved until you confirm", ""},
		{"the summary at the end, and Ctrl-C cancels without changing anything.", ""},
	}, useANSI())
}

// webAddrs is how a browser can reach this node's asl-web-ui.
type webAddrs struct {
	IPs        []string // global IPv4 addresses, e.g. 192.168.0.105
	Names      []string // host names in the certificate Apache serves
	SelfSigned bool     // so browsers will warn the first time
}

// localWebAddrs finds this node's addresses and the names in its web
// certificate. Anything it cannot find is left out.
func localWebAddrs() webAddrs {
	var a webAddrs
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		if n := i.Name; strings.HasPrefix(n, "docker") || strings.HasPrefix(n, "veth") ||
			strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "virbr") {
			continue
		}
		addrs, _ := i.Addrs()
		for _, ad := range addrs {
			if ipn, ok := ad.(*net.IPNet); ok && ipn.IP.To4() != nil && ipn.IP.IsGlobalUnicast() {
				a.IPs = append(a.IPs, ipn.IP.String())
			}
		}
	}
	// Only to read the names in the local certificate: nothing is sent.
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", "localhost:443",
		&tls.Config{InsecureSkipVerify: true}) //nolint:gosec // reading our own node's certificate
	if err == nil {
		if cs := conn.ConnectionState().PeerCertificates; len(cs) > 0 {
			c := cs[0]
			for _, n := range c.DNSNames {
				if strings.Contains(n, ".") && !strings.Contains(n, "*") && len(a.Names) < 2 {
					a.Names = append(a.Names, n)
				}
			}
			// Not CheckSignatureFrom: it refuses a leaf that isn't marked as a CA,
			// which is what the ASL3 appliance's own certificate is.
			a.SelfSigned = bytes.Equal(c.RawIssuer, c.RawSubject) &&
				c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil
		}
		conn.Close()
	}
	return a
}

// webURLs lists the page's addresses: by IP first (always works on the LAN),
// then by the certificate's names.
func webURLs(a webAddrs) []string {
	var us []string
	for _, h := range append(append([]string{}, a.IPs...), a.Names...) {
		us = append(us, "https://"+h+web.Prefix)
	}
	return us
}

// nextSteps is the box that ends a successful install.
func nextSteps(c config.Config, a webAddrs, warnings []string, ansi bool) string {
	var ls []boxLine
	if len(warnings) == 0 {
		ls = append(ls, boxLine{"✔ trbo-bridge is installed and running", "ok"})
	} else {
		ls = append(ls, boxLine{"! trbo-bridge is installed, but check the warnings above", "warn"})
	}
	ls = append(ls,
		boxLine{fmt.Sprintf("  Bridge node %d ⇄ radio node %d", c.ASL.PrivateNode, c.ASL.RadioNode), ""},
		boxLine{fmt.Sprintf("  TG %d, slot %d on %s", c.Talkgroup.TG, c.Talkgroup.Slot, c.Server.Address), ""},
		boxLine{"", ""},
		boxLine{"Web page", "bold"},
	)
	us := webURLs(a)
	if len(us) == 0 {
		us = []string{"https://<this node's address>" + web.Prefix}
	}
	for _, u := range us {
		ls = append(ls, boxLine{"  " + u, "link"})
	}
	ls = append(ls, boxLine{"  Log in to asl-web-ui first, with your asl-web-ui account.", ""})
	if a.SelfSigned {
		ls = append(ls, boxLine{"  Your browser will warn about the node's own (self-signed)", ""},
			boxLine{"  certificate the first time: that is expected.", ""})
	}
	ls = append(ls,
		boxLine{"", ""},
		boxLine{"Next steps", "bold"},
		boxLine{"  1. Open the web page: status, talkgroup, audio, settings and logs.", ""},
		boxLine{fmt.Sprintf("  2. Test both ways: talk on the analog side and listen on TG %d,", c.Talkgroup.TG), ""},
		boxLine{"     then call TG " + fmt.Sprint(c.Talkgroup.TG) + " from a DMR radio and listen on the analog side.", ""},
		boxLine{"  3. If something isn't right: sudo trbo-bridge doctor", ""},
		boxLine{"", ""},
		boxLine{"User guide", "bold"},
		boxLine{"  " + guideURL, "link"},
	)
	return box(ls, ansi)
}
