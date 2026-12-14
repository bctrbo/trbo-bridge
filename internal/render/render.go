// Package render turns a validated Config into the files the bridge runs on.
// Rendering is pure: no file system, no clock. Installing the output is the
// job of internal/steps.
package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/templates"
)

// Header starts every rendered file (after the file's own comment marker).
const Header = "managed by trbo-bridge: do not edit. Change /etc/trbo-bridge/bridge.yaml and run `trbo-bridge apply`."

// Ports are the fixed loopback ports between the components. Not user-editable.
type Ports struct {
	Emulator     int // md380-emu
	TLVToMMDVM   int // Analog_Bridge [AMBE_AUDIO] txPort = DVSwitch.ini [DMR] rxPort
	TLVFromMMDVM int // Analog_Bridge [AMBE_AUDIO] rxPort = DVSwitch.ini [DMR] txPort; remote control goes here
	USRPToASL    int // Analog_Bridge [USRP] rxPort; Asterisk sends here
	USRPFromASL  int // Analog_Bridge [USRP] txPort; Asterisk binds this
}

// FixedPorts are the values M0 verified.
var FixedPorts = Ports{Emulator: 2470, TLVToMMDVM: 31103, TLVFromMMDVM: 31100, USRPToASL: 34001, USRPFromASL: 32001}

// Services that a rendered file affects; apply restarts only these.
const (
	SvcEmulator = "trbo-md380emu.service"
	SvcMMDVM    = "trbo-mmdvm-bridge.service"
	SvcAnalog   = "trbo-analog-bridge.service"
	SvcAsterisk = "asterisk.service"
	SvcFirewall = "trbo-bridge-firewall.service"
	SvcWeb      = "trbo-bridge-web.service"
	SvcApache   = "apache2.service" // reloaded, not restarted
)

// Program is where install puts the trbo-bridge binary itself (the web unit runs it).
const Program = "/usr/local/sbin/trbo-bridge"

// WebSocket is where `trbo-bridge serve` listens; Apache proxies to it.
const WebSocket = "/run/trbo-bridge/web.sock"

// ApacheConf is our Apache config, and ApacheEnabled the symlink a2enconf makes.
const (
	ApacheConf    = "/etc/apache2/conf-available/trbo-bridge.conf"
	ApacheEnabled = "/etc/apache2/conf-enabled/trbo-bridge.conf"
)

// Units are the systemd units trbo-bridge owns, in start order.
var Units = []string{SvcFirewall, SvcEmulator, SvcMMDVM, SvcAnalog, SvcWeb}

// File is one rendered file.
type File struct {
	Path    string   `json:"path"`
	Mode    uint32   `json:"mode"`
	Owner   string   `json:"owner"` // user:group
	Secret  bool     `json:"secret"`
	Affects []string `json:"affects"`
	Content []byte   `json:"-"`
}

// SHA256 is the hex hash of the content, as recorded in state.json.
func (f File) SHA256() string {
	sum := sha256.Sum256(f.Content)
	return hex.EncodeToString(sum[:])
}

type spec struct {
	tmpl    string
	path    string
	mode    uint32
	owner   string
	secret  bool
	affects []string
}

var specs = []spec{
	{"Analog_Bridge.ini.tmpl", "/opt/Analog_Bridge/Analog_Bridge.ini", 0o644, "root:root", false, []string{SvcAnalog}},
	{"MMDVM_Bridge.ini.tmpl", "/opt/MMDVM_Bridge/MMDVM_Bridge.ini", 0o600, "root:root", true, []string{SvcMMDVM}},
	{"DVSwitch.ini.tmpl", "/opt/MMDVM_Bridge/DVSwitch.ini", 0o644, "root:root", false, []string{SvcMMDVM}},
	{"trbo-bridge-rpt.conf.tmpl", "/etc/asterisk/custom/rpt/trbo-bridge.conf", 0o644, "asterisk:asterisk", false, []string{SvcAsterisk}},
	{"trbo-md380emu.service.tmpl", "/etc/systemd/system/trbo-md380emu.service", 0o644, "root:root", false, []string{SvcEmulator}},
	{"trbo-mmdvm-bridge.service.tmpl", "/etc/systemd/system/trbo-mmdvm-bridge.service", 0o644, "root:root", false, []string{SvcMMDVM}},
	{"trbo-analog-bridge.service.tmpl", "/etc/systemd/system/trbo-analog-bridge.service", 0o644, "root:root", false, []string{SvcAnalog}},
	{"firewall.nft.tmpl", "/etc/trbo-bridge/firewall.nft", 0o644, "root:root", false, []string{SvcFirewall}},
	{"trbo-bridge-firewall.service.tmpl", "/etc/systemd/system/trbo-bridge-firewall.service", 0o644, "root:root", false, []string{SvcFirewall}},
	{"trbo-bridge-web.service.tmpl", "/etc/systemd/system/trbo-bridge-web.service", 0o644, "root:root", false, []string{SvcWeb}},
	{"trbo-bridge-apache.conf.tmpl", ApacheConf, 0o644, "root:root", false, []string{SvcApache}},
}

type data struct {
	Header string
	C      config.Config
	Secret string
	Ports  Ports
	// Program and WebSocket are constants, passed in for the templates.
	Program, WebSocket string
	Pins               struct{ AnalogBridge, MMDVMBridge string }
}

var funcs = template.FuncMap{
	"join": func(v []int) string {
		s := make([]string, len(v))
		for i, n := range v {
			s[i] = strconv.Itoa(n)
		}
		return strings.Join(s, ",")
	},
}

// Render produces every file from a config and the server password. The
// config must already be valid; Render checks again and refuses otherwise.
func Render(c config.Config, secret string, pins fetch.Pins) ([]File, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if err := config.ValidateSecret(secret); err != nil {
		return nil, err
	}
	d := data{Header: Header, C: c, Secret: secret, Ports: FixedPorts, Program: Program, WebSocket: WebSocket}
	d.Pins.AnalogBridge = pins.DVSwitch.AnalogBridge.Repo + "@" + pins.DVSwitch.AnalogBridge.Commit[:12]
	d.Pins.MMDVMBridge = pins.DVSwitch.MMDVMBridge.Repo + "@" + pins.DVSwitch.MMDVMBridge.Commit[:12]

	files := make([]File, 0, len(specs))
	for _, s := range specs {
		t, err := template.New(s.tmpl).Funcs(funcs).Option("missingkey=error").ParseFS(templates.FS, s.tmpl)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", s.tmpl, err)
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, d); err != nil {
			return nil, fmt.Errorf("render %s: %w", s.path, err)
		}
		files = append(files, File{
			Path: s.path, Mode: s.mode, Owner: s.owner, Secret: s.secret,
			Affects: s.affects, Content: buf.Bytes(),
		})
	}
	return files, nil
}
