// Package health answers "is the bridge working?" for the status and doctor
// commands. It only reads: it never changes the machine.
package health

import (
	"context"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/abctl"
	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/logs"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/system"
	"github.com/bctrbo/trbo-bridge/internal/web"
)

// Probe holds what the checks read from.
type Probe struct {
	Ctx  context.Context
	Sys  *system.System
	Cfg  config.Config
	Pins fetch.Pins
	Arch string
	Root bool // running as root: asterisk -rx, state.json and the secret are readable
	// CheckASL checks asl-web-ui's login endpoint (web.CheckASL); nil skips it.
	CheckASL func(ctx context.Context) error
}

func (p *Probe) run(name string, args ...string) (string, error) {
	return p.Sys.Run.Run(p.Ctx, name, args...)
}

// Unit is one systemd unit's state.
type Unit struct {
	Name       string    `json:"name"`
	Active     string    `json:"active"` // active | inactive | failed | activating ...
	Since      time.Time `json:"since,omitzero"`
	Restarts   int       `json:"restarts"`
	ExitStatus int       `json:"exit_status"`
}

func (p *Probe) unit(name string) Unit {
	u := Unit{Name: name, Active: "unknown"}
	out, err := p.run("systemctl", "show", "-p", "ActiveState,ActiveEnterTimestamp,NRestarts,ExecMainStatus", name)
	if err != nil {
		return u
	}
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ActiveState":
			u.Active = v
		case "NRestarts":
			u.Restarts, _ = strconv.Atoi(v)
		case "ExecMainStatus":
			u.ExitStatus, _ = strconv.Atoi(v)
		case "ActiveEnterTimestamp":
			// "Sun 2026-12-13 15:49:13 MST"; parse the local wall time.
			if f := strings.Fields(v); len(f) >= 3 {
				if t, err := time.ParseInLocation("2006-01-02 15:04:05", f[1]+" "+f[2], time.Local); err == nil {
					u.Since = t
				}
			}
		}
	}
	return u
}

// Units lists our units in start order (md380-emu only when used).
func (p *Probe) Units() []Unit {
	var us []Unit
	for _, n := range render.Units {
		if n == render.SvcEmulator && p.Cfg.Vocoder.Type != "emulator" {
			continue
		}
		us = append(us, p.unit(n))
	}
	return us
}

// ASLState is the ASL side; nil fields mean "could not tell" (not root).
type ASLState struct {
	PrivateNode int   `json:"private_node"`
	RadioNode   int   `json:"radio_node"`
	Linked      *bool `json:"linked,omitempty"`
	RadioKeyed  *bool `json:"radio_signal,omitempty"`
}

func (p *Probe) asl() ASLState {
	a := ASLState{PrivateNode: p.Cfg.ASL.PrivateNode, RadioNode: p.Cfg.ASL.RadioNode}
	if !p.Root {
		return a
	}
	if out, err := p.run("asterisk", "-rx", fmt.Sprintf("rpt nodes %d", p.Cfg.ASL.PrivateNode)); err == nil {
		l := strings.Contains(out, strconv.Itoa(p.Cfg.ASL.RadioNode))
		a.Linked = &l
	}
	if out, err := p.run("asterisk", "-rx", fmt.Sprintf("rpt stats %d", p.Cfg.ASL.RadioNode)); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "Signal on input") {
				k := strings.HasSuffix(strings.TrimSpace(line), "YES")
				a.RadioKeyed = &k
			}
		}
	}
	return a
}

// Live is what the running Analog_Bridge reports.
type Live struct {
	TG       string               `json:"tg"`
	Slot     string               `json:"slot"`
	ToDMR    abctl.Shape          `json:"to_dmr"`
	ToAnalog abctl.Shape          `json:"to_analog"`
	Mute     string               `json:"mute"`
	Updated  time.Time            `json:"updated"`
	Unsaved  map[string][2]string `json:"unsaved,omitempty"` // key: [live, saved]
	Stale    bool                 `json:"stale,omitempty"`   // written before Analog_Bridge last started
}

