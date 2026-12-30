// Package wizard asks a trustee for the bridge settings, one question at a
// time, checking each answer as it is given. It is used by `install` (no
// bridge.yaml yet) and `configure` (change an existing one). Audio levels are
// not asked: the defaults were set by ear in M0, and `set --live` tunes them.
package wizard

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

// IO is where questions go and answers come from.
type IO struct {
	In           *bufio.Reader
	Out          io.Writer
	ReadPassword func() (string, error) // hidden input; tests pass a plain reader
}

// Hints are facts about the machine that make good defaults.
type Hints struct {
	LocalNodes  []int              // nodes defined on this ASL server
	OwnPrivate  int                // our private node if already installed (allowed to "exist")
	SerialPorts []string           // /dev/ttyUSB* found: a DV3000 may be attached
	Resolve     func(string) error // DNS check for server.address
}

// Result is what the wizard collected.
type Result struct {
	Cfg     config.Config
	Changes []config.KV // keys whose value changed (fresh: every key asked)
	Secret  string      // new server password, or "" if unchanged
}

// ErrAborted is returned when the user declines the summary.
var ErrAborted = errors.New("cancelled: nothing was changed")

type field struct {
	key, label, help string
	when             func(*config.Config) bool // nil: always ask
	get              func(*config.Config) string
	set              func(*config.Config, string) error
	yaml             func(*config.Config) string
	def              func(*config.Config, Hints) string // default when the current value is empty/zero
	check            func(*config.Config, Hints) error  // extra check beyond Validate
}

func intField(key, label, help string, p func(*config.Config) *int) field {
	return field{key: key, label: label, help: help,
		get: func(c *config.Config) string {
			if *p(c) == 0 {
				return ""
			}
			return strconv.Itoa(*p(c))
		},
		set: func(c *config.Config, s string) error {
			n, err := strconv.Atoi(s)
			if err != nil {
				return fmt.Errorf("enter a number")
			}
			*p(c) = n
			return nil
		},
		yaml: func(c *config.Config) string { return strconv.Itoa(*p(c)) },
	}
}

func int64Field(key, label, help string, p func(*config.Config) *int64) field {
	return field{key: key, label: label, help: help,
		get: func(c *config.Config) string {
			if *p(c) == 0 {
				return ""
			}
			return strconv.FormatInt(*p(c), 10)
		},
		set: func(c *config.Config, s string) error {
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return fmt.Errorf("enter a number")
			}
			*p(c) = n
			return nil
		},
		yaml: func(c *config.Config) string { return strconv.FormatInt(*p(c), 10) },
	}
}

func textField(key, label, help string, upper bool, p func(*config.Config) *string) field {
	return field{key: key, label: label, help: help,
		get: func(c *config.Config) string { return *p(c) },
		set: func(c *config.Config, s string) error {
			if upper {
				s = strings.ToUpper(s)
			}
			*p(c) = s
			return nil
		},
		yaml: func(c *config.Config) string { return config.Quote(*p(c)) },
	}
}

