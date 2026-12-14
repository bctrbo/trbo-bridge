package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/output"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/steps"
	"github.com/bctrbo/trbo-bridge/internal/system"
)

func requireRoot() error {
	if os.Geteuid() != 0 {
		return output.Errorf("not_root", "this command changes the system: run it with sudo")
	}
	return nil
}

// newEnv builds the step environment for the live machine.
func (a *app) newEnv(ctx context.Context, cfg config.Config, secret string) (*steps.Env, error) {
	sys := system.Real()
	st, err := state.Load(sys)
	if err != nil {
		return nil, err
	}
	pins, err := fetch.LoadPins()
	if err != nil {
		return nil, err
	}
	e := &steps.Env{Ctx: ctx, Sys: sys, State: st, Cfg: cfg, Secret: secret, Pins: pins,
		Arch: runtime.GOARCH, Download: fetch.NewDownloader(), Version: version}
	if !a.json {
		e.Log = func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	}
	st.Version = version
	return e, nil
}

// readSecret gets the server password: from the existing secret file, from
// stdin with --password-stdin, or from a hidden prompt.
func readSecret(path string, fromStdin bool) (string, bool, error) {
	if !fromStdin {
		if s, err := config.ReadSecret(path); err == nil {
			return s, false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
	}
	if fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", false, err
		}
		s := strings.TrimRight(line, "\r\n")
		return s, true, config.ValidateSecret(s)
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", false, output.Errorf("no_secret", "%s not found: pass the server password with --password-stdin", path)
	}
	fmt.Fprint(os.Stderr, "Server password (not shown): ")
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", false, err
	}
	return string(b), true, config.ValidateSecret(string(b))
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

type runReport struct {
	Results  []steps.Result `json:"results"`
	Warnings []string       `json:"warnings,omitempty"`
	WebURLs  []string       `json:"web_urls,omitempty"` // install: where the page is
}

func (a *app) report(res []steps.Result, warnings []string, runErr error, title string) error {
	return a.reportWith(runReport{Results: res, Warnings: warnings}, runErr, title, "")
}

// reportWith prints a run's results, then footer (text output only).
func (a *app) reportWith(rep runReport, runErr error, title, footer string) error {
	res, warnings := rep.Results, rep.Warnings
	if runErr != nil {
		if a.json {
			return &output.Coded{Code: "step_failed", Err: fmt.Errorf("%w (results: %d steps)", runErr, len(res))}
		}
		return runErr
	}
	var b strings.Builder
	fmt.Fprintln(&b, title)
	for _, r := range res {
		fmt.Fprintf(&b, "  %-14s %-8s %s\n", r.Step, r.Status, r.Detail)
	}
	for _, w := range warnings {
		fmt.Fprintf(&b, "  warning: %s\n", w)
	}
	text := strings.TrimRight(b.String(), "\n")
	if footer != "" {
		text += "\n\n" + footer
	}
	return a.out.Result(rep, text)
}

func (a *app) installCmd() *cobra.Command {
	var pwStdin bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "install the bridge (asks for the settings the first time; safe to rerun)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			doc, err := os.ReadFile(a.configPath)
			if errors.Is(err, os.ErrNotExist) && a.configPath == config.DefaultConfigPath && interactive() && !a.json && !pwStdin {
				// First install: ask for the settings.
				if _, _, err := a.runWizard(true); err != nil {
					return err
				}
				doc, err = os.ReadFile(a.configPath)
			}
			if err != nil {
				return output.Errorf("no_config", "%s: %v (run `sudo trbo-bridge install` in a terminal to be asked for the settings, or start from examples/bridge.yaml)", a.configPath, err)
			}
			cfg, err := config.Parse(doc)
			if err != nil {
				return err
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			secret, isNew, err := readSecret(cfg.Server.PasswordFile, pwStdin)
			if err != nil {
				return err
			}
			// bridge.yaml lives in /etc/trbo-bridge; copy it there if given elsewhere.
			sys := system.Real()
			if a.configPath != config.DefaultConfigPath {
				if cur, err := os.ReadFile(config.DefaultConfigPath); err == nil && string(cur) != string(doc) {
					if _, err := sys.Backup(config.DefaultConfigPath, state.BackupDir); err != nil {
						return err
					}
				}
				if err := sys.WriteFile(config.DefaultConfigPath, doc, 0o644, "root:root"); err != nil {
					return err
				}
			}
			if isNew {
				if err := config.WriteSecret(cfg.Server.PasswordFile, secret); err != nil {
					return err
				}
			}
			ctx, cancel := signalContext()
			defer cancel()
			e, err := a.newEnv(ctx, cfg, secret)
			if err != nil {
				return err
			}
			e.Self = func() ([]byte, error) { // installed as /usr/local/sbin/trbo-bridge for the web unit
				exe, err := os.Executable()
				if err != nil {
					return nil, err
				}
				return os.ReadFile(exe)
			}
			res, runErr := steps.Run(e, steps.InstallSteps())
			rep := runReport{Results: res, Warnings: e.Warnings}
			footer := ""
			if runErr == nil {
				addrs := localWebAddrs()
				rep.WebURLs = webURLs(addrs)
				footer = nextSteps(cfg, addrs, e.Warnings, useANSI())
			}
			return a.reportWith(rep, runErr, "trbo-bridge install", footer)
		},
	}
	cmd.Flags().BoolVar(&pwStdin, "password-stdin", false, "read the server password from stdin (one line)")
	return cmd
}

func (a *app) applyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "apply",
		Short: "render from bridge.yaml and restart only the services whose files changed",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			cfg, err := a.load()
			if err != nil {
				return err
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			secret, err := config.ReadSecret(cfg.Server.PasswordFile)
			if err != nil {
				return output.Errorf("no_secret", "%v", err)
			}
			ctx, cancel := signalContext()
			defer cancel()
			e, err := a.newEnv(ctx, cfg, secret)
			if err != nil {
				return err
			}
			if len(e.State.Files) == 0 {
				return output.Errorf("not_installed", "trbo-bridge is not installed: run `trbo-bridge install` first")
			}
			res, runErr := steps.Run(e, steps.ApplySteps())
			return a.report(res, e.Warnings, runErr, "trbo-bridge apply")
		},
	}
}

func (a *app) uninstallCmd() *cobra.Command {
	var purge, yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "remove the bridge and restore everything trbo-bridge changed",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			if !yes {
				if a.json || !term.IsTerminal(int(os.Stdin.Fd())) {
					return output.Errorf("confirm", "pass --yes to uninstall non-interactively")
				}
				fmt.Fprint(os.Stderr, "Remove the bridge and restart Asterisk? Type yes: ")
				line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
				if strings.TrimSpace(line) != "yes" {
					return output.Errorf("cancelled", "uninstall cancelled")
				}
			}
			ctx, cancel := signalContext()
			defer cancel()
			cfg, _ := a.load() // not needed to uninstall; may be missing
			e, err := a.newEnv(ctx, cfg, "")
			if err != nil {
				return err
			}
			if len(e.State.Files) == 0 {
				return output.Errorf("not_installed", "nothing to uninstall (%s is empty or missing)", state.Path)
			}
			res, runErr := steps.Uninstall(e, purge)
			return a.report(res, e.Warnings, runErr, "trbo-bridge uninstall")
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "also remove /etc/trbo-bridge (bridge.yaml, secret, backups)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}