func (p *Probe) live(abStart time.Time) *Live {
	in, err := abctl.ReadInfo(p.Sys.P(abctl.InfoPath(render.FixedPorts.USRPToASL)))
	if err != nil {
		return nil
	}
	l := &Live{TG: in.Digital.TG, Slot: in.Digital.TS, ToDMR: in.USRP.ToAMBE, ToAnalog: in.USRP.ToPCM,
		Mute: in.Mute, Updated: in.Modified, Unsaved: abctl.Drift(p.Cfg, in)}
	l.Stale = !abStart.IsZero() && in.Modified.Before(abStart.Add(-2*time.Second))
	return l
}

// Status is the whole picture, for `status` and the web UI.
type Status struct {
	Installed bool         `json:"installed"`
	Units     []Unit       `json:"services"`
	Server    ServerState  `json:"server"`
	Calls     logs.Summary `json:"calls"`
	Vocoder   VocoderState `json:"vocoder"`
	ASL       ASLState     `json:"asl"`
	Live      *Live        `json:"live,omitempty"`
}

type ServerState struct {
	Address string    `json:"address"`
	Port    int       `json:"port"`
	Login   string    `json:"login"`
	Since   time.Time `json:"since,omitzero"`
}

type VocoderState struct {
	Type      string `json:"type"`
	Listening bool   `json:"listening"`
}

// GetStatus collects the status.
func (p *Probe) GetStatus() Status {
	s := Status{Installed: p.Sys.Exists("/etc/systemd/system/" + render.SvcAnalog)}
	s.Units = p.Units()
	var abStart time.Time
	for _, u := range s.Units {
		if u.Name == render.SvcAnalog {
			abStart = u.Since
		}
	}
	dir := os.DirFS(p.Sys.P(logs.MMDVMDir))
	text := logs.ReadMMDVM(dir)
	// The login verdict resets at MMDVM_Bridge's own "is starting" line; calls
	// from before a restart are still worth showing.
	sum := logs.ParseMMDVM(text, time.Time{})
	recent := logs.ParseMMDVM(logs.RecentMMDVM(dir), time.Time{})
	sum.LastIn, sum.LastOut = recent.LastIn, recent.LastOut
	s.Calls = sum
	s.Server = ServerState{Address: p.Cfg.Server.Address, Port: p.Cfg.Server.Port, Login: sum.Login, Since: sum.LoginAt}
	s.Vocoder = VocoderState{Type: p.Cfg.Vocoder.Type}
	if p.Cfg.Vocoder.Type == "emulator" {
		out, _ := p.run("ss", "-Hlun")
		s.Vocoder.Listening = strings.Contains(out, fmt.Sprintf(":%d ", render.FixedPorts.Emulator))
	}
	s.ASL = p.asl()
	s.Live = p.live(abStart)
	return s
}

// Check is one doctor finding.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail | skip
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// exitReasons explains Analog_Bridge's fatal exit codes (M0).
var exitReasons = map[int]string{
	254: "its repeater ID equals its source ID",
	253: "it could not parse Analog_Bridge.ini (it logs nothing useful about this)",
	252: "the DV3000 was not found and software fallback is off",
}

