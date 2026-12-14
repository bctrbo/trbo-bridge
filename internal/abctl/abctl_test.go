package abctl

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

func TestSendWireFormat(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	port := pc.LocalAddr().(*net.UDPAddr).Port
	if err := Send(port, "usrpGain=1.20"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 300)
	n, _, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0x05, 13}, "usrpGain=1.20"...)
	if string(buf[:n]) != string(want) {
		t.Errorf("got %q, want %q", buf[:n], want)
	}
}

// Sample from the box (M0), after remote commands.
const sample = `{"ab":{"version":"1.6.4","date":"Sat May 15 08:48:27 EDT 2021"},"dv3000":{"ip":"127.0.0.1","port":"2460","use_serial":"false"},"use_fallback":"true","use_emulator":"true","mute":"OFF","usrp":{"ip":"127.0.0.1","rx_port":"34001","tx_port":"32001","ping":"10","to_pcm":{"shape":"AUDIO_USE_GAIN","gain":"1.60"},"to_ambe":{"shape":"AUDIO_USE_GAIN","gain":"1.40"}},"tlv":{"ip":"127.0.0.1","tx_port":"31103","rx_port":"31100","ambe_size":"72","ambe_mode":"DMR"},"digital":{"gw":"13027998","rpt":"13027999","tg":"8772","ts":"2","cc":"1","call":"13027998"},"last_tune":""}`

func TestDrift(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ABInfo_34001.json")
	os.WriteFile(p, []byte(sample), 0o644)
	in, err := ReadInfo(p)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.Talkgroup.TG = 8772
	if d := Drift(c, in); len(d) != 0 {
		t.Errorf("unexpected drift: %v", d)
	}
	c.Audio.ToAnalog.Gain = 2.5
	d := Drift(c, in)
	if v, ok := d["audio.to_analog.gain"]; !ok || v != [2]string{"1.60", "2.50"} {
		t.Errorf("drift: %v", d)
	}
}

func TestLiveCommands(t *testing.T) {
	c := config.Defaults()
	c.Talkgroup.TG = 8772
	if cmds, ok := LiveCommands(c, "talkgroup.tg"); !ok || cmds[0] != "txTg=8772" {
		t.Errorf("tg: %v %v", cmds, ok)
	}
	if cmds, ok := LiveCommands(c, "audio.to_analog"); !ok || len(cmds) != 3 || cmds[2] != "agcUSRP=-20,10,100" {
		t.Errorf("to_analog: %v", cmds)
	}
	for _, k := range []string{"talkgroup.slot", "talkgroup.min_tx_ms", "server.port", "identity.radio_id"} {
		if _, ok := LiveCommands(c, k); ok {
			t.Errorf("%s must not be live", k)
		}
	}
}