func fields() []field {
	fs := []field{
		textField("identity.callsign", "Callsign", "The callsign this bridge (repeater) is registered to.", true,
			func(c *config.Config) *string { return &c.Identity.Callsign }),
		int64Field("identity.radio_id", "Radio ID",
			"The ID registered for this bridge on radioid.net and with your DMR network (BC-TRBO: the \"Radio ID\" in Trestle).\n"+
				"The bridge logs in with it, and calls from the analog side show it as their source.",
			func(c *config.Config) *int64 { return &c.Identity.RadioID }),
	}
	src := int64Field("identity.source_id", "Source ID for analog calls",
		"That radio ID is longer than a DMR source ID can be (max 16777215), e.g. a 9-digit ID + SSID.\n"+
			"Enter the 7-digit DMR ID that calls from the analog side should show.",
		func(c *config.Config) *int64 { return &c.Identity.SourceID })
	src.when = func(c *config.Config) bool { return c.Identity.RadioID > config.MaxDMRID }
	fs = append(fs, src,
		textField("identity.location", "Location", "Where the bridge is, as shown to the network (e.g. \"Mt Seymour, BC\").", false,
			func(c *config.Config) *string { return &c.Identity.Location }),
		textField("identity.description", "Description", "A short description (e.g. \"WARA 6m bridge\").", false,
			func(c *config.Config) *string { return &c.Identity.Description }),
	)
	addr := textField("server.address", "DMR server address", "The HBP/MMDVM server (BC-TRBO: the \"Master address\" in Trestle).", false,
		func(c *config.Config) *string { return &c.Server.Address })
	addr.check = func(c *config.Config, h Hints) error {
		if h.Resolve == nil {
			return nil
		}
		if err := h.Resolve(c.Server.Address); err != nil {
			return fmt.Errorf("%s does not resolve: %v", c.Server.Address, err)
		}
		return nil
	}
	fs = append(fs, addr,
		intField("server.port", "DMR server UDP port", "The server's port for this bridge (BC-TRBO: \"Master UDP port\").",
			func(c *config.Config) *int { return &c.Server.Port }),
		intField("talkgroup.tg", "Talkgroup", "The one network talkgroup this bridge carries. Lock the bridge to the same\n"+
			"talkgroup, on TS2, on the server: the bridge relays whatever the server sends it.\n"+
			"(The bridge always uses TS2; on BC-TRBO, radios can still use the talkgroup on TS1.)",
			func(c *config.Config) *int { return &c.Talkgroup.TG }),
		intField("talkgroup.color_code", "Colour code", "",
			func(c *config.Config) *int { return &c.Talkgroup.ColorCode }),
		intField("talkgroup.min_tx_ms", "Hang time on the DMR side (ms)", "Minimum DMR transmission after the analog side unkeys.",
			func(c *config.Config) *int { return &c.Talkgroup.MinTxMS }),
	)
	radio := intField("asl.radio_node", "Your ASL radio node", "The ASL node of the repeater or simplex radio this bridge links to.\n"+
		"trbo-bridge never changes that node's settings.",
		func(c *config.Config) *int { return &c.ASL.RadioNode })
	radio.def = func(c *config.Config, h Hints) string {
		if len(h.LocalNodes) == 1 {
			return strconv.Itoa(h.LocalNodes[0])
		}
		return ""
	}
	radio.check = func(c *config.Config, h Hints) error {
		if len(h.LocalNodes) > 0 && !slices.Contains(h.LocalNodes, c.ASL.RadioNode) {
			return fmt.Errorf("node %d is not on this server (found: %s)", c.ASL.RadioNode, joinInts(h.LocalNodes))
		}
		return nil
	}
	priv := intField("asl.private_node", "Private node number for the bridge", "A node number not used on this server (private nodes: 1000–1999).",
		func(c *config.Config) *int { return &c.ASL.PrivateNode })
	priv.def = func(c *config.Config, h Hints) string { return strconv.Itoa(freeNode(c, h)) }
	priv.check = func(c *config.Config, h Hints) error {
		if c.ASL.PrivateNode != h.OwnPrivate && slices.Contains(h.LocalNodes, c.ASL.PrivateNode) {
			return fmt.Errorf("node %d already exists on this server", c.ASL.PrivateNode)
		}
		return nil
	}
	fs = append(fs, radio, priv)
	return fs
}

// freeNode suggests a private node: the current one if set and free, else
// the highest free number from 1998 down.
func freeNode(c *config.Config, h Hints) int {
	taken := func(n int) bool {
		return n == c.ASL.RadioNode || (n != h.OwnPrivate && slices.Contains(h.LocalNodes, n))
	}
	if c.ASL.PrivateNode != 0 && !taken(c.ASL.PrivateNode) {
		return c.ASL.PrivateNode
	}
	for n := 1998; n >= 1000; n-- {
		if !taken(n) {
			return n
		}
	}
	return 0
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

func (w IO) line(prompt string) (string, error) {
	fmt.Fprint(w.Out, prompt)
	s, err := w.In.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		return "", fmt.Errorf("input ended: %w", ErrAborted)
	}
	return strings.TrimSpace(s), nil
}

func (w IO) yesNo(prompt string, def bool) (bool, error) {
	hint := " [y/N] "
	if def {
		hint = " [Y/n] "
	}
	for {
		s, err := w.line(prompt + hint)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(s) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
	}
}

func keyErrors(c config.Config, key string) []string {
	var ve *config.ValidationError
	if err := c.Validate(); errors.As(err, &ve) {
		var msgs []string
		for _, f := range ve.Fields {
			if f.Key == key {
				msgs = append(msgs, f.Message)
			}
		}
		return msgs
	}
	return nil
}

