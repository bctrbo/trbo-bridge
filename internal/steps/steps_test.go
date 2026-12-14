package steps

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/logs"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/system"
)

const origModules = `[modules]
autoload = no
noload  = chan_usrp.so                   ; USRP Channel Module
load = chan_simpleusb.so
`

// fakeBox simulates systemd, dpkg and asterisk well enough for the steps.
type fakeBox struct {
	mu        sync.Mutex
	root      string
	calls     []string
	enabled   map[string]bool
	active    map[string]bool
	localNode []string
	linked    bool
	debFiles  map[string][]byte // dpkg-deb -x writes these
	keyed     bool
	missing   map[string]bool // packages not installed
	noApache  bool
	// apacheDies: Apache exits on the next reload (an upgraded but
	// not restarted Apache) until it is restarted.
	apacheDies, apacheDown bool
}

func (f *fakeBox) Run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.calls = append(f.calls, cmd)
	switch {
	case cmd == "dpkg --print-architecture":
		return "amd64\n", nil
	case strings.HasPrefix(cmd, "dpkg-query"):
		if f.missing[args[len(args)-1]] {
			return "", fmt.Errorf("exit 1")
		}
		return "install ok installed", nil
	case cmd == "systemctl is-active asterisk":
		return "active\n", nil
	case cmd == "systemctl reload apache2":
		if f.apacheDies {
			f.apacheDown, f.apacheDies = true, false
		}
	case cmd == "systemctl restart apache2":
		f.apacheDown = false
	case cmd == "systemctl is-active apache2":
		if f.noApache || f.apacheDown {
			return "inactive\n", fmt.Errorf("exit 3")
		}
		return "active\n", nil
	case strings.HasPrefix(cmd, "systemctl is-enabled "):
		if f.enabled[args[1]] {
			return "enabled\n", nil
		}
		return "disabled\n", fmt.Errorf("exit 1")
	case strings.HasPrefix(cmd, "systemctl is-active "):
		if f.active[args[1]] {
			return "active\n", nil
		}
		return "inactive\n", fmt.Errorf("exit 3")
	case strings.HasPrefix(cmd, "systemctl enable "):
		for _, u := range args[1:] {
			f.enabled[u] = true
		}
	case strings.HasPrefix(cmd, "systemctl start "), strings.HasPrefix(cmd, "systemctl restart "):
		f.active[args[1]] = true
		if args[1] == "asterisk" {
			f.linked = true
		}
	case strings.HasPrefix(cmd, "systemctl disable --now "):
		f.enabled[args[2]], f.active[args[2]] = false, false
	case cmd == "a2enconf -q trbo-bridge":
		full := filepath.Join(f.root, "etc/apache2/conf-enabled/trbo-bridge.conf")
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.Symlink("../conf-available/trbo-bridge.conf", full)
	case cmd == "a2disconf -q trbo-bridge":
		os.Remove(filepath.Join(f.root, "etc/apache2/conf-enabled/trbo-bridge.conf"))
	case cmd == "asterisk -rx rpt localnodes":
		return "\nNode\n----\n" + strings.Join(f.localNode, "\n") + "\n", nil
	case strings.HasPrefix(cmd, "asterisk -rx rpt stats"):
		if f.keyed {
			return "Signal on input..........: YES\n", nil
		}
		return "Signal on input..........: NO\n", nil
	case strings.HasPrefix(cmd, "asterisk -rx rpt nodes"):
		if f.linked {
			return "T1999\n", nil
		}
		return "<NONE>\n", nil
	case cmd == "timedatectl show -p NTPSynchronized --value":
		return "yes\n", nil
	case cmd == "ss -Hlun":
		return "UNCONN 0 0 0.0.0.0:2470 0.0.0.0:*\n", nil
	case strings.HasPrefix(cmd, "dpkg-deb -x "):
		for p, data := range f.debFiles {
			full := filepath.Join(args[2], p)
			os.MkdirAll(filepath.Dir(full), 0o755)
			os.WriteFile(full, data, 0o755)
		}
	}
	return "", nil
}

