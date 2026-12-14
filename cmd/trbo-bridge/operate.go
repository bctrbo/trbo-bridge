package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/bctrbo/trbo-bridge/internal/abctl"
	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/health"
	"github.com/bctrbo/trbo-bridge/internal/logs"
	"github.com/bctrbo/trbo-bridge/internal/output"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/steps"
	"github.com/bctrbo/trbo-bridge/internal/system"
	"github.com/bctrbo/trbo-bridge/internal/web"
)

func (a *app) probe(ctx context.Context) (*health.Probe, error) {
	cfg, err := a.load()
	if err != nil {
		return nil, err
	}
	pins, err := fetch.LoadPins()
	if err != nil {
		return nil, err
	}
	return &health.Probe{Ctx: ctx, Sys: system.Real(), Cfg: cfg, Pins: pins, Arch: runtime.GOARCH, Root: os.Geteuid() == 0,
		CheckASL: func(ctx context.Context) error { return web.CheckASL(ctx, web.ASLSocket) }}, nil
}

func ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%.0fh ago", d.Hours())
	}
	return t.Local().Format("2006-01-02 15:04")
}

func callText(c *logs.Call) string {
	if c == nil {
		return "none today"
	}
	s := fmt.Sprintf("%s  src %d → TG %d TS%d", c.Start.Local().Format("15:04:05"), c.Src, c.TG, c.Slot)
	if c.Finished {
		s += fmt.Sprintf(", %.1f s", c.Seconds)
		if c.LossPct > 0 {
			s += fmt.Sprintf(", %.0f%% loss", c.LossPct)
		}
	} else {
		s += ", in progress"
	}
	return s + "  (" + ago(c.Start) + ")"
}

func (a *app) statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "health of services, server login, last calls each way, vocoder, ASL link",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			p, err := a.probe(context.Background())
			if err != nil {
				return err
			}
			s := p.GetStatus()
			var b strings.Builder
			for _, u := range s.Units {
				fmt.Fprintf(&b, "%-30s %-9s %s", u.Name, u.Active, ago(u.Since))
				if u.Restarts > 0 {
					fmt.Fprintf(&b, ", %d restarts", u.Restarts)
				}
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "\nserver      %s:%d  %s %s\n", s.Server.Address, s.Server.Port, s.Server.Login, ago(s.Server.Since))
			fmt.Fprintf(&b, "vocoder     %s, listening: %v\n", s.Vocoder.Type, s.Vocoder.Listening)
			link, radio := "unknown (needs root)", "unknown (needs root)"
			if s.ASL.Linked != nil {
				link = map[bool]string{true: "linked", false: "NOT linked"}[*s.ASL.Linked]
			}
			if s.ASL.RadioKeyed != nil {
				radio = map[bool]string{true: "signal present", false: "idle"}[*s.ASL.RadioKeyed]
			}
			fmt.Fprintf(&b, "asl         node %d ↔ %d %s; radio %s\n", s.ASL.PrivateNode, s.ASL.RadioNode, link, radio)
			fmt.Fprintf(&b, "to DMR      %s\n", callText(s.Calls.LastOut))
			fmt.Fprintf(&b, "from DMR    %s\n", callText(s.Calls.LastIn))
			if l := s.Live; l != nil {
				fmt.Fprintf(&b, "running     TG %s TS%s, to DMR %s %s, to analog %s %s, mute %s\n",
					l.TG, l.Slot, l.ToDMR.Shape, l.ToDMR.Gain, l.ToAnalog.Shape, l.ToAnalog.Gain, l.Mute)
				keys := make([]string, 0, len(l.Unsaved))
				for k := range l.Unsaved {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					fmt.Fprintf(&b, "  unsaved   %s: running %s, bridge.yaml %s\n", k, l.Unsaved[k][0], l.Unsaved[k][1])
				}
			}
			return a.out.Result(s, strings.TrimRight(b.String(), "\n"))
		},
	}
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "check everything and suggest fixes (run with sudo for every check)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			p, err := a.probe(context.Background())
			if err != nil {
				return err
			}
			var secretErr error
			if p.Root {
				_, secretErr = config.ReadSecret(p.Cfg.Server.PasswordFile)
			}
			checks := p.Doctor(secretErr)
			var b strings.Builder
			worst := "ok"
			rank := map[string]int{"ok": 0, "skip": 0, "warn": 1, "fail": 2}
			for _, c := range checks {
				mark := map[string]string{"ok": "  ok ", "warn": "WARN ", "fail": "FAIL ", "skip": "  -- "}[c.Status]
				fmt.Fprintf(&b, "%s %-28s %s\n", mark, c.Name, c.Detail)
				if c.Fix != "" && c.Status != "ok" {
					fmt.Fprintf(&b, "      %-28s → %s\n", "", c.Fix)
				}
				if rank[c.Status] > rank[worst] {
					worst = c.Status
				}
			}
			if err := a.out.Result(map[string]any{"result": worst, "checks": checks}, strings.TrimRight(b.String(), "\n")); err != nil {
				return err
			}
			if worst == "fail" {
				os.Exit(2)
			}
			return nil
		},
	}
}

