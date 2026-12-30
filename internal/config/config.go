// Package config holds the bridge.yaml schema: loading, defaults, validation,
// dotted-key get/set that keeps comments, and the server secret.
package config

import (
	"bytes"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// SchemaVersion is the bridge.yaml schema this binary reads and writes.
const SchemaVersion = 1

// Default paths.
const (
	DefaultDir        = "/etc/trbo-bridge"
	DefaultConfigPath = DefaultDir + "/bridge.yaml"
	DefaultSecretPath = DefaultDir + "/server.secret"
)

// Config is the whole of bridge.yaml. It is the only source of truth: every
// rendered file is derived from it, and nothing is ever parsed back.
type Config struct {
	Schema    int       `yaml:"schema" json:"schema"`
	Identity  Identity  `yaml:"identity" json:"identity"`
	Server    Server    `yaml:"server" json:"server"`
	Talkgroup Talkgroup `yaml:"talkgroup" json:"talkgroup"`
	Audio     Audio     `yaml:"audio" json:"audio"`
	ASL       ASL       `yaml:"asl" json:"asl"`
	Vocoder   Vocoder   `yaml:"vocoder" json:"vocoder"`
}

type Identity struct {
	Callsign    string `yaml:"callsign" json:"callsign"`
	RadioID     int64  `yaml:"radio_id" json:"radio_id"`                       // the ID registered with the server and radioid.net: MMDVM_Bridge Id and, by default, the source of analog calls
	SourceID    int64  `yaml:"source_id,omitempty" json:"source_id,omitempty"` // optional: source ID of analog calls when radio_id is not a valid 24-bit DMR ID
	Location    string `yaml:"location" json:"location"`
	Description string `yaml:"description" json:"description"`
}

// Server is MMDVM_Bridge [DMR Network]. The password is never here: only the
// path to the file that holds it.
type Server struct {
	Address      string `yaml:"address" json:"address"`
	Port         int    `yaml:"port" json:"port"`
	PasswordFile string `yaml:"password_file" json:"password_file"`
	LocalPort    int    `yaml:"local_port" json:"local_port"`
	Jitter       int    `yaml:"jitter" json:"jitter"`
}

type Talkgroup struct {
	TG        int `yaml:"tg" json:"tg"`     // Analog_Bridge txTg
	Slot      int `yaml:"slot" json:"slot"` // always 2 (see Slot); Analog_Bridge txTs
	ColorCode int `yaml:"color_code" json:"color_code"`
	MinTxMS   int `yaml:"min_tx_ms" json:"min_tx_ms"` // Analog_Bridge minTxTimeMS (restart-only, no live command)
}

type Audio struct {
	ToDMR    AudioPath `yaml:"to_dmr" json:"to_dmr"`       // Analog_Bridge tlvAudio / tlvGain
	ToAnalog AudioPath `yaml:"to_analog" json:"to_analog"` // Analog_Bridge usrpAudio / usrpGain / usrpAGC
}

type AudioPath struct {
	Mode string  `yaml:"mode" json:"mode"`
	Gain float64 `yaml:"gain" json:"gain"`
	AGC  []int   `yaml:"agc,omitempty,flow" json:"agc,omitempty"` // threshold dB, slope dB, decay ms
}

type ASL struct {
	RadioNode   int `yaml:"radio_node" json:"radio_node"`
	PrivateNode int `yaml:"private_node" json:"private_node"`
}

type Vocoder struct {
	Type   string `yaml:"type" json:"type"` // emulator | dv3000
	DV3000 DV3000 `yaml:"dv3000" json:"dv3000"`
}

type DV3000 struct {
	Device string `yaml:"device" json:"device"`
	Baud   int    `yaml:"baud" json:"baud"`
}

// Defaults returns a config with every field that has a sensible default set.
// Identity, server address and port, talkgroup and radio node have none.
func Defaults() Config {
	return Config{
		Schema: SchemaVersion,
		Server: Server{
			PasswordFile: DefaultSecretPath,
			LocalPort:    62032,
			Jitter:       360,
		},
		Talkgroup: Talkgroup{Slot: Slot, ColorCode: 1, MinTxMS: 2500},
		Audio: Audio{
			// To DMR: by ear on BC-TRBO in M0 (DVSwitch's AUDIO_UNITY was barely audible).
			// To analog: measured in M0 on a radio node calibrated to ASL's standard (a 1 kHz test tone at
			// 3 kHz deviation): 1.6 brings DMR speech peaks to about 3 kHz without driving the radio's limiter.
			// AUDIO_USE_AGC pins peaks near -5 dBFS whatever its settings, too hot for a calibrated node.
			ToDMR:    AudioPath{Mode: "AUDIO_USE_GAIN", Gain: 1.4},
			ToAnalog: AudioPath{Mode: "AUDIO_USE_GAIN", Gain: 1.6, AGC: []int{-20, 10, 100}},
		},
		ASL:     ASL{PrivateNode: 1998},
		Vocoder: Vocoder{Type: "emulator", DV3000: DV3000{Device: "/dev/ttyUSB0", Baud: 460800}},
	}
}

// Parse decodes bridge.yaml over the defaults. Unknown keys are an error, so a
// typo in a key name is caught rather than silently ignored.
func Parse(data []byte) (Config, error) {
	c := Defaults()
	c.Schema = 0 // the file must state its schema; the default must not stand in for it
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("bridge.yaml: %w", err)
	}
	if c.Schema != SchemaVersion {
		return Config{}, fmt.Errorf("bridge.yaml: schema %d is not supported (this version reads schema %d)", c.Schema, SchemaVersion)
	}
	return c, nil
}

// Load reads and parses a bridge.yaml file. It does not validate.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// Slot is the only timeslot the bridge can use. MMDVM_Bridge runs with Duplex=0
// (simplex), where it drops every TS1 frame, both ways, without logging it
// (found on VE7NWR-VHF, 2026-12-30; docs/M0-findings.md). The key stays in
// bridge.yaml so files written by older versions still load.
const Slot = 2

// MaxDMRID is the largest DMR source ID (24 bits).
const MaxDMRID = 16777215

// Source is the source ID of analog-originated calls (Analog_Bridge
// gatewayDmrId): source_id if set, else radio_id. On BC-TRBO the bridge shows up
// as itself, so radio_id is both the repeater and the caller.
func (id Identity) Source() int64 {
	if id.SourceID != 0 {
		return id.SourceID
	}
	return id.RadioID
}

// RepeaterField is Analog_Bridge repeaterID. It never reaches the network (the
// HBP peer ID is MMDVM_Bridge's Id: verified in M0 on BC-TRBO Call Watch), but
// Analog_Bridge exits 254 if it equals gatewayDmrId, so it is derived.
func (id Identity) RepeaterField() int64 {
	if id.Source() != id.RadioID {
		return id.RadioID
	}
	if id.RadioID < 4294967295 {
		return id.RadioID + 1
	}
	return id.RadioID - 1
}