func (f *fakeBox) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

type harness struct {
	t    *testing.T
	box  *fakeBox
	sys  *system.System
	pins fetch.Pins
	dl   *fetch.Downloader
	cfg  config.Config
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	write := func(p, s string) {
		full := filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("/etc/os-release", "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_ID=\"13\"\nVERSION_CODENAME=trixie\n")
	write("/etc/asterisk/modules.conf", origModules)
	// A file that was there before us: must come back on uninstall.
	write("/opt/MMDVM_Bridge/DVSwitch.ini", "; someone else's DVSwitch.ini\n")

	// Fake pinned content served over HTTP.
	content := map[string][]byte{
		"/ab":  []byte("analog bridge binary"),
		"/mb":  []byte("mmdvm bridge binary"),
		"/rc":  []byte("remote command binary"),
		"/deb": []byte("a deb"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := content[r.URL.Path]; ok {
			w.Write(c)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	var p fetch.Pins
	p.DVSwitch.AnalogBridge = fetch.Repo{Repo: "DVSwitch/Analog_Bridge", Commit: strings.Repeat("a", 40)}
	p.DVSwitch.MMDVMBridge = fetch.Repo{Repo: "DVSwitch/MMDVM_Bridge", Commit: strings.Repeat("b", 40)}
	p.DVSwitch.URL = srv.URL + "/{path}"
	p.Files = []fetch.File{
		{Repo: "analog_bridge", Path: "ab", Arch: "amd64", Install: "/opt/Analog_Bridge/Analog_Bridge", SHA256: system.HashBytes(content["/ab"])},
		{Repo: "mmdvm_bridge", Path: "mb", Arch: "amd64", Install: "/opt/MMDVM_Bridge/MMDVM_Bridge", SHA256: system.HashBytes(content["/mb"])},
		{Repo: "mmdvm_bridge", Path: "rc", Arch: "amd64", Install: "/opt/MMDVM_Bridge/RemoteCommand", SHA256: system.HashBytes(content["/rc"])},
	}
	emu, qemu := []byte("arm emulator"), []byte("static qemu")
	p.MD380Emu.Base = srv.URL + "/"
	p.MD380Emu.Debs = []fetch.Deb{{Arch: "amd64", Version: "test-1", Path: "deb", SHA256: system.HashBytes(content["/deb"]),
		Contents: map[string]string{"opt/md380-emu/md380-emu": system.HashBytes(emu), "opt/md380-emu/qemu-arm-static": system.HashBytes(qemu)}}}

	box := &fakeBox{root: root, enabled: map[string]bool{}, active: map[string]bool{}, localNode: []string{"1999"},
		debFiles: map[string][]byte{"opt/md380-emu/md380-emu": emu, "opt/md380-emu/qemu-arm-static": qemu}}
	now := time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC)
	sys := &system.System{Root: root, Run: box, Now: func() time.Time { return now }}

	doc, err := os.ReadFile("../../examples/bridge.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	// MMDVM_Bridge reports a login after the restart.
	write("/var/log/mmdvm/MMDVM_Bridge-2026-12-13.log",
		"M: 2026-12-13 22:00:10.000 DMR, Opening DMR Network\nM: 2026-12-13 22:00:20.000 DMR, Logged into the master successfully: ng1.bctrbo.net:56001\n")
	return &harness{t: t, box: box, sys: sys, pins: p, dl: &fetch.Downloader{Client: srv.Client()}, cfg: cfg, now: now}
}

func (h *harness) env() *Env {
	st, err := state.Load(h.sys)
	if err != nil {
		h.t.Fatal(err)
	}
	return &Env{Ctx: context.Background(), Sys: h.sys, State: st, Cfg: h.cfg, Secret: "pw-123", Pins: h.pins,
		Arch: "amd64", Download: h.dl, Settle: time.Millisecond, Self: func() ([]byte, error) { return []byte("trbo-bridge binary"), nil }}
}

func statuses(rs []Result) map[string]string {
	m := map[string]string{}
	for _, r := range rs {
		m[r.Step] = r.Status
	}
	return m
}

func TestInstallRerunUninstall(t *testing.T) {
	h := newHarness(t)
	e := h.env()
	res, err := Run(e, InstallSteps())
	if err != nil {
		t.Fatalf("install: %v\n%+v", err, res)
	}
	st := statuses(res)
	for _, s := range []string{"binaries", "md380-emu", "program", "configuration", "chan_usrp", "services"} {
		if st[s] != "applied" {
			t.Errorf("%s: %s", s, st[s])
		}
	}
	if len(e.Warnings) != 0 {
		t.Errorf("warnings: %v", e.Warnings)
	}

	mod, _ := h.sys.ReadFile(ModulesConfPath)
	if !strings.Contains(string(mod), "load = chan_usrp.so "+UsrpMarker) || noloadUsrp.MatchString(string(mod)) {
		t.Errorf("modules.conf not edited:\n%s", mod)
	}
	if h.box.count("systemctl restart asterisk") != 1 {
		t.Error("asterisk not restarted exactly once")
	}
	for _, p := range []string{RptInclude, "/opt/md380-emu/qemu-arm-static", "/etc/systemd/system/trbo-analog-bridge.service", "/etc/trbo-bridge/firewall.nft"} {
		if !h.sys.Exists(p) {
			t.Errorf("missing %s", p)
		}
	}
	for _, p := range []string{render.Program, render.ApacheConf, render.ApacheEnabled, "/etc/systemd/system/trbo-bridge-web.service"} {
		if !h.sys.Exists(p) {
			t.Errorf("web: missing %s", p)
		}
	}
	if h.box.count("systemctl reload apache2") != 1 || h.box.count("apache2ctl configtest") != 1 {
		t.Error("apache not config-tested and reloaded exactly once")
	}
	if fi, err := os.Stat(h.sys.P("/opt/MMDVM_Bridge/MMDVM_Bridge.ini")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("MMDVM_Bridge.ini mode: %v %v", fi.Mode(), err)
	}

	// Rerun: nothing to do, nothing restarted.
	h.box.calls = nil
	e2 := h.env()
	res, err = Run(e2, InstallSteps())
	if err != nil {
		t.Fatalf("rerun: %v", err)
	}
	for s, status := range statuses(res) {
		if status != "done" && status != "checked" {
			t.Errorf("rerun %s: %s", s, status)
		}
	}
	if n := h.box.count("systemctl restart") + h.box.count("systemctl reload"); n != 0 {
		t.Errorf("rerun restarted or reloaded %d services", n)
	}

	// Uninstall: original modules.conf byte for byte, foreign file restored, ours gone.
	e3 := h.env()
	if _, err := Uninstall(e3, false); err != nil {
		t.Fatal(err)
	}
	mod, _ = h.sys.ReadFile(ModulesConfPath)
	if string(mod) != origModules {
		t.Errorf("modules.conf not restored:\n%s", mod)
	}
	if got, _ := h.sys.ReadFile("/opt/MMDVM_Bridge/DVSwitch.ini"); string(got) != "; someone else's DVSwitch.ini\n" {
		t.Errorf("foreign DVSwitch.ini not restored: %q", got)
	}
	if h.box.count("a2disconf -q trbo-bridge") != 1 || h.box.count("systemctl reload apache2") != 1 { // call log was reset before the rerun
		t.Error("uninstall did not disable the Apache conf and reload")
	}
	for _, p := range []string{RptInclude, "/opt/Analog_Bridge/Analog_Bridge", "/opt/md380-emu", "/etc/systemd/system/trbo-analog-bridge.service", state.Path, "/opt/Analog_Bridge",
		render.Program, render.ApacheConf, render.ApacheEnabled, "/etc/systemd/system/trbo-bridge-web.service"} {
		if h.sys.Exists(p) {
			t.Errorf("%s still exists after uninstall", p)
		}
	}
	if !h.sys.Exists(state.BackupDir) {
		t.Error("backups removed without purge")
	}
}

func TestModulesEditKeepsLaterChanges(t *testing.T) {
	h := newHarness(t)
	if _, err := Run(h.env(), InstallSteps()); err != nil {
		t.Fatal(err)
	}
	// asl-menu (say) adds a line after our install.
	mod, _ := h.sys.ReadFile(ModulesConfPath)
	h.sys.WriteFile(ModulesConfPath, append(mod, []byte("load = res_extra.so\n")...), 0o644, "")
	if _, err := Uninstall(h.env(), false); err != nil {
		t.Fatal(err)
	}
	got, _ := h.sys.ReadFile(ModulesConfPath)
	if string(got) != origModules+"load = res_extra.so\n" {
		t.Errorf("later edit lost or ours not reverted:\n%s", got)
	}
}

func TestPreflightRefusesTakenNode(t *testing.T) {
	h := newHarness(t)
	h.box.localNode = []string{"1999", "1998"}
	if _, err := Run(h.env(), InstallSteps()); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("want refusal for existing node 1998, got %v", err)
	}
}

func TestPreflightRefusesBookworm(t *testing.T) {
	h := newHarness(t)
	os.WriteFile(filepath.Join(h.sys.Root, "etc/os-release"),
		[]byte("PRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nID=debian\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\n"), 0o644)
	if _, err := Run(h.env(), InstallSteps()); err == nil || !strings.Contains(err.Error(), "Debian 13 (trixie) or newer") {
		t.Errorf("want bookworm refusal, got %v", err)
	}
}

func TestPreflightRequiresAslWebUI(t *testing.T) {
	h := newHarness(t)
	h.box.missing = map[string]bool{"asl-web-ui": true}
	if _, err := Run(h.env(), InstallSteps()); err == nil || !strings.Contains(err.Error(), "apt install asl-web-ui") {
		t.Errorf("want asl-web-ui refusal, got %v", err)
	}
	h = newHarness(t)
	h.box.noApache = true
	if _, err := Run(h.env(), InstallSteps()); err == nil || !strings.Contains(err.Error(), "apache2 is not running") {
		t.Errorf("want apache refusal, got %v", err)
	}
}

func TestPreflightWarnsOnKeyedRadio(t *testing.T) {
	h := newHarness(t)
	h.box.keyed = true
	e := h.env()
	if _, err := Run(e, []Step{Preflight()}); err != nil {
		t.Fatal(err)
	}
	if len(e.Warnings) != 1 || !strings.Contains(e.Warnings[0], "COS") {
		t.Errorf("warnings: %v", e.Warnings)
	}
}

func TestBadHashRefused(t *testing.T) {
	h := newHarness(t)
	h.pins.Files[0].SHA256 = strings.Repeat("0", 64)
	_, err := Run(h.env(), InstallSteps())
	if err == nil || !strings.Contains(err.Error(), "refusing to install") {
		t.Errorf("want hash refusal, got %v", err)
	}
	if h.sys.Exists("/opt/Analog_Bridge/Analog_Bridge") {
		t.Error("unverified binary written")
	}
}

func TestApplyRestartsOnlyAffected(t *testing.T) {
	h := newHarness(t)
	if _, err := Run(h.env(), InstallSteps()); err != nil {
		t.Fatal(err)
	}
	h.box.calls = nil
	h.cfg.Talkgroup.MinTxMS = 3000 // Analog_Bridge.ini only
	if _, err := Run(h.env(), ApplySteps()); err != nil {
		t.Fatal(err)
	}
	var restarts []string
	for _, c := range h.box.calls {
		if strings.HasPrefix(c, "systemctl restart ") {
			restarts = append(restarts, strings.TrimPrefix(c, "systemctl restart "))
		}
	}
	if len(restarts) != 1 || restarts[0] != "trbo-analog-bridge.service" {
		t.Errorf("restarts: %v", restarts)
	}
}

func TestLoginState(t *testing.T) {
	h := newHarness(t)
	e := h.env()
	e.Since, e.RestartedMMDVM = h.now, true
	write := func(s string) {
		h.sys.WriteFile("/var/log/mmdvm/MMDVM_Bridge-2026-12-13.log", []byte(s), 0o644, "")
	}
	write("M: 2026-12-13 21:00:00.000 DMR, Logged into the master successfully: x\n" +
		"M: 2026-12-13 22:00:10.000 DMR, Opening DMR Network\n" +
		"E: 2026-12-13 22:00:20.000 DMR, Login to the master has failed, retrying network ...\n" +
		"M: 2026-12-13 22:00:20.000 DMR, Opening DMR Network\n")
	if got := e.loginState(); got != logs.Rejected {
		t.Errorf("got %s, want rejected (old success before restart must not count)", got)
	}
	write("M: 2026-12-13 22:00:10.000 DMR, Opening DMR Network\n")
	if got := e.loginState(); got != logs.Unknown {
		t.Errorf("got %s", got)
	}
	// MMDVM_Bridge not restarted in this run: its earlier login still stands.
	write("M: 2026-12-13 21:00:00.000 DMR, Logged into the master successfully: x\n")
	e.RestartedMMDVM = false
	if got := e.loginState(); got != logs.LoggedIn {
		t.Errorf("got %s, want logged in", got)
	}
}

// An Apache upgraded by apt but not restarted exits on a graceful reload
// (seen on the Pi: the old process loads the new mod_headers.so). Install
// restarts it once and goes on.
func TestInstallRestartsApacheStoppedByReload(t *testing.T) {
	h := newHarness(t)
	h.box.apacheDies = true
	e := h.env()
	if res, err := Run(e, InstallSteps()); err != nil {
		t.Fatalf("install: %v\n%+v", err, res)
	}
	if h.box.apacheDown || h.box.count("systemctl restart apache2") != 1 {
		t.Errorf("Apache not restarted after it stopped on reload: down=%v calls=%v", h.box.apacheDown, h.box.calls)
	}
}

// A binary an earlier version pinned (RemoteCommand) and this one does not is
// given back on the next install: removed, or the original restored.
func TestInstallDropsUnpinnedBinary(t *testing.T) {
	for _, hadOriginal := range []bool{false, true} {
		h := newHarness(t)
		const rc = "/opt/MMDVM_Bridge/RemoteCommand"
		if hadOriginal {
			os.MkdirAll(h.sys.P("/opt/MMDVM_Bridge"), 0o755)
			os.WriteFile(h.sys.P(rc), []byte("trustee's own RemoteCommand"), 0o755)
		}
		if res, err := Run(h.env(), InstallSteps()); err != nil {
			t.Fatalf("install: %v\n%+v", err, res)
		}
		h.pins.Files = h.pins.Files[:2] // RemoteCommand no longer pinned
		e := h.env()
		res, err := Run(e, InstallSteps())
		if err != nil {
			t.Fatalf("rerun: %v\n%+v", err, res)
		}
		if st := statuses(res); st["binaries"] != "applied" {
			t.Errorf("binaries: %s", st["binaries"])
		}
		data, err := h.sys.ReadFile(rc)
		switch {
		case hadOriginal && string(data) != "trustee's own RemoteCommand":
			t.Errorf("original not restored: %q %v", data, err)
		case !hadOriginal && h.sys.Exists(rc):
			t.Error("unpinned RemoteCommand not removed")
		}
		if st, _ := state.Load(h.sys); st.Files[rc].Kind != "" {
			t.Error("RemoteCommand still recorded in state")
		}
		if res, _ := Run(h.env(), InstallSteps()); statuses(res)["binaries"] != "done" {
			t.Errorf("third run: binaries %s", statuses(res)["binaries"])
		}
	}
}