// Doctor runs every check.
func (p *Probe) Doctor(secretErr error) []Check {
	var cs []Check
	add := func(name, status, detail, fix string) { cs = append(cs, Check{name, status, detail, fix}) }
	needRoot := func(name string) { add(name, "skip", "needs root", "run `sudo trbo-bridge doctor`") }

	if err := p.Cfg.Validate(); err != nil {
		add("config", "fail", err.Error(), "fix bridge.yaml, then `trbo-bridge apply`")
	} else {
		add("config", "ok", "bridge.yaml is valid", "")
	}

	switch {
	case !p.Root:
		needRoot("server password")
	case secretErr != nil:
		add("server password", "fail", secretErr.Error(), "rerun `sudo trbo-bridge install` to enter it")
	default:
		if st, err := os.Stat(p.Sys.P(p.Cfg.Server.PasswordFile)); err == nil && st.Mode().Perm() != 0o600 {
			add("server password", "warn", fmt.Sprintf("%s has mode %o", p.Cfg.Server.PasswordFile, st.Mode().Perm()), "chmod 600 "+p.Cfg.Server.PasswordFile)
		} else {
			add("server password", "ok", "present, mode 600", "")
		}
	}

	// Pinned binaries.
	if files, deb, err := p.Pins.ForArch(p.Arch); err != nil {
		add("binaries", "fail", err.Error(), "")
	} else {
		var bad []string
		for _, f := range files {
			if h, _ := p.Sys.HashFile(f.Install); h != f.SHA256 {
				bad = append(bad, f.Install)
			}
		}
		if p.Cfg.Vocoder.Type == "emulator" {
			for c, sum := range deb.Contents {
				if h, _ := p.Sys.HashFile(path.Join("/opt/md380-emu", path.Base(c))); h != sum {
					bad = append(bad, "/opt/md380-emu/"+path.Base(c))
				}
			}
		}
		if len(bad) > 0 {
			add("binaries", "fail", "missing or not the pinned version: "+strings.Join(bad, ", "), "`sudo trbo-bridge install`")
		} else {
			add("binaries", "ok", "pinned DVSwitch binaries and md380-emu", "")
		}
	}

	// Rendered files match bridge.yaml.
	if !p.Root {
		needRoot("configuration files")
	} else if secret, err := config.ReadSecret(p.Sys.P(p.Cfg.Server.PasswordFile)); err == nil {
		if files, err := render.Render(p.Cfg, secret, p.Pins); err == nil {
			var drift []string
			for _, f := range files {
				if h, _ := p.Sys.HashFile(f.Path); h != f.SHA256() {
					drift = append(drift, f.Path)
				}
			}
			if len(drift) > 0 {
				add("configuration files", "warn", "differ from bridge.yaml: "+strings.Join(drift, ", "), "`sudo trbo-bridge apply`")
			} else {
				add("configuration files", "ok", "match bridge.yaml", "")
			}
		}
	}

	// chan_usrp.
	if !p.Root {
		needRoot("chan_usrp")
	} else if out, err := p.run("asterisk", "-rx", "module show like chan_usrp"); err != nil {
		add("chan_usrp", "fail", "cannot ask Asterisk: "+err.Error(), "is asterisk running?")
	} else if !strings.Contains(out, "chan_usrp.so") {
		add("chan_usrp", "fail", "chan_usrp.so is not loaded", "`sudo trbo-bridge install` (it restores the modules.conf line), then restart asterisk")
	} else {
		add("chan_usrp", "ok", "loaded", "")
	}

	// Services.
	for _, u := range p.Units() {
		switch {
		case u.Active == "active":
			add(u.Name, "ok", "running", "")
		case u.Name == render.SvcAnalog && exitReasons[u.ExitStatus] != "":
			add(u.Name, "fail", fmt.Sprintf("stopped with exit %d: %s", u.ExitStatus, exitReasons[u.ExitStatus]),
				"fix bridge.yaml, then `sudo trbo-bridge apply`")
		default:
			add(u.Name, "fail", u.Active, "journalctl -u "+u.Name)
		}
	}

	// Firewall.
	if !p.Root {
		needRoot("firewall")
	} else if _, err := p.run("nft", "list", "table", "inet", "trbo_bridge"); err != nil {
		add("firewall", "warn", "nftables table inet trbo_bridge is missing: the bridge's internal ports are reachable from the network",
			"systemctl restart "+render.SvcFirewall)
	} else {
		add("firewall", "ok", "internal ports closed to the network", "")
	}

	st := p.GetStatus()
	if p.Cfg.Vocoder.Type == "emulator" {
		if st.Vocoder.Listening {
			add("vocoder", "ok", "md380-emu listening on UDP 2470", "")
		} else {
			add("vocoder", "fail", "md380-emu is not listening on UDP 2470", "journalctl -u "+render.SvcEmulator)
		}
	}

	switch st.Server.Login {
	case logs.LoggedIn:
		add("server login", "ok", "logged in to "+p.Cfg.Server.Address, "")
	case logs.Rejected:
		add("server login", "fail", "the server rejected the login (wrong password or radio_id; the log does not say which)",
			"check identity.radio_id and the password registered with the server")
	case logs.NoReply:
		add("server login", "fail", fmt.Sprintf("no reply from %s:%d", p.Cfg.Server.Address, p.Cfg.Server.Port),
			"check server.address and server.port, and that UDP is not blocked")
	default:
		add("server login", "warn", "no verdict yet since MMDVM_Bridge started", "wait 30 s, or up to 2 minutes for a timeout")
	}

	switch {
	case st.ASL.Linked == nil:
		needRoot("asl link")
	case *st.ASL.Linked:
		add("asl link", "ok", fmt.Sprintf("node %d linked to %d", p.Cfg.ASL.PrivateNode, p.Cfg.ASL.RadioNode), "")
	default:
		add("asl link", "warn", fmt.Sprintf("node %d is not linked to %d", p.Cfg.ASL.PrivateNode, p.Cfg.ASL.RadioNode),
			fmt.Sprintf("sudo asterisk -rx \"rpt cmd %d ilink 13 %d\"", p.Cfg.ASL.PrivateNode, p.Cfg.ASL.RadioNode))
	}
	if st.ASL.RadioKeyed != nil && *st.ASL.RadioKeyed {
		add("radio COS", "warn", fmt.Sprintf("radio node %d has a signal on its input right now", p.Cfg.ASL.RadioNode),
			"if it persists, COS is stuck or floating (radio off, COR unwired, wrong carrierfrom): it will be sent to the talkgroup")
	}

	if in := st.Calls.LastIn; in != nil && (in.TG != int64(p.Cfg.Talkgroup.TG) || in.Slot != p.Cfg.Talkgroup.Slot) {
		add("talkgroup lock", "warn", fmt.Sprintf("the server sent TG %d TS%d (last call, %s); this bridge is for TG %d TS%d, and relays whatever it is sent",
			in.TG, in.Slot, in.Start.Local().Format("15:04"), p.Cfg.Talkgroup.TG, p.Cfg.Talkgroup.Slot),
			"lock this peer to one talkgroup on the server (BC-TRBO: Trestle)")
	}

	switch l := st.Live; {
	case l == nil:
		add("analog_bridge status", "warn", "no "+abctl.InfoPath(render.FixedPorts.USRPToASL), "systemctl restart "+render.SvcAnalog)
	case l.Stale:
		add("analog_bridge status", "warn", "status file is older than Analog_Bridge's last start (owned by another user?)",
			"sudo rm "+abctl.InfoPath(render.FixedPorts.USRPToASL)+"; sudo systemctl restart "+render.SvcAnalog)
	case len(l.Unsaved) > 0:
		var ks []string
		for k, v := range l.Unsaved {
			ks = append(ks, fmt.Sprintf("%s live %s, saved %s", k, v[0], v[1]))
		}
		add("analog_bridge status", "warn", "unsaved live changes: "+strings.Join(ks, "; "),
			"`trbo-bridge set key=value --live --save` to keep them, or restart Analog_Bridge to drop them")
	default:
		add("analog_bridge status", "ok", "running settings match bridge.yaml", "")
	}

	// The web page (SPEC §8).
	switch {
	case !p.Root:
		needRoot("web page")
	case !p.Sys.Exists(render.ApacheEnabled):
		add("web page", "fail", "not enabled in Apache", "`sudo trbo-bridge apply`")
	case p.unit("apache2").Active != "active":
		add("web page", "fail", "Apache is not running: the page, asl-web-ui and allmon3 are all down",
			"sudo systemctl restart apache2; journalctl -u apache2 says why it stopped (an Apache upgrade without a restart can do it)")
	case !p.Sys.Exists(render.WebSocket):
		add("web page", "fail", "trbo-bridge serve is not listening on "+render.WebSocket, "journalctl -u "+render.SvcWeb)
	default:
		if p.CheckASL == nil {
			break
		}
		if err := p.CheckASL(p.Ctx); err != nil {
			add("web page", "fail", "cannot check asl-web-ui logins: "+err.Error()+". The page refuses everyone until this is fixed",
				"systemctl status asl-web-ui; if asl-web-ui was upgraded, its login API may have changed: check for a trbo-bridge update")
		} else {
			add("web page", "ok", "https://<this host>"+web.Prefix+" (asl-web-ui login)", "")
		}
	}

	if out, _ := p.run("timedatectl", "show", "-p", "NTPSynchronized", "--value"); strings.TrimSpace(out) != "yes" {
		add("clock", "warn", "not NTP-synchronised", "check systemd-timesyncd's server (timedatectl timesync-status)")
	}
	return cs
}

// Installed reports whether state.json exists (root only).
func Installed(s *system.System) bool { return s.Exists(state.Path) }
