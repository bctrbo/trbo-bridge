package config

import (
	"fmt"
	"regexp"
	"strings"
)

// FieldError is one problem with one key, addressed by its dotted path.
type FieldError struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

func (e FieldError) Error() string { return e.Key + ": " + e.Message }

// ValidationError collects every FieldError, so the user sees them all at once.
type ValidationError struct {
	Fields []FieldError `json:"fields"`
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Error()
	}
	return "invalid bridge.yaml: " + strings.Join(parts, "; ")
}

var (
	callsignRe = regexp.MustCompile(`^[A-Z0-9]{3,8}$`)
	hostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

// Audio modes Analog_Bridge accepts, per direction.
var (
	ToDMRModes    = []string{"AUDIO_UNITY", "AUDIO_USE_GAIN", "AUDIO_BPF"}
	ToAnalogModes = []string{"AUDIO_UNITY", "AUDIO_USE_GAIN", "AUDIO_USE_AGC"}
)

// Validate checks every field. It returns *ValidationError, or nil.
func (c Config) Validate() error {
	var errs []FieldError
	add := func(key, format string, a ...any) {
		errs = append(errs, FieldError{Key: key, Message: fmt.Sprintf(format, a...)})
	}

	// identity
	if !callsignRe.MatchString(c.Identity.Callsign) {
		add("identity.callsign", "must be 3–8 upper-case letters and digits, got %q", c.Identity.Callsign)
	}
	// radio_id is a 32-bit HBP peer ID; dmr_id a 24-bit DMR source ID. Lengths vary: BC-TRBO issues
	// 8-digit IDs such as 13027998, others use 7-digit IDs or 9-digit ID+SSID.
	if c.Identity.RadioID < 1 || c.Identity.RadioID > 4294967295 {
		add("identity.radio_id", "must be the radio ID the server registered (1–4294967295), got %d", c.Identity.RadioID)
	}
	if c.Identity.SourceID != 0 && (c.Identity.SourceID < 1 || c.Identity.SourceID > MaxDMRID) {
		add("identity.source_id", "must be a DMR ID (1–%d), got %d", MaxDMRID, c.Identity.SourceID)
	}
	if c.Identity.SourceID == 0 && c.Identity.RadioID > MaxDMRID {
		add("identity.source_id", "radio_id %d is longer than a DMR source ID (max %d, e.g. a 9-digit ID+SSID): set source_id to the 7-digit ID",
			c.Identity.RadioID, MaxDMRID)
	}
	for _, f := range []struct{ key, v string }{
		{"identity.location", c.Identity.Location},
		{"identity.description", c.Identity.Description},
	} {
		if strings.ContainsAny(f.v, "\r\n;#") {
			add(f.key, "must not contain newlines, ';' or '#'")
		}
		if len(f.v) > 50 {
			add(f.key, "must be at most 50 characters")
		}
	}

	// server
	if !hostnameRe.MatchString(c.Server.Address) {
		add("server.address", "must be a hostname or IP address, got %q", c.Server.Address)
	}
	checkPort := func(key string, p int) {
		if p < 1 || p > 65535 {
			add(key, "must be a UDP port 1–65535, got %d", p)
		}
	}
	checkPort("server.port", c.Server.Port)
	checkPort("server.local_port", c.Server.LocalPort)
	if c.Server.PasswordFile == "" || !strings.HasPrefix(c.Server.PasswordFile, "/") {
		add("server.password_file", "must be an absolute path")
	}
	if c.Server.Jitter < 0 || c.Server.Jitter > 2000 {
		add("server.jitter", "must be 0–2000 ms, got %d", c.Server.Jitter)
	}
	if reserved[c.Server.LocalPort] {
		add("server.local_port", "%d is used by the bridge internally", c.Server.LocalPort)
	}

	// talkgroup
	if c.Talkgroup.TG < 1 || c.Talkgroup.TG > 16777215 {
		add("talkgroup.tg", "must be 1–16777215, got %d", c.Talkgroup.TG)
	}
	if c.Talkgroup.Slot != Slot {
		add("talkgroup.slot", "must be %d, got %d: MMDVM_Bridge silently drops everything on TS1. "+
			"Run `trbo-bridge set talkgroup.slot=2`, `trbo-bridge apply`, and set the bridge to TS2 on the server",
			Slot, c.Talkgroup.Slot)
	}
	if c.Talkgroup.ColorCode < 0 || c.Talkgroup.ColorCode > 15 {
		add("talkgroup.color_code", "must be 0–15, got %d", c.Talkgroup.ColorCode)
	}
	if c.Talkgroup.MinTxMS < 0 || c.Talkgroup.MinTxMS > 10000 {
		add("talkgroup.min_tx_ms", "must be 0–10000, got %d", c.Talkgroup.MinTxMS)
	}

	// audio
	checkPath := func(key string, p AudioPath, modes []string, wantAGC bool) {
		if !contains(modes, p.Mode) {
			add(key+".mode", "must be one of %s, got %q", strings.Join(modes, ", "), p.Mode)
		}
		if p.Gain < 0 || p.Gain > 5 {
			add(key+".gain", "must be 0.0–5.0, got %g", p.Gain)
		}
		if !wantAGC && len(p.AGC) > 0 {
			add(key+".agc", "is not used in this direction")
		}
		if wantAGC && len(p.AGC) != 3 {
			add(key+".agc", "must be [threshold_db, slope_db, decay_ms]")
		}
	}
	checkPath("audio.to_dmr", c.Audio.ToDMR, ToDMRModes, false)
	checkPath("audio.to_analog", c.Audio.ToAnalog, ToAnalogModes, true)

	// asl
	if c.ASL.RadioNode < 1000 {
		add("asl.radio_node", "must be an ASL node number, got %d", c.ASL.RadioNode)
	}
	if c.ASL.PrivateNode < 1000 {
		add("asl.private_node", "must be an ASL node number, got %d", c.ASL.PrivateNode)
	}
	if c.ASL.PrivateNode == c.ASL.RadioNode {
		add("asl.private_node", "must differ from asl.radio_node")
	}

	// vocoder
	switch c.Vocoder.Type {
	case "emulator":
	case "dv3000":
		if !strings.HasPrefix(c.Vocoder.DV3000.Device, "/dev/") {
			add("vocoder.dv3000.device", "must be a /dev path, got %q", c.Vocoder.DV3000.Device)
		}
		if c.Vocoder.DV3000.Baud != 230400 && c.Vocoder.DV3000.Baud != 460800 {
			add("vocoder.dv3000.baud", "must be 230400 or 460800, got %d", c.Vocoder.DV3000.Baud)
		}
	default:
		add("vocoder.type", "must be emulator or dv3000, got %q", c.Vocoder.Type)
	}

	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	return nil
}

// reserved are the loopback ports the bridge uses internally (fixed, not
// user-editable). Kept here so validation can refuse collisions.
var reserved = map[int]bool{2470: true, 31100: true, 31103: true, 32001: true, 34001: true}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