// Run asks every question. fresh: a new install (every key is a change, the
// password is required). Otherwise start's values are the defaults and only
// changed keys are returned.
func Run(w IO, start config.Config, h Hints, fresh bool) (*Result, error) {
	c := start
	orig := start
	c.Talkgroup.Slot = config.Slot // not asked: the only one that works
	section := ""
	var asked []field
	for _, f := range fields() {
		if f.when != nil && !f.when(&c) {
			if f.key == "identity.source_id" {
				c.Identity.SourceID = 0 // not needed any more
			}
			continue
		}
		if s, _, _ := strings.Cut(f.key, "."); s != section {
			section = s
			fmt.Fprintf(w.Out, "\n── %s ──\n", map[string]string{"identity": "Identity", "server": "DMR server", "talkgroup": "Talkgroup", "asl": "AllStarLink"}[s])
		}
		if f.help != "" {
			fmt.Fprintf(w.Out, "%s\n", f.help)
		}
		for {
			def := f.get(&c)
			if def == "" && f.def != nil {
				def = f.def(&c, h)
			}
			prompt := f.label + ": "
			if def != "" {
				prompt = fmt.Sprintf("%s [%s]: ", f.label, def)
			}
			ans, err := w.line(prompt)
			if err != nil {
				return nil, err
			}
			if ans == "" {
				ans = def
			}
			if ans == "" && f.key != "identity.location" && f.key != "identity.description" {
				fmt.Fprintln(w.Out, "  (required)")
				continue
			}
			trial := c
			if err := f.set(&trial, ans); err != nil {
				fmt.Fprintf(w.Out, "  %v\n", err)
				continue
			}
			if msgs := keyErrors(trial, f.key); len(msgs) > 0 {
				fmt.Fprintf(w.Out, "  %s\n", strings.Join(msgs, "; "))
				continue
			}
			if f.check != nil {
				if err := f.check(&trial, h); err != nil {
					fmt.Fprintf(w.Out, "  %v\n", err)
					continue
				}
			}
			c = trial
			break
		}
		asked = append(asked, f)
	}

	// Vocoder: only worth asking if a USB serial device is present.
	if len(h.SerialPorts) > 0 {
		fmt.Fprintf(w.Out, "\n── Vocoder ──\nFound %s. The software vocoder (md380-emu) works well; a DV3000/ThumbDV is optional.\n",
			strings.Join(h.SerialPorts, ", "))
		use, err := w.yesNo("Use a DV3000/ThumbDV on "+h.SerialPorts[0]+"?", c.Vocoder.Type == "dv3000")
		if err != nil {
			return nil, err
		}
		if use {
			c.Vocoder.Type, c.Vocoder.DV3000.Device = "dv3000", h.SerialPorts[0]
		} else {
			c.Vocoder.Type = "emulator"
		}
	}

	res := &Result{Cfg: c}
	fmt.Fprintln(w.Out, "\n── Server password ──")
	needPw := fresh
	if !fresh {
		var err error
		if needPw, err = w.yesNo("Replace the server password?", false); err != nil {
			return nil, err
		}
	}
	if needPw {
		for {
			fmt.Fprint(w.Out, "Server password (not shown): ")
			p1, err := w.ReadPassword()
			fmt.Fprintln(w.Out)
			if err != nil {
				return nil, err
			}
			if err := config.ValidateSecret(p1); err != nil {
				fmt.Fprintf(w.Out, "  %v\n", err)
				continue
			}
			fmt.Fprint(w.Out, "Again: ")
			p2, err := w.ReadPassword()
			fmt.Fprintln(w.Out)
			if err != nil {
				return nil, err
			}
			if p1 != p2 {
				fmt.Fprintln(w.Out, "  the two entries differ; try again")
				continue
			}
			res.Secret = p1
			break
		}
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}

	// Changes, in question order.
	for _, f := range asked {
		if fresh || f.get(&c) != f.get(&orig) {
			res.Changes = append(res.Changes, config.KV{Key: f.key, Value: f.yaml(&c)})
		}
	}
	if c.Talkgroup.Slot != orig.Talkgroup.Slot {
		res.Changes = append(res.Changes, config.KV{Key: "talkgroup.slot", Value: strconv.Itoa(c.Talkgroup.Slot)})
	}
	if c.Identity.SourceID == 0 && orig.Identity.SourceID != 0 {
		res.Changes = append(res.Changes, config.KV{Key: "identity.source_id", Value: "0"})
	}
	if fresh || c.Vocoder != orig.Vocoder {
		res.Changes = append(res.Changes, config.KV{Key: "vocoder.type", Value: c.Vocoder.Type})
		if c.Vocoder.Type == "dv3000" {
			res.Changes = append(res.Changes, config.KV{Key: "vocoder.dv3000.device", Value: config.Quote(c.Vocoder.DV3000.Device)})
		}
	}

	if len(res.Changes) == 0 && res.Secret == "" {
		fmt.Fprintln(w.Out, "\nNothing changed.")
		return res, nil
	}
	fmt.Fprintln(w.Out, "\n── Summary ──")
	for _, kv := range res.Changes {
		fmt.Fprintf(w.Out, "  %-24s %s\n", kv.Key, strings.Trim(kv.Value, `"`))
	}
	if res.Secret != "" {
		fmt.Fprintf(w.Out, "  %-24s (new, stored with mode 600)\n", "server password")
	}
	ok, err := w.yesNo("\nSave and apply these settings?", true)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrAborted
	}
	return res, nil
}
