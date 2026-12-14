// Package abctl talks to a running Analog_Bridge: remote-control commands
// over UDP, and its ABInfo status file. Both verified in M0 (docs/M0-findings.md §5).
package abctl

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

// Info is /tmp/ABInfo_<USRP rxPort>.json. Every value is a string in the file.
type Info struct {
	AB struct {
		Version string `json:"version"`
	} `json:"ab"`
	UseEmulator string `json:"use_emulator"`
	Mute        string `json:"mute"`
	USRP        struct {
		RxPort string `json:"rx_port"`
		ToPCM  Shape  `json:"to_pcm"`  // DMR → analog
		ToAMBE Shape  `json:"to_ambe"` // analog → DMR
	} `json:"usrp"`
	TLV struct {
		RxPort   string `json:"rx_port"`
		AmbeMode string `json:"ambe_mode"`
	} `json:"tlv"`
	Digital struct {
		GW  string `json:"gw"`
		Rpt string `json:"rpt"`
		TG  string `json:"tg"`
		TS  string `json:"ts"`
		CC  string `json:"cc"`
	} `json:"digital"`
	Modified time.Time `json:"modified"`
}

type Shape struct {
	Shape string `json:"shape"`
	Gain  string `json:"gain"`
}

// InfoPath is the status file for a USRP rx port.
func InfoPath(usrpRxPort int) string {
	return fmt.Sprintf("/tmp/ABInfo_%d.json", usrpRxPort)
}

// ReadInfo reads and parses the status file.
func ReadInfo(path string) (*Info, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var in Info
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st, err := os.Stat(path); err == nil {
		in.Modified = st.ModTime()
	}
	return &in, nil
}

// Send sends one remote-control command ("usrpGain=1.20") to Analog_Bridge's
// TLV rx port on loopback: 0x05, len, ascii.
func Send(tlvRxPort int, cmd string) error {
	if len(cmd) == 0 || len(cmd) > 255 {
		return fmt.Errorf("remote command must be 1–255 bytes")
	}
	conn, err := net.Dial("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(tlvRxPort)))
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(append([]byte{0x05, byte(len(cmd))}, cmd...))
	return err
}

// MuteModes are the values Analog_Bridge accepts ("ON" is rejected).
var MuteModes = []string{"OFF", "USRP", "TLV", "BOTH"}

// LiveCommands maps a bridge.yaml key to the Analog_Bridge command that
// applies it without a restart. Keys not listed need `apply`.
// talkgroup.slot is deliberately absent: MMDVM_Bridge only passes the
// configured slot, so a live txTs change would send on a slot it drops.
func LiveCommands(c config.Config, key string) ([]string, bool) {
	f2 := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	agc := func(a []int) string {
		s := make([]string, len(a))
		for i, n := range a {
			s[i] = strconv.Itoa(n)
		}
		return strings.Join(s, ",")
	}
	switch key {
	case "talkgroup.tg":
		return []string{"txTg=" + strconv.Itoa(c.Talkgroup.TG)}, true
	case "audio.to_dmr.mode":
		return []string{"tlvAudio=" + c.Audio.ToDMR.Mode}, true
	case "audio.to_dmr.gain":
		return []string{"tlvGain=" + f2(c.Audio.ToDMR.Gain)}, true
	case "audio.to_analog.mode":
		return []string{"usrpAudio=" + c.Audio.ToAnalog.Mode}, true
	case "audio.to_analog.gain":
		return []string{"usrpGain=" + f2(c.Audio.ToAnalog.Gain)}, true
	case "audio.to_analog.agc":
		return []string{"agcUSRP=" + agc(c.Audio.ToAnalog.AGC)}, true
	case "audio.to_dmr", "audio.to_analog", "audio":
		var cmds []string
		for _, k := range []string{"audio.to_dmr.mode", "audio.to_dmr.gain", "audio.to_analog.mode", "audio.to_analog.gain", "audio.to_analog.agc"} {
			if strings.HasPrefix(k, key) {
				c2, _ := LiveCommands(c, k)
				cmds = append(cmds, c2...)
			}
		}
		return cmds, true
	}
	return nil, false
}

// Drift compares the running Analog_Bridge with bridge.yaml and returns the
// keys that differ ("unsaved changes"), with live and saved values.
func Drift(c config.Config, in *Info) map[string][2]string {
	d := map[string][2]string{}
	cmp := func(key, live, saved string) {
		if live != saved {
			d[key] = [2]string{live, saved}
		}
	}
	f2 := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	cmp("talkgroup.tg", in.Digital.TG, strconv.Itoa(c.Talkgroup.TG))
	cmp("talkgroup.slot", in.Digital.TS, strconv.Itoa(c.Talkgroup.Slot))
	cmp("audio.to_dmr.mode", in.USRP.ToAMBE.Shape, c.Audio.ToDMR.Mode)
	cmp("audio.to_dmr.gain", in.USRP.ToAMBE.Gain, f2(c.Audio.ToDMR.Gain))
	cmp("audio.to_analog.mode", in.USRP.ToPCM.Shape, c.Audio.ToAnalog.Mode)
	cmp("audio.to_analog.gain", in.USRP.ToPCM.Gain, f2(c.Audio.ToAnalog.Gain))
	cmp("mute", in.Mute, "OFF")
	return d
}
