// Package steps is the installer: an ordered list of steps, each a Check
// (is this already done?) and an Apply (do it). Running the list again skips
// whatever is done, so an interrupted install resumes cleanly.
package steps

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/system"
)

// Env is everything a step needs.
type Env struct {
	Ctx      context.Context
	Sys      *system.System
	State    *state.State
	Cfg      config.Config
	Secret   string
	Pins     fetch.Pins
	Arch     string
	Codename string // set by preflight, e.g. trixie
	Download *fetch.Downloader
	Version  string
	Log      func(format string, a ...any)
	// Self returns this program's own binary, which install copies to
	// render.Program for the web unit. Nil: leave the installed one alone.
	Self func() ([]byte, error)

	// Restart collects the services whose files changed in this run.
	Restart map[string]bool
	// Warnings collects problems that do not stop the install.
	Warnings []string
	// Since is when Services (re)started units in this run. Verify ignores
	// older MMDVM_Bridge log lines only if MMDVM_Bridge was among them.
	Since          time.Time
	RestartedMMDVM bool
	// Settle is how long verify waits for login and the ASL link.
	Settle time.Duration
}

func (e *Env) logf(format string, a ...any) {
	if e.Log != nil {
		e.Log(format, a...)
	}
}

func (e *Env) warn(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	e.Warnings = append(e.Warnings, msg)
	e.logf("warning: %s", msg)
}

func (e *Env) run(name string, args ...string) (string, error) {
	return e.Sys.Run.Run(e.Ctx, name, args...)
}

func (e *Env) markRestart(svcs ...string) {
	if e.Restart == nil {
		e.Restart = map[string]bool{}
	}
	for _, s := range svcs {
		e.Restart[s] = true
	}
}

// Step is one unit of work.
type Step struct {
	Name string
	// Check reports whether the step is done. detail says what was found.
	Check func(*Env) (done bool, detail string, err error)
	// Apply does the work. Nil for check-only steps (preflight, verify).
	Apply func(*Env) error
}

// Result is what happened to one step.
type Result struct {
	Step   string `json:"step"`
	Status string `json:"status"` // done | applied | failed | checked
	Detail string `json:"detail,omitempty"`
}

// Run executes steps in order and stops at the first failure.
func Run(e *Env, list []Step) ([]Result, error) {
	var results []Result
	for _, s := range list {
		e.logf("[%s]", s.Name)
		done, detail, err := s.Check(e)
		if err != nil {
			results = append(results, Result{s.Name, "failed", err.Error()})
			return results, fmt.Errorf("%s: %w", s.Name, err)
		}
		if s.Apply == nil {
			results = append(results, Result{s.Name, "checked", detail})
			continue
		}
		if done {
			results = append(results, Result{s.Name, "done", detail})
			continue
		}
		if err := s.Apply(e); err != nil {
			results = append(results, Result{s.Name, "failed", err.Error()})
			_ = e.State.Save(e.Sys)
			return results, fmt.Errorf("%s: %w", s.Name, err)
		}
		if err := e.State.Save(e.Sys); err != nil {
			return results, err
		}
		done, detail, err = s.Check(e)
		if err != nil || !done {
			if err == nil {
				err = fmt.Errorf("still not done after applying: %s", detail)
			}
			results = append(results, Result{s.Name, "failed", err.Error()})
			return results, fmt.Errorf("%s: %w", s.Name, err)
		}
		results = append(results, Result{s.Name, "applied", detail})
	}
	return results, nil
}

// InstallSteps is the whole install, in order.
func InstallSteps() []Step {
	return []Step{
		Preflight(),
		Packages(),
		Binaries(),
		MD380Emu(),
		Program(),
		Dirs(),
		Rendered(),
		ModulesConf(),
		Services(),
		Verify(),
	}
}

// ApplySteps re-renders from bridge.yaml and restarts only what changed.
func ApplySteps() []Step {
	return []Step{Rendered(), Services(), Verify()}
}

// rendered returns the files for the current config.
func (e *Env) rendered() ([]render.File, error) {
	return render.Render(e.Cfg, e.Secret, e.Pins)
}

// reloadApache reloads Apache gracefully, so asl-web-ui and allmon3 keep
// running. If the reload stops it, it restarts Apache once. Seen on a Pi
// after an apt upgrade of Apache without a restart: the old server process
// loaded the new mod_headers.so on reload and exited. The config itself had
// passed apache2ctl configtest.
func (e *Env) reloadApache() error {
	if out, err := e.run("systemctl", "reload", "apache2"); err != nil {
		return fmt.Errorf("systemctl reload apache2: %v: %s", err, strings.TrimSpace(out))
	}
	wait := 2 * time.Second // the failed reload exits within a second
	if e.Settle > 0 && e.Settle < wait {
		wait = e.Settle // tests
	}
	time.Sleep(wait)
	if out, _ := e.run("systemctl", "is-active", "apache2"); strings.TrimSpace(out) == "active" {
		return nil
	}
	e.logf("apache2 stopped on reload (was Apache upgraded without a restart?); restarting it")
	if out, err := e.run("systemctl", "restart", "apache2"); err != nil {
		return fmt.Errorf("Apache stopped on reload and did not restart: %v: %s (journalctl -u apache2)", err, strings.TrimSpace(out))
	}
	return nil
}
