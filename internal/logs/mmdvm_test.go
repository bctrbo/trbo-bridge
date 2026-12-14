package logs

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// Lines copied from the box in M0 (BC-TRBO ng1, 2026-12-13).
const sample = `M: 2026-12-13 22:21:14.571 DMR, Opening DMR Network
D: 2026-12-13 22:21:24.577 DMR, Sending authorisation
M: 2026-12-13 22:21:24.587 DMR, Logged into the master successfully: ng1.bctrbo.net:56001
M: 2026-12-13 22:27:12.165 DMR, TX state = ON
I: 2026-12-13 22:27:12.165 DMR, Begin TX: src=13027998 rpt=13027999 dst=8772 slot=2 cc=1 metadata=13027998
M: 2026-12-13 22:27:30.165 DMR, TX state = OFF, DMR frame count was 302 frames
M: 2026-12-13 22:28:33.107 DMR Slot 2, received network voice header from 3027005 to TG 103027
D: 2026-12-13 22:28:34.711 DMR Slot 2, lost audio for 363ms filling in
M: 2026-12-13 22:28:35.440 DMR Slot 2, received network end of voice transmission, 2.3 seconds, 17% packet loss, BER: 0.0%
`

func TestParseMMDVM(t *testing.T) {
	s := ParseMMDVM(sample, time.Time{})
	if s.Login != LoggedIn {
		t.Errorf("login %q", s.Login)
	}
	if s.LastOut == nil || s.LastOut.TG != 8772 || s.LastOut.Src != 13027998 || s.LastOut.Slot != 2 || !s.LastOut.Finished {
		t.Errorf("out %+v", s.LastOut)
	}
	if d := s.LastOut.Seconds; d < 18.1 || d > 18.2 {
		t.Errorf("out seconds %v", d)
	}
	if s.LastIn == nil || s.LastIn.TG != 103027 || s.LastIn.Src != 3027005 || s.LastIn.Seconds != 2.3 || s.LastIn.LossPct != 17 {
		t.Errorf("in %+v", s.LastIn)
	}
}

func TestLoginLatestWins(t *testing.T) {
	text := sample + `E: 2026-12-13 22:30:00.000 DMR, Login to the master has failed, retrying network ...
M: 2026-12-13 22:30:00.000 DMR, Opening DMR Network
`
	if got := ParseMMDVM(text, time.Time{}).Login; got != Rejected {
		t.Errorf("got %s", got)
	}
	since := time.Date(2026, 12, 13, 22, 31, 0, 0, time.UTC)
	if got := ParseMMDVM(text, since).Login; got != Unknown {
		t.Errorf("since: got %s", got)
	}
	text += "E: 2026-12-13 22:32:00.000 DMR, Connection to the master has timed out, retrying connection\n"
	if got := ParseMMDVM(text, since).Login; got != NoReply {
		t.Errorf("timeout: got %s", got)
	}
}

// On the box (2026-12-13) the old process logged in 0.6 s before it was
// restarted, in the same second the restart began.
func TestRestartResetsLogin(t *testing.T) {
	text := sample + `M: 2026-12-13 22:40:14.278 DMR, Logged into the master successfully: ng1.bctrbo.net:56001
I: 2026-12-13 22:40:15.261 MMDVM_Bridge-20210520_V1.6.8 exited on receipt of SIGTERM
M: 2026-12-13 22:40:15.298 MMDVM_Bridge-20210520_V1.6.8 is starting
M: 2026-12-13 22:40:15.299 DMR, Opening DMR Network
`
	s := ParseMMDVM(text, time.Time{})
	if s.Login != Unknown {
		t.Errorf("got %s, want no verdict after a restart", s.Login)
	}
	if s.LastIn == nil || s.LastOut == nil {
		t.Error("calls before the restart must still be reported")
	}
}

// After midnight UTC the login line is in yesterday's file (M1 box, 2026-12-14).
func TestReadMMDVMAcrossDays(t *testing.T) {
	fsys := fstest.MapFS{
		"MMDVM_Bridge-2026-12-12.log": {Data: []byte("M: 2026-12-12 10:00:00.000 DMR, Logged into the master successfully: old\n")},
		"MMDVM_Bridge-2026-12-13.log": {Data: []byte("M: 2026-12-13 22:00:00.000 MMDVM_Bridge-20210520_V1.6.8 is starting\n" +
			"M: 2026-12-13 22:00:10.000 DMR, Logged into the master successfully: ng1\n")},
		"MMDVM_Bridge-2026-12-14.log": {Data: []byte("M: 2026-12-14 00:05:00.000 DMR Slot 2, received network voice header from 3027005 to TG 8772\n")},
	}
	text := ReadMMDVM(fsys)
	if strings.Contains(text, "old") {
		t.Error("read past the last start")
	}
	s := ParseMMDVM(text, time.Time{})
	if s.Login != LoggedIn || s.LastIn == nil || s.LastIn.TG != 8772 {
		t.Errorf("%+v", s)
	}
	// Calls from before the last start still count (newest two files).
	fsys["MMDVM_Bridge-2026-12-13.log"].Data = append([]byte("M: 2026-12-13 21:00:00.000 DMR, Begin TX: src=13027998 rpt=13027999 dst=8772 slot=2 cc=1\n"),
		fsys["MMDVM_Bridge-2026-12-13.log"].Data...)
	if r := ParseMMDVM(RecentMMDVM(fsys), time.Time{}); r.LastOut == nil || r.LastIn == nil {
		t.Errorf("recent calls: %+v", r)
	}
	if got := NewestMMDVM(fsys); got != MMDVMDir+"/MMDVM_Bridge-2026-12-14.log" {
		t.Errorf("newest %s", got)
	}
	if ReadMMDVM(fstest.MapFS{}) != "" {
		t.Error("empty dir")
	}
}
