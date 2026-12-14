package steps

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/ve7ka/trbo-bridge/internal/render"
	"github.com/ve7ka/trbo-bridge/internal/state"
)

// Uninstall puts the machine back the way state.json says it was: units
// stopped and removed, rendered files and binaries removed or restored from
// backup, the modules.conf line restored, Asterisk restarted. bridge.yaml,
// the secret and the backups stay unless purge is set. Packages stay: other
// software may need them.
func Uninstall(e *Env, purge bool) ([]Result, error) {
	var results []Result
	add := func(step, status, detail string) { results = append(results, Result{step, status, detail}) }

	units := append([]string{}, render.Units...)
	for i := len(units) - 1; i >= 0; i-- {
		_, _ = e.run("systemctl", "disable", "--now", units[i])
	}
	_, _ = e.run("nft", "delete", "table", "inet", "trbo_bridge")
	webWasOn := e.Sys.Exists(render.ApacheEnabled)
	if webWasOn {
		_, _ = e.run("a2disconf", "-q", "trbo-bridge")
	}
	add("services", "applied", "stopped and disabled "+strings.Join(units, ", "))

	paths := make([]string, 0, len(e.State.Files))
	for p := range e.State.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var restored, removed []string
	for _, p := range paths {
		f := e.State.Files[p]
		switch {
		case f.Kind == "edited":
			if err := e.unedit(p, f); err != nil {
				add("files", "failed", err.Error())
				return results, err
			}
			restored = append(restored, p)
		case f.Backup != "":
			data, err := e.Sys.ReadFile(f.Backup)
			if err != nil {
				add("files", "failed", err.Error())
				return results, fmt.Errorf("restoring %s: %w", p, err)
			}
			st, err := os.Stat(e.Sys.P(f.Backup))
			if err != nil {
				return results, err
			}
			if err := e.Sys.WriteFile(p, data, st.Mode().Perm(), f.Owner); err != nil {
				return results, err
			}
			restored = append(restored, p)
		default:
			if err := e.Sys.Remove(p); err != nil {
				return results, err
			}
			removed = append(removed, p)
		}
		delete(e.State.Files, p)
		if err := e.State.Save(e.Sys); err != nil {
			return results, err
		}
	}
	add("files", "applied", fmt.Sprintf("removed %d, restored %d (%s)", len(removed), len(restored), strings.Join(restored, ", ")))

	_, _ = e.run("systemctl", "daemon-reload")
	if webWasOn {
		if _, err := e.run("systemctl", "reload", "apache2"); err != nil {
			add("apache", "failed", err.Error())
		} else {
			add("apache", "applied", "web page removed from Apache")
		}
	}
	if _, err := e.run("systemctl", "restart", "asterisk"); err != nil {
		add("asterisk", "failed", err.Error())
	} else {
		add("asterisk", "applied", "restarted without the bridge node and chan_usrp")
	}

	// Directories we created, deepest first; non-empty ones stay.
	dirs := append([]string{}, e.State.Dirs...)
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		_ = os.Remove(e.Sys.P(d))
	}

	if purge {
		if err := e.Sys.RemoveAll("/etc/trbo-bridge"); err != nil {
			return results, err
		}
		add("config", "applied", "removed /etc/trbo-bridge")
	} else {
		if err := e.Sys.Remove(state.Path); err != nil {
			return results, err
		}
		add("config", "checked", "kept bridge.yaml, the server secret and "+state.BackupDir)
	}
	return results, nil
}

// unedit reverses the marked modules.conf change without touching any other
// line, so edits made since (by asl-menu, say) survive.
func (e *Env) unedit(p string, f state.File) error {
	data, err := e.Sys.ReadFile(p)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	orig := append([]string{}, f.OrigLines...)
	out := lines[:0]
	for _, line := range lines {
		if !strings.Contains(line, UsrpMarker) {
			out = append(out, line)
			continue
		}
		if len(orig) > 0 {
			out = append(out, orig[0])
			orig = orig[1:]
		}
		// A line we appended (no original) is simply dropped.
	}
	owner := f.Owner
	if owner == "" {
		owner = "asterisk:asterisk"
	}
	return e.Sys.WriteFile(p, []byte(strings.Join(out, "\n")), 0o644, owner)
}
