package steps

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/abctl"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/logs"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/system"
)

// Paths on the target that the steps use.
const (
	ModulesConfPath = "/etc/asterisk/modules.conf"
	RptInclude      = "/etc/asterisk/custom/rpt/trbo-bridge.conf"
	MD380Dir        = "/opt/md380-emu"
	CacheDir        = "/var/cache/trbo-bridge"
)

// ---------------------------------------------------------------- preflight

// Preflight checks the machine. Hard problems stop the install; soft ones
// (NTP, a keyed radio node) become warnings.
func Preflight() Step {
	return Step{Name: "preflight", Check: func(e *Env) (bool, string, error) {
		osr, err := e.Sys.ReadFile("/etc/os-release")
		if err != nil {
			return false, "", fmt.Errorf("cannot read /etc/os-release: %w", err)
		}
		e.Codename = osReleaseValue(string(osr), "VERSION_CODENAME")
		// Debian 13 or newer: asl-web-ui, which the web page needs, is published for trixie only (§2).
		if v, _ := strconv.Atoi(osReleaseValue(string(osr), "VERSION_ID")); osReleaseValue(string(osr), "ID") != "debian" || v < 13 {
			return false, "", fmt.Errorf("%s is not supported: trbo-bridge needs Debian 13 (trixie) or newer, "+
				"because asl-web-ui is only published for it. ASL documents upgrading an ASL3 node from Debian 12",
				osReleaseValue(string(osr), "PRETTY_NAME"))
		}
		if e.Arch != "amd64" && e.Arch != "arm64" {
			return false, "", fmt.Errorf("architecture %s is not supported (amd64 or arm64)", e.Arch)
		}
		if out, err := e.run("dpkg", "--print-architecture"); err != nil || strings.TrimSpace(out) != e.Arch {
			return false, "", fmt.Errorf("this binary is for %s but dpkg reports %q", e.Arch, strings.TrimSpace(out))
		}
		if !pkgInstalled(e, "asl3") {
			return false, "", fmt.Errorf("ASL3 is not installed (package asl3); install ASL3 first")
		}
		// The web page lives inside asl-web-ui (its login, Apache, HTTPS): a prerequisite. §8.
		if !pkgInstalled(e, "asl-web-ui") {
			return false, "", fmt.Errorf("asl-web-ui is not installed. trbo-bridge's web page uses its login and HTTPS: " +
				"`sudo apt install asl-web-ui` (it is part of the standard ASL3 install), then rerun this")
		}
		if out, _ := e.run("systemctl", "is-active", "apache2"); strings.TrimSpace(out) != "active" {
			return false, "", fmt.Errorf("apache2 is not running (asl-web-ui needs it): `sudo systemctl enable --now apache2`")
		}
		if out, _ := e.run("systemctl", "is-active", "asterisk"); strings.TrimSpace(out) != "active" {
			return false, "", fmt.Errorf("asterisk is not running")
		}
		if !e.Sys.Exists(ModulesConfPath) {
			return false, "", fmt.Errorf("%s not found", ModulesConfPath)
		}
		nodes, err := e.run("asterisk", "-rx", "rpt localnodes")
		if err != nil {
			return false, "", fmt.Errorf("cannot list ASL nodes: %w", err)
		}
		local := nodeSet(nodes)
		radio := strconv.Itoa(e.Cfg.ASL.RadioNode)
		priv := strconv.Itoa(e.Cfg.ASL.PrivateNode)
		if !local[radio] {
			return false, "", fmt.Errorf("radio node %s is not defined on this server (asl.radio_node)", radio)
		}
		if _, ours := e.State.Files[RptInclude]; local[priv] && !ours {
			return false, "", fmt.Errorf("node %s already exists on this server; choose a free asl.private_node", priv)
		}
		if e.Cfg.Vocoder.Type == "dv3000" && !e.Sys.Exists(e.Cfg.Vocoder.DV3000.Device) {
			return false, "", fmt.Errorf("vocoder.dv3000.device %s not found", e.Cfg.Vocoder.DV3000.Device)
		}

		// Soft checks.
		if out, _ := e.run("timedatectl", "show", "-p", "NTPSynchronized", "--value"); strings.TrimSpace(out) != "yes" {
			e.warn("system clock is not NTP-synchronised")
		}
		if stats, err := e.run("asterisk", "-rx", "rpt stats "+radio); err == nil && signalOnInput(stats) {
			e.warn("radio node %s reports a signal on its input right now. If that persists, its COS is stuck or floating "+
				"(radio off or COR unwired) and the bridge will send it to the talkgroup. Check carrierfrom in simpleusb.conf", radio)
		}
		return true, fmt.Sprintf("Debian %s %s, ASL3, radio node %s, bridge node %s", e.Codename, e.Arch, radio, priv), nil
	}}
}

