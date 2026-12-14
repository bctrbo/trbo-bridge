// Package logs reads the DVSwitch log files. The line formats are the ones
// captured on hardware in M0 (docs/M0-findings.md §5); nothing here is guessed.
package logs

import (
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	MMDVMDir         = "/var/log/mmdvm"
	AnalogBridgeFile = "/var/log/dvswitch/Analog_Bridge.log"
)

// MMDVMFile is MMDVM_Bridge's log for a day (it names and stamps in UTC).
func MMDVMFile(t time.Time) string {
	return path.Join(MMDVMDir, "MMDVM_Bridge-"+t.UTC().Format("2006-01-02")+".log")
}

// ReadMMDVM returns MMDVM_Bridge's log since the process last started. It
// writes one file per UTC day, and only creates the day's file when it next
// logs something, so a bridge that logged in yesterday has its login line in
// an older file: read back from the newest file to the one with the last
// "is starting" (at most 31 files). fsys is the log directory.
func ReadMMDVM(fsys fs.FS) string {
	names, _ := fs.Glob(fsys, "MMDVM_Bridge-*.log")
	sort.Strings(names) // dates sort as text
	var parts []string
	for i := len(names) - 1; i >= 0 && len(parts) < 31; i-- {
		data, err := fs.ReadFile(fsys, names[i])
		if err != nil {
			continue
		}
		parts = append([]string{string(data)}, parts...)
		if strings.Contains(string(data), " is starting") {
			break
		}
	}
	return strings.Join(parts, "")
}

// RecentMMDVM is the newest two MMDVM_Bridge log files, for the last calls:
// they are worth showing even from before a restart, and across midnight UTC.
func RecentMMDVM(fsys fs.FS) string {
	names, _ := fs.Glob(fsys, "MMDVM_Bridge-*.log")
	sort.Strings(names)
	if len(names) > 2 {
		names = names[len(names)-2:]
	}
	var b strings.Builder
	for _, n := range names {
		data, _ := fs.ReadFile(fsys, n)
		b.Write(data)
	}
	return b.String()
}

// NewestMMDVM is the newest MMDVM_Bridge log file name in fsys, or "".
func NewestMMDVM(fsys fs.FS) string {
	names, _ := fs.Glob(fsys, "MMDVM_Bridge-*.log")
	sort.Strings(names)
	if len(names) == 0 {
		return ""
	}
	return path.Join(MMDVMDir, names[len(names)-1])
}

// Login verdicts.
const (
	LoggedIn = "logged in"
	Rejected = "rejected"
	NoReply  = "no reply"
	Unknown  = "no reply yet"
)

// Call is one transmission.
type Call struct {
	Start    time.Time `json:"start"`
	Src      int64     `json:"src"`
	TG       int64     `json:"tg"`
	Slot     int       `json:"slot"`
	Seconds  float64   `json:"seconds,omitempty"`
	LossPct  float64   `json:"loss_pct,omitempty"`
	Finished bool      `json:"finished"`
}

// Summary is what the MMDVM_Bridge log says.
type Summary struct {
	Login   string    `json:"login"`
	LoginAt time.Time `json:"login_at,omitzero"`
	LastIn  *Call     `json:"last_from_dmr,omitempty"` // DMR → analog
	LastOut *Call     `json:"last_to_dmr,omitempty"`   // analog → DMR
}

var (
	reIn     = regexp.MustCompile(`DMR Slot (\d), received network voice header from (\d+) to TG (\d+)`)
	reInEnd  = regexp.MustCompile(`DMR Slot (\d), received network end of voice transmission, ([\d.]+) seconds, ([\d.]+)% packet loss`)
	reOut    = regexp.MustCompile(`DMR, Begin TX: src=(\d+) rpt=\d+ dst=(\d+) slot=(\d)`)
	reOutEnd = regexp.MustCompile(`DMR, TX state = OFF, DMR frame count was (\d+) frames`)
)

// Time parses the stamp of a line like "M: 2026-12-13 22:21:24.587 ...".
func Time(line string) (time.Time, bool) {
	if len(line) < 26 || line[1] != ':' {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02 15:04:05.000", line[3:26])
	return t, err == nil
}

// ParseMMDVM reads a log, ignoring lines before since (zero: all lines). The
// login verdict is the latest of success, failure or timeout since the last
// "MMDVM_Bridge-… is starting" (a failed login is followed at once by
// "Opening DMR Network" again, so that line cannot be the reset).
func ParseMMDVM(text string, since time.Time) Summary {
	s := Summary{Login: Unknown}
	for _, line := range strings.Split(text, "\n") {
		t, ok := Time(line)
		if !ok || (!since.IsZero() && t.Before(since)) {
			continue
		}
		switch {
		case strings.HasSuffix(line, " is starting") && strings.Contains(line, "MMDVM_Bridge"):
			// A new process: an earlier verdict was the old one's.
			s.Login, s.LoginAt = Unknown, time.Time{}
		case strings.Contains(line, "Logged into the master successfully"):
			s.Login, s.LoginAt = LoggedIn, t
		case strings.Contains(line, "Login to the master has failed"):
			s.Login, s.LoginAt = Rejected, t
		case strings.Contains(line, "Connection to the master has timed out"):
			s.Login, s.LoginAt = NoReply, t
		}
		if m := reIn.FindStringSubmatch(line); m != nil {
			s.LastIn = &Call{Start: t, Slot: atoi(m[1]), Src: atoi64(m[2]), TG: atoi64(m[3])}
		} else if m := reInEnd.FindStringSubmatch(line); m != nil && s.LastIn != nil {
			s.LastIn.Seconds, _ = strconv.ParseFloat(m[2], 64)
			s.LastIn.LossPct, _ = strconv.ParseFloat(m[3], 64)
			s.LastIn.Finished = true
		} else if m := reOut.FindStringSubmatch(line); m != nil {
			s.LastOut = &Call{Start: t, Src: atoi64(m[1]), TG: atoi64(m[2]), Slot: atoi(m[3])}
		} else if m := reOutEnd.FindStringSubmatch(line); m != nil && s.LastOut != nil {
			s.LastOut.Seconds = float64(atoi(m[1])) * 0.06 // DMR voice frames are 60 ms (1002 frames = 60 s in M0)
			s.LastOut.Finished = true
		}
	}
	return s
}

func atoi(s string) int     { n, _ := strconv.Atoi(s); return n }
func atoi64(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

// Tail returns the last n lines of text.
func Tail(text string, n int) []string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