// LogNames are the logs `logs` and the web page show, in order.
var LogNames = []string{"mmdvm", "analog", "emulator", "asterisk"}

// readLogs returns the last n lines of each named log ("" for all), with the
// server password redacted.
func (a *app) readLogs(ctx context.Context, which string, n int) (map[string][]string, []string, error) {
	sys := system.Real()
	cfg, _ := a.load()
	secret := ""
	if os.Geteuid() == 0 {
		secret, _ = config.ReadSecret(cfg.Server.PasswordFile)
	}
	read := func(f string) []string {
		data, err := sys.ReadFile(f)
		if err != nil {
			return []string{"(" + err.Error() + ")"}
		}
		return logs.Tail(string(data), n)
	}
	journal := func(unit string) []string {
		out, err := sys.Run.Run(ctx, "journalctl", "-u", unit, "-n", fmt.Sprint(n), "--no-pager", "-o", "short-iso")
		if err != nil {
			return []string{"(" + strings.TrimSpace(out) + ")"}
		}
		return logs.Tail(out, n)
	}
	nodeLines := func() []string {
		data, err := sys.ReadFile("/var/log/asterisk/messages.log")
		if err != nil {
			return []string{"(" + err.Error() + ")"}
		}
		var keep []string
		needles := []string{"usrp", "USRP", fmt.Sprint(cfg.ASL.PrivateNode), fmt.Sprint(cfg.ASL.RadioNode)}
		for _, line := range strings.Split(string(data), "\n") {
			for _, nd := range needles {
				if strings.Contains(line, nd) {
					keep = append(keep, line)
					break
				}
			}
		}
		return logs.Tail(strings.Join(keep, "\n"), n)
	}
	sources := map[string]func() []string{
		"analog": func() []string { return read(logs.AnalogBridgeFile) },
		"mmdvm": func() []string {
			f := logs.NewestMMDVM(os.DirFS(sys.P(logs.MMDVMDir)))
			if f == "" {
				return []string{"(no MMDVM_Bridge log in " + logs.MMDVMDir + ")"}
			}
			return read(f)
		},
		"emulator": func() []string { return journal(render.SvcEmulator) },
		"asterisk": nodeLines,
	}
	order := LogNames
	if which != "" {
		if _, ok := sources[which]; !ok {
			return nil, nil, output.Errorf("usage", "unknown log %q (analog, mmdvm, emulator, asterisk)", which)
		}
		order = []string{which}
	}
	result := map[string][]string{}
	for _, k := range order {
		lines := sources[k]()
		if secret != "" {
			for i := range lines {
				lines[i] = strings.ReplaceAll(lines[i], secret, "********")
			}
		}
		result[k] = lines
	}
	return result, order, nil
}

func (a *app) logsCmd() *cobra.Command {
	var n int
	cmd := &cobra.Command{
		Use:       "logs [analog|mmdvm|emulator|asterisk]",
		Short:     "recent log lines from each service (the server password is redacted)",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: LogNames,
		RunE: func(_ *cobra.Command, args []string) error {
			which := ""
			if len(args) == 1 {
				which = args[0]
			}
			result, order, err := a.readLogs(context.Background(), which, n)
			if err != nil {
				return err
			}
			var b strings.Builder
			for _, k := range order {
				fmt.Fprintf(&b, "== %s\n%s\n", k, strings.Join(result[k], "\n"))
			}
			return a.out.Result(result, strings.TrimRight(b.String(), "\n"))
		},
	}
	cmd.Flags().IntVarP(&n, "lines", "n", 30, "lines per log")
	return cmd
}

