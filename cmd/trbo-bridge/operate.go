package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ve7ka/trbo-bridge/internal/abctl"
	"github.com/ve7ka/trbo-bridge/internal/config"
	"github.com/ve7ka/trbo-bridge/internal/fetch"
	"github.com/ve7ka/trbo-bridge/internal/health"
	"github.com/ve7ka/trbo-bridge/internal/logs"
	"github.com/ve7ka/trbo-bridge/internal/output"
	"github.com/ve7ka/trbo-bridge/internal/render"
	"github.com/ve7ka/trbo-bridge/internal/steps"
	"github.com/ve7ka/trbo-bridge/internal/system"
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
	return &health.Probe{Ctx: ctx, Sys: system.Real(), Cfg: cfg, Pins: pins, Arch: runtime.GOARCH, Root: os.Geteuid() == 0}, nil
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

func (a *app) logsCmd() *cobra.Command {
	var n int
	cmd := &cobra.Command{
		Use:       "logs [analog|mmdvm|emulator|asterisk]",
		Short:     "recent log lines from each service (the server password is redacted)",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"analog", "mmdvm", "emulator", "asterisk"},
		RunE: func(_ *cobra.Command, args []string) error {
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
				out, err := sys.Run.Run(context.Background(), "journalctl", "-u", unit, "-n", fmt.Sprint(n), "--no-pager", "-o", "short-iso")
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
				"analog":   func() []string { return read(logs.AnalogBridgeFile) },
				"mmdvm":    func() []string { return read(logs.MMDVMFile(time.Now())) },
				"emulator": func() []string { return journal(render.SvcEmulator) },
				"asterisk": nodeLines,
			}
			order := []string{"mmdvm", "analog", "emulator", "asterisk"}
			if len(args) == 1 {
				if _, ok := sources[args[0]]; !ok {
					return output.Errorf("usage", "unknown log %q (analog, mmdvm, emulator, asterisk)", args[0])
				}
				order = args
			}
			result := map[string][]string{}
			var b strings.Builder
			for _, k := range order {
				lines := sources[k]()
				if secret != "" {
					for i := range lines {
						lines[i] = strings.ReplaceAll(lines[i], secret, "********")
					}
				}
				result[k] = lines
				fmt.Fprintf(&b, "== %s\n%s\n", k, strings.Join(lines, "\n"))
			}
			return a.out.Result(result, strings.TrimRight(b.String(), "\n"))
		},
	}
	cmd.Flags().IntVarP(&n, "lines", "n", 30, "lines per log")
	return cmd
}

func (a *app) muteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mute off|usrp|tlv|both",
		Short: "mute the bridge live (usrp: DMR→analog, tlv: analog→DMR); not saved, cleared by a restart",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			mode := strings.ToUpper(args[0])
			ok := false
			for _, m := range abctl.MuteModes {
				ok = ok || m == mode
			}
			if !ok {
				return output.Errorf("usage", "mute takes off, usrp, tlv or both")
			}
			if err := abctl.Send(render.FixedPorts.TLVFromMMDVM, "mute="+mode); err != nil {
				return err
			}
			return a.out.Result(map[string]any{"mute": mode}, "mute "+mode)
		},
	}
}

// setLive implements `set --live [--save]`: validate against bridge.yaml,
// send the live commands, and with --save also write bridge.yaml and the
// rendered files (without restarting Analog_Bridge, which already runs them).
func (a *app) setLive(kvs map[string]string, keys []string, save bool) error {
	doc, err := os.ReadFile(a.configPath)
	if err != nil {
		return output.Errorf("no_config", "%v", err)
	}
	var cfg config.Config
	for _, k := range keys {
		if doc, cfg, err = config.Set(doc, k, kvs[k]); err != nil {
			return err
		}
	}
	var cmds []string
	for _, k := range keys {
		c, ok := abctl.LiveCommands(cfg, k)
		if !ok {
			return output.Errorf("not_live", "%s cannot be changed live: run `trbo-bridge set %s=%s` then `sudo trbo-bridge apply`", k, k, kvs[k])
		}
		cmds = append(cmds, c...)
	}
	for _, c := range cmds {
		if err := abctl.Send(render.FixedPorts.TLVFromMMDVM, c); err != nil {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !save {
		return a.out.Result(map[string]any{"sent": cmds, "saved": false},
			"sent "+strings.Join(cmds, ", ")+" (not saved: `--save` to keep it)")
	}
	if err := requireRoot(); err != nil {
		return err
	}
	if err := writeAtomic(a.configPath, doc, 0o644); err != nil {
		return err
	}
	secret, err := config.ReadSecret(cfg.Server.PasswordFile)
	if err != nil {
		return err
	}
	e, err := a.newEnv(context.Background(), cfg, secret)
	if err != nil {
		return err
	}
	e.Log = nil
	if _, err := steps.Run(e, []steps.Step{steps.Rendered()}); err != nil {
		return err
	}
	// Analog_Bridge already runs these values; only a restart of anything else is due.
	delete(e.Restart, render.SvcAnalog)
	if len(e.Restart) > 0 {
		if _, err := steps.Run(e, []steps.Step{steps.Services()}); err != nil {
			return err
		}
	}
	return a.out.Result(map[string]any{"sent": cmds, "saved": true}, "sent "+strings.Join(cmds, ", ")+" and saved")
}