func osReleaseValue(osr, key string) string {
	for _, line := range strings.Split(osr, "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

// LocalNodes parses `asterisk -rx "rpt localnodes"`.
func LocalNodes(out string) []int {
	var ns []int
	for n := range nodeSet(out) {
		i, _ := strconv.Atoi(n)
		ns = append(ns, i)
	}
	sort.Ints(ns)
	return ns
}

var nodeLine = regexp.MustCompile(`^\s*(\d{4,})\s*$`)

func nodeSet(out string) map[string]bool {
	m := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if sm := nodeLine.FindStringSubmatch(line); sm != nil {
			m[sm[1]] = true
		}
	}
	return m
}

func signalOnInput(stats string) bool {
	for _, line := range strings.Split(stats, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "Signal on input") {
			return strings.HasSuffix(strings.TrimSpace(line), "YES")
		}
	}
	return false
}

func pkgInstalled(e *Env, pkg string) bool {
	out, err := e.run("dpkg-query", "-W", "-f=${Status}", pkg)
	return err == nil && strings.TrimSpace(out) == "install ok installed"
}

// ---------------------------------------------------------------- packages

func (e *Env) packages() []string {
	// libasound2t64: trixie's name for ALSA (bookworm's libasound2; same soname).
	return []string{"libsndfile1", "libasound2t64", "nftables"}
}

// Packages installs the libraries Analog_Bridge links against, and nftables.
func Packages() Step {
	missing := func(e *Env) []string {
		var m []string
		for _, p := range e.packages() {
			if !pkgInstalled(e, p) {
				m = append(m, p)
			}
		}
		return m
	}
	return Step{
		Name: "packages",
		Check: func(e *Env) (bool, string, error) {
			m := missing(e)
			if len(m) == 0 {
				return true, strings.Join(e.packages(), ", "), nil
			}
			return false, "missing: " + strings.Join(m, ", "), nil
		},
		Apply: func(e *Env) error {
			m := missing(e)
			args := append([]string{"DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", "--no-install-recommends"}, m...)
			if _, err := e.run("env", args...); err != nil {
				e.logf("apt-get install failed; updating package lists and retrying")
				if _, err := e.run("env", "DEBIAN_FRONTEND=noninteractive", "apt-get", "update"); err != nil {
					return err
				}
				if _, err := e.run("env", args...); err != nil {
					return err
				}
			}
			for _, p := range m {
				e.State.AddPackage(p)
			}
			return nil
		},
	}
}

// ---------------------------------------------------------------- binaries

// Binaries fetches Analog_Bridge and MMDVM_Bridge, pinned. A binary an
// earlier version installed there and no longer pins is given back: the
// original restored if there was one, else removed (RemoteCommand, which
// was pinned until 2026-12).
func Binaries() Step {
	return Step{
		Name: "binaries",
		Check: func(e *Env) (bool, string, error) {
			files, _, err := e.Pins.ForArch(e.Arch)
			if err != nil {
				return false, "", err
			}
			var stale []string
			for _, f := range files {
				h, err := e.Sys.HashFile(f.Install)
				if err != nil {
					return false, "", err
				}
				if h != f.SHA256 {
					stale = append(stale, f.Install)
				}
			}
			old := e.unpinnedBinaries(files)
			if len(stale) == 0 && len(old) == 0 {
				return true, fmt.Sprintf("%d pinned DVSwitch binaries", len(files)), nil
			}
			var todo []string
			if len(stale) > 0 {
				todo = append(todo, "to fetch: "+strings.Join(stale, ", "))
			}
			if len(old) > 0 {
				todo = append(todo, "no longer used: "+strings.Join(old, ", "))
			}
			return false, strings.Join(todo, "; "), nil
		},
		Apply: func(e *Env) error {
			files, _, err := e.Pins.ForArch(e.Arch)
			if err != nil {
				return err
			}
			for _, f := range files {
				if h, _ := e.Sys.HashFile(f.Install); h == f.SHA256 {
					continue
				}
				e.logf("fetching %s", f.Path)
				data, err := e.Download.Get(e.Ctx, e.Pins.URL(f), f.SHA256)
				if err != nil {
					return err
				}
				if err := e.writeOwned(f.Install, data, 0o755, "root:root", "binary"); err != nil {
					return err
				}
				if f.Repo == "analog_bridge" {
					e.markRestart(render.SvcAnalog)
				} else {
					e.markRestart(render.SvcMMDVM)
				}
			}
			for _, p := range e.unpinnedBinaries(files) {
				if _, err := e.release(p); err != nil {
					return err
				}
				e.logf("removed %s (no longer used)", p)
			}
			return nil
		},
	}
}