// mute sends a live mute; not saved, cleared when Analog_Bridge restarts.
func mute(mode string) (string, error) {
	mode = strings.ToUpper(mode)
	if !slices.Contains(abctl.MuteModes, mode) {
		return "", output.Errorf("usage", "mute takes off, usrp, tlv or both")
	}
	return mode, abctl.Send(render.FixedPorts.TLVFromMMDVM, "mute="+mode)
}

func (a *app) muteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mute off|usrp|tlv|both",
		Short: "mute the bridge live (usrp: DMR→analog, tlv: analog→DMR); not saved, cleared by a restart",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			mode, err := mute(args[0])
			if err != nil {
				return err
			}
			return a.out.Result(map[string]any{"mute": mode}, "mute "+mode)
		},
	}
}

// LiveResult is what a live change did.
type LiveResult struct {
	Sent  []string `json:"sent"`
	Saved bool     `json:"saved"`
}

// applyLive validates the changes against bridge.yaml, sends them to the
// running Analog_Bridge, and with save also writes bridge.yaml and the
// rendered files (without restarting Analog_Bridge, which already runs them).
func (a *app) applyLive(ctx context.Context, kvs []config.KV, save bool) (*LiveResult, error) {
	doc, err := os.ReadFile(a.configPath)
	if err != nil {
		return nil, output.Errorf("no_config", "%v", err)
	}
	doc, cfg, err := config.SetMany(doc, kvs)
	if err != nil {
		return nil, err
	}
	var cmds []string
	for _, kv := range kvs {
		c, ok := abctl.LiveCommands(cfg, kv.Key)
		if !ok {
			return nil, output.Errorf("not_live", "%s cannot be changed live: save it and apply (it restarts the bridge)", kv.Key)
		}
		cmds = append(cmds, c...)
	}
	for _, c := range cmds {
		if err := abctl.Send(render.FixedPorts.TLVFromMMDVM, c); err != nil {
			return nil, err
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !save {
		return &LiveResult{Sent: cmds}, nil
	}
	if err := requireRoot(); err != nil {
		return nil, err
	}
	if err := writeAtomic(a.configPath, doc, 0o644); err != nil {
		return nil, err
	}
	secret, err := config.ReadSecret(cfg.Server.PasswordFile)
	if err != nil {
		return nil, err
	}
	e, err := a.newEnv(ctx, cfg, secret)
	if err != nil {
		return nil, err
	}
	e.Log = nil
	if _, err := steps.Run(e, []steps.Step{steps.Rendered()}); err != nil {
		return nil, err
	}
	// Analog_Bridge already runs these values; only a restart of anything else is due.
	delete(e.Restart, render.SvcAnalog)
	if len(e.Restart) > 0 {
		if _, err := steps.Run(e, []steps.Step{steps.Services()}); err != nil {
			return nil, err
		}
	}
	return &LiveResult{Sent: cmds, Saved: true}, nil
}

// saveAndApply writes changes to bridge.yaml (backing it up) and, with a new
// password if given, applies: render, restart what changed, verify.
func (a *app) saveAndApply(ctx context.Context, kvs []config.KV, newSecret string) (*runReport, error) {
	if err := requireRoot(); err != nil {
		return nil, err
	}
	doc, err := os.ReadFile(a.configPath)
	if err != nil {
		return nil, output.Errorf("no_config", "%v", err)
	}
	cfg, err := config.Parse(doc)
	if err != nil {
		return nil, err
	}
	if len(kvs) > 0 {
		var newDoc []byte
		if newDoc, cfg, err = config.SetMany(doc, kvs); err != nil {
			return nil, err
		}
		if _, err := system.Real().Backup(a.configPath, state.BackupDir); err != nil {
			return nil, err
		}
		if err := writeAtomic(a.configPath, newDoc, 0o644); err != nil {
			return nil, err
		}
	}
	secret := newSecret
	if secret != "" {
		if err := config.ValidateSecret(secret); err != nil {
			return nil, output.Errorf("invalid_password", "%v", err)
		}
		if err := config.WriteSecret(cfg.Server.PasswordFile, secret); err != nil {
			return nil, err
		}
	} else if secret, err = config.ReadSecret(cfg.Server.PasswordFile); err != nil {
		return nil, err
	}
	e, err := a.newEnv(ctx, cfg, secret)
	if err != nil {
		return nil, err
	}
	res, err := steps.Run(e, steps.ApplySteps())
	return &runReport{Results: res, Warnings: e.Warnings}, err
}
