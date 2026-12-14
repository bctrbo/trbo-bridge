package health

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/system"
)

type fake struct{ out map[string]string }

func (f fake) Run(_ context.Context, name string, args ...string) (string, error) {
	cmd := name + " " + strings.Join(args, " ")
	best, out := -1, ""
	for k, v := range f.out { // longest matching prefix wins
		if strings.HasPrefix(cmd, k) && len(k) > best {
			best, out = len(k), v
		}
	}
	return out, nil
}

func probe(t *testing.T, mmdvmLog string, out map[string]string) *Probe {
	root := t.TempDir()
	now := time.Date(2026, 12, 13, 23, 0, 0, 0, time.UTC)
	p := filepath.Join(root, "var/log/mmdvm/MMDVM_Bridge-2026-12-13.log")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(mmdvmLog), 0o644)
	doc, _ := os.ReadFile("../../examples/bridge.yaml")
	cfg, err := config.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	pins, _ := fetch.LoadPins()
	return &Probe{Ctx: context.Background(), Sys: &system.System{Root: root, Run: fake{out}, Now: func() time.Time { return now }},
		Cfg: cfg, Pins: pins, Arch: "amd64"}
}

func find(cs []Check, name string) Check {
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return Check{}
}

func TestDoctorFromLogs(t *testing.T) {
	log := `M: 2026-12-13 22:21:24.587 DMR, Logged into the master successfully: ng1.bctrbo.net:56001
M: 2026-12-13 22:28:33.107 DMR Slot 2, received network voice header from 3020127 to TG 103027
M: 2026-12-13 22:28:35.440 DMR Slot 2, received network end of voice transmission, 2.3 seconds, 0% packet loss, BER: 0.0%
`
	p := probe(t, log, map[string]string{
		"systemctl show -p ActiveState,ActiveEnterTimestamp,NRestarts,ExecMainStatus trbo-analog-bridge": "ActiveState=failed\nExecMainStatus=254\n",
		"systemctl show": "ActiveState=active\nExecMainStatus=0\n",
	})
	cs := p.Doctor(nil)
	if c := find(cs, "server login"); c.Status != "ok" {
		t.Errorf("login: %+v", c)
	}
	if c := find(cs, "talkgroup lock"); c.Status != "warn" || !strings.Contains(c.Detail, "TG 103027") {
		t.Errorf("tg lock: %+v", c)
	}
	if c := find(cs, "trbo-analog-bridge.service"); c.Status != "fail" || !strings.Contains(c.Detail, "repeater ID equals its source ID") {
		t.Errorf("exit 254: %+v", c)
	}
	if c := find(cs, "chan_usrp"); c.Status != "skip" {
		t.Errorf("non-root chan_usrp should be skipped: %+v", c)
	}
}

func TestDoctorRejected(t *testing.T) {
	log := `E: 2026-12-13 22:21:58.212 DMR, Login to the master has failed, retrying network ...
M: 2026-12-13 22:21:58.212 DMR, Opening DMR Network
`
	p := probe(t, log, map[string]string{"systemctl show": "ActiveState=active\n"})
	if c := find(p.Doctor(nil), "server login"); c.Status != "fail" || !strings.Contains(c.Detail, "rejected") {
		t.Errorf("%+v", c)
	}
}