// Program installs this binary as render.Program, so the web unit (and
// trustees) have a fixed path. A new version restarts the web unit.
func Program() Step {
	return Step{
		Name: "program",
		Check: func(e *Env) (bool, string, error) {
			if e.Self == nil {
				return true, "not replaced (no binary given)", nil
			}
			self, err := e.Self()
			if err != nil {
				return false, "", err
			}
			if h, _ := e.Sys.HashFile(render.Program); h == system.HashBytes(self) {
				return true, render.Program + " " + e.Version, nil
			}
			return false, "to install: " + render.Program, nil
		},
		Apply: func(e *Env) error {
			self, err := e.Self()
			if err != nil {
				return err
			}
			if err := e.writeOwned(render.Program, self, 0o755, "root:root", "binary"); err != nil {
				return err
			}
			e.markRestart(render.SvcWeb)
			return nil
		},
	}
}

// writeOwned writes a file trbo-bridge owns, backing up anything foreign
// that was there and recording it in state.
// unpinnedBinaries lists binaries trbo-bridge installed in the DVSwitch
// directories that are not pinned for this arch any more.
func (e *Env) unpinnedBinaries(pinned []fetch.File) []string {
	dirs, keep := map[string]bool{}, map[string]bool{}
	for _, f := range e.Pins.Files {
		dirs[path.Dir(f.Install)] = true
	}
	for _, f := range pinned {
		keep[f.Install] = true
	}
	var out []string
	for p, rec := range e.State.Files {
		if rec.Kind == "binary" && dirs[path.Dir(p)] && !keep[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// release gives back a file trbo-bridge wrote (not an edited one): the
// original is restored if there was one, else the file is removed. Its state
// record goes. restored reports which.
func (e *Env) release(p string) (restored bool, err error) {
	f := e.State.Files[p]
	if f.Backup != "" {
		data, err := e.Sys.ReadFile(f.Backup)
		if err != nil {
			return false, fmt.Errorf("restoring %s: %w", p, err)
		}
		st, err := os.Stat(e.Sys.P(f.Backup))
		if err != nil {
			return false, err
		}
		if err := e.Sys.WriteFile(p, data, st.Mode().Perm(), f.Owner); err != nil {
			return false, err
		}
		restored = true
	} else if err := e.Sys.Remove(p); err != nil {
		return false, err
	}
	delete(e.State.Files, p)
	return restored, nil
}

func (e *Env) writeOwned(p string, data []byte, mode os.FileMode, owner, kind string) error {
	rec, known := e.State.Files[p]
	if !known && e.Sys.Exists(p) {
		b, err := e.Sys.Backup(p, state.BackupDir)
		if err != nil {
			return fmt.Errorf("backing up %s: %w", p, err)
		}
		rec.Backup, rec.Owner = b, e.Sys.Owner(p)
		e.logf("backed up %s to %s", p, b)
	}
	if !e.Sys.Exists(path.Dir(p)) {
		e.State.AddDir(path.Dir(p))
	}
	if err := e.Sys.WriteFile(p, data, mode, owner); err != nil {
		return err
	}
	rec.SHA256, rec.Kind = system.HashBytes(data), kind
	e.State.Files[p] = rec
	return nil
}

// ---------------------------------------------------------------- md380-emu

// MD380Emu unpacks the pinned md380-emu deb (static ARM binary plus its own
// static qemu) into /opt/md380-emu. It is never installed through apt.
func MD380Emu() Step {
	return Step{
		Name: "md380-emu",
		Check: func(e *Env) (bool, string, error) {
			if e.Cfg.Vocoder.Type != "emulator" {
				return true, "not used (vocoder: " + e.Cfg.Vocoder.Type + ")", nil
			}
			_, deb, err := e.Pins.ForArch(e.Arch)
			if err != nil {
				return false, "", err
			}
			if len(deb.Contents) == 0 {
				return false, "", fmt.Errorf("md380-emu %s for %s has no pinned contents yet (verify on hardware first)", deb.Version, e.Arch)
			}
			for p, sum := range deb.Contents {
				if h, err := e.Sys.HashFile(path.Join(MD380Dir, path.Base(p))); err != nil || h != sum {
					return false, "to fetch: md380-emu " + deb.Version, err
				}
			}
			return true, "md380-emu " + deb.Version, nil
		},
		Apply: func(e *Env) error {
			_, deb, err := e.Pins.ForArch(e.Arch)
			if err != nil {
				return err
			}
			e.logf("fetching md380-emu %s", deb.Version)
			data, err := e.Download.Get(e.Ctx, e.Pins.DebURL(*deb), deb.SHA256)
			if err != nil {
				return err
			}
			debPath := path.Join(CacheDir, path.Base(deb.Path))
			unpack := path.Join(CacheDir, "md380-emu")
			defer e.Sys.RemoveAll(CacheDir)
			if err := e.Sys.WriteFile(debPath, data, 0o644, ""); err != nil {
				return err
			}
			if err := e.Sys.RemoveAll(unpack); err != nil {
				return err
			}
			if err := e.Sys.MkdirAll(unpack, 0o755); err != nil {
				return err
			}
			if _, err := e.run("dpkg-deb", "-x", e.Sys.P(debPath), e.Sys.P(unpack)); err != nil {
				return err
			}
			for p, sum := range deb.Contents {
				content, err := e.Sys.ReadFile(path.Join(unpack, p))
				if err != nil {
					return fmt.Errorf("md380-emu deb: %w", err)
				}
				if got := system.HashBytes(content); got != sum {
					return fmt.Errorf("md380-emu deb: %s has sha256 %s, pinned %s", p, got, sum)
				}
				if err := e.writeOwned(path.Join(MD380Dir, path.Base(p)), content, 0o755, "root:root", "binary"); err != nil {
					return err
				}
			}
			e.markRestart(render.SvcEmulator)
			return nil
		},
	}
}

// ---------------------------------------------------------------- dirs

var (
	logDirs   = []string{"/var/log/dvswitch", logs.MMDVMDir, "/var/lib/dvswitch", "/var/lib/mmdvm"}
	emptyFile = []string{"/var/lib/dvswitch/subscriber_ids.csv", "/var/lib/mmdvm/DMRIds.dat", "/var/lib/mmdvm/NXDN.csv"}
)

// Dirs creates log and lookup directories, and empty lookup files (M0: empty
// files are enough to run).
func Dirs() Step {
	return Step{
		Name: "directories",
		Check: func(e *Env) (bool, string, error) {
			for _, p := range append(append([]string{}, logDirs...), emptyFile...) {
				if !e.Sys.Exists(p) {
					return false, "missing " + p, nil
				}
			}
			return true, "log and lookup directories", nil
		},
		Apply: func(e *Env) error {
			for _, d := range logDirs {
				if !e.Sys.Exists(d) {
					if err := e.Sys.MkdirAll(d, 0o755); err != nil {
						return err
					}
					e.State.AddDir(d)
				}
			}
			for _, f := range emptyFile {
				if !e.Sys.Exists(f) {
					if err := e.writeOwned(f, nil, 0o644, "root:root", "rendered"); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}

// ---------------------------------------------------------------- rendered files

// Rendered writes every file rendered from bridge.yaml that differs from
// what is on disk, and marks the services those files affect for restart.
func Rendered() Step {
	return Step{
		Name: "configuration",
		Check: func(e *Env) (bool, string, error) {
			files, err := e.rendered()
			if err != nil {
				return false, "", err
			}
			var stale []string
			for _, f := range files {
				h, err := e.Sys.HashFile(f.Path)
				if err != nil {
					return false, "", err
				}
				if h != f.SHA256() {
					stale = append(stale, f.Path)
				}
			}
			if len(stale) == 0 {
				return true, fmt.Sprintf("%d files up to date", len(files)), nil
			}
			return false, "to write: " + strings.Join(stale, ", "), nil
		},
		Apply: func(e *Env) error {
			files, err := e.rendered()
			if err != nil {
				return err
			}
			for _, f := range files {
				if h, _ := e.Sys.HashFile(f.Path); h == f.SHA256() {
					continue
				}
				e.logf("writing %s", f.Path)
				if err := e.writeOwned(f.Path, f.Content, os.FileMode(f.Mode), f.Owner, "rendered"); err != nil {
					return err
				}
				e.markRestart(f.Affects...)
			}
			return nil
		},
	}
}

// ---------------------------------------------------------------- modules.conf

// UsrpMarker is the comment on the one line trbo-bridge changes in an
// ASL-owned file.
const UsrpMarker = "; trbo-bridge: was noload. `trbo-bridge uninstall` restores it"

var (
	noloadUsrp = regexp.MustCompile(`^\s*noload\s*=\s*chan_usrp\.so\b`)
	loadUsrp   = regexp.MustCompile(`^\s*load\s*=\s*chan_usrp\.so\b`)
)

// ModulesConf makes Asterisk load chan_usrp. ASL3 ships it as noload and
// modules.conf has no custom include, so this is a marked one-line edit.
func ModulesConf() Step {
	return Step{
		Name: "chan_usrp",
		Check: func(e *Env) (bool, string, error) {
			data, err := e.Sys.ReadFile(ModulesConfPath)
			if err != nil {
				return false, "", err
			}
			var loaded, blocked bool
			for _, line := range strings.Split(string(data), "\n") {
				loaded = loaded || loadUsrp.MatchString(line)
				blocked = blocked || noloadUsrp.MatchString(line)
			}
			if loaded && !blocked {
				return true, "chan_usrp.so loaded", nil
			}
			return false, "chan_usrp.so is not loaded", nil
		},
		Apply: func(e *Env) error {
			data, err := e.Sys.ReadFile(ModulesConfPath)
			if err != nil {
				return err
			}
			rec := e.State.Files[ModulesConfPath]
			if rec.Backup == "" {
				if rec.Backup, err = e.Sys.Backup(ModulesConfPath, state.BackupDir); err != nil {
					return err
				}
				rec.Owner = e.Sys.Owner(ModulesConfPath)
			}
			lines := strings.Split(string(data), "\n")
			replaced := false
			for i, line := range lines {
				if noloadUsrp.MatchString(line) {
					rec.OrigLines = append(rec.OrigLines, line)
					if replaced {
						lines[i] = "; " + line + " " + UsrpMarker
					} else {
						lines[i] = "load = chan_usrp.so " + UsrpMarker
						replaced = true
					}
				}
			}
			if !replaced {
				lines = append(lines, "load = chan_usrp.so "+UsrpMarker)
			}
			out := []byte(strings.Join(lines, "\n"))
			owner := rec.Owner
			if owner == "" {
				owner = "asterisk:asterisk"
			}
			if err := e.Sys.WriteFile(ModulesConfPath, out, 0o644, owner); err != nil {
				return err
			}
			rec.SHA256, rec.Kind = system.HashBytes(out), "edited"
			e.State.Files[ModulesConfPath] = rec
			e.markRestart(render.SvcAsterisk)
			return nil
		},
	}
}

// ---------------------------------------------------------------- services

func (e *Env) units() []string {
	var u []string
	for _, n := range render.Units {
		if n == render.SvcEmulator && e.Cfg.Vocoder.Type != "emulator" {
			continue
		}
		u = append(u, n)
	}
	return u
}

// Services enables and starts our units, and restarts the ones whose files
// changed in this run (Asterisk included, if its include or modules.conf
// changed: app_rpt needs a full restart to pick up a new node).
func Services() Step {
	return Step{
		Name: "services",
		Check: func(e *Env) (bool, string, error) {
			if len(e.Restart) > 0 {
				return false, "restart pending", nil
			}
			if !e.Sys.Exists(render.ApacheEnabled) {
				return false, "web page not enabled in Apache", nil
			}
			for _, u := range e.units() {
				en, _ := e.run("systemctl", "is-enabled", u)
				ac, _ := e.run("systemctl", "is-active", u)
				if strings.TrimSpace(en) != "enabled" || strings.TrimSpace(ac) != "active" {
					return false, u + " is not enabled and running", nil
				}
			}
			return true, strings.Join(e.units(), ", ") + " running", nil
		},
		Apply: func(e *Env) error {
			if _, err := e.run("systemctl", "daemon-reload"); err != nil {
				return err
			}
			if e.Cfg.Vocoder.Type != "emulator" {
				_, _ = e.run("systemctl", "disable", "--now", render.SvcEmulator)
			}
			args := append([]string{"enable"}, e.units()...)
			if _, err := e.run("systemctl", args...); err != nil {
				return err
			}
			e.Since = e.Sys.Now().UTC() // not truncated: the log has ms, and the old process may log in this same second
			e.RestartedMMDVM = e.Restart[render.SvcMMDVM]
			// Analog_Bridge (root) cannot replace a status file another user left in
			// /tmp (sticky-directory protection), and status/set --live read it. M0.
			info := abctl.InfoPath(render.FixedPorts.USRPToASL)
			if o := e.Sys.Owner(info); o != "" && !strings.HasPrefix(o, "root:") {
				e.logf("removing stale %s (owned by %s)", info, o)
				_ = e.Sys.Remove(info)
				e.markRestart(render.SvcAnalog)
			}
			if e.Restart[render.SvcAsterisk] {
				e.logf("restarting asterisk (bridge node or chan_usrp changed)")
				if _, err := e.run("systemctl", "restart", "asterisk"); err != nil {
					return err
				}
			}
			for _, u := range e.units() {
				verb := "start"
				if e.Restart[u] {
					verb = "restart"
				}
				if _, err := e.run("systemctl", verb, u); err != nil {
					return err
				}
			}
			// The web page: our own Apache conf, enabled the Debian way. A
			// graceful reload; asl-web-ui and allmon3 keep running.
			if !e.Sys.Exists(render.ApacheEnabled) {
				if out, err := e.run("a2enconf", "-q", "trbo-bridge"); err != nil {
					return fmt.Errorf("a2enconf trbo-bridge: %v: %s", err, out)
				}
				e.markRestart(render.SvcApache)
			}
			if e.Restart[render.SvcApache] {
				if out, err := e.run("apache2ctl", "configtest"); err != nil {
					return fmt.Errorf("Apache config test failed, not reloading: %s", strings.TrimSpace(out))
				}
				e.logf("reloading apache2 (web page config changed)")
				if err := e.reloadApache(); err != nil {
					return err
				}
			}
			e.Restart = nil
			return nil
		},
	}
}

// ---------------------------------------------------------------- verify

// Verify reports whether the bridge came up. It never fails the install:
// a wrong password or an unreachable server is reported, not fatal.
func Verify() Step {
	return Step{Name: "verify", Check: func(e *Env) (bool, string, error) {
		settle := e.Settle
		if settle == 0 {
			settle = 30 * time.Second
		}
		deadline := time.Now().Add(settle)
		var parts []string

		if e.Cfg.Vocoder.Type == "emulator" {
			out, _ := e.run("ss", "-Hlun")
			if strings.Contains(out, ":2470 ") {
				parts = append(parts, "md380-emu listening")
			} else {
				e.warn("md380-emu is not listening on UDP 2470 (journalctl -u %s)", render.SvcEmulator)
			}
		}

		login := logs.Unknown
		for {
			login = e.loginState()
			if login != logs.Unknown || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Second)
		}
		switch login {
		case logs.LoggedIn:
			parts = append(parts, "logged in to "+e.Cfg.Server.Address)
		case logs.Rejected:
			e.warn("the server rejected the login: check the password and identity.radio_id")
		default:
			e.warn("no reply from %s:%d yet. A wrong address or port only shows after about 2 minutes; run `trbo-bridge status`",
				e.Cfg.Server.Address, e.Cfg.Server.Port)
		}

		radio := strconv.Itoa(e.Cfg.ASL.RadioNode)
		linked := false
		for {
			out, _ := e.run("asterisk", "-rx", fmt.Sprintf("rpt nodes %d", e.Cfg.ASL.PrivateNode))
			if strings.Contains(out, radio) {
				linked = true
				break
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Second)
		}
		if linked {
			parts = append(parts, fmt.Sprintf("node %d linked to %s", e.Cfg.ASL.PrivateNode, radio))
		} else {
			e.warn("node %d is not linked to %s yet", e.Cfg.ASL.PrivateNode, radio)
		}
		return true, strings.Join(parts, "; "), nil
	}}
}

// loginState is the MMDVM_Bridge login verdict since this run's restart.
func (e *Env) loginState() string {
	data := logs.ReadMMDVM(os.DirFS(e.Sys.P(logs.MMDVMDir)))
	since := time.Time{}
	if e.RestartedMMDVM {
		since = e.Since
	}
	return logs.ParseMMDVM(data, since).Login
}
