package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/bctrbo/trbo-bridge/examples"
	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/output"
	"github.com/bctrbo/trbo-bridge/internal/state"
	"github.com/bctrbo/trbo-bridge/internal/steps"
	"github.com/bctrbo/trbo-bridge/internal/system"
	"github.com/bctrbo/trbo-bridge/internal/wizard"
)

func interactive() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// wizardIO talks to the terminal. Ctrl-C at the hidden password prompt
// would leave echo off, so restore the terminal before exiting.
func wizardIO() (wizard.IO, func()) {
	fd := int(os.Stdin.Fd())
	saved, _ := term.GetState(fd)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	go func() {
		if _, ok := <-ch; ok {
			if saved != nil {
				term.Restore(fd, saved)
			}
			fmt.Fprintln(os.Stderr, "\ncancelled: nothing was changed")
			os.Exit(130)
		}
	}()
	w := wizard.IO{In: bufio.NewReader(os.Stdin), Out: os.Stderr, ReadPassword: func() (string, error) {
		b, err := term.ReadPassword(fd)
		return string(b), err
	}}
	return w, func() { signal.Stop(ch); close(ch) }
}

// hints reads what the wizard can check answers against.
func hints(sys *system.System, ownPrivate int) wizard.Hints {
	h := wizard.Hints{OwnPrivate: ownPrivate, Resolve: func(host string) error {
		_, err := net.LookupHost(host)
		return err
	}}
	if out, err := sys.Run.Run(context.Background(), "asterisk", "-rx", "rpt localnodes"); err == nil {
		h.LocalNodes = steps.LocalNodes(out)
	}
	h.SerialPorts, _ = filepath.Glob("/dev/ttyUSB*")
	return h
}

// runWizard asks the questions and writes bridge.yaml and the secret. It
// returns the new config and password ("" when the password is unchanged).
func (a *app) runWizard(fresh bool) (*config.Config, string, error) {
	sys := system.Real()
	doc, start := examples.Bridge, config.Defaults()
	own := 0
	if !fresh {
		var err error
		if doc, err = os.ReadFile(a.configPath); err != nil {
			return nil, "", output.Errorf("no_config", "%v", err)
		}
		if start, err = config.Parse(doc); err != nil {
			return nil, "", err
		}
		if st, err := state.Load(sys); err == nil {
			if _, ok := st.Files[steps.RptInclude]; ok {
				own = start.ASL.PrivateNode
			}
		}
	}
	w, done := wizardIO()
	defer done()
	if fresh {
		fmt.Fprintln(w.Out, "trbo-bridge: links an AllStarLink node to one DMR talkgroup.\n"+
			"Have your DMR network registration at hand (radio ID, server, port, password).\n"+
			"Press Enter to accept a [default]. Ctrl-C cancels without changing anything.")
	}
	res, err := wizard.Run(w, start, hints(sys, own), fresh)
	if err != nil {
		if errors.Is(err, wizard.ErrAborted) {
			return nil, "", output.Errorf("cancelled", "%v", err)
		}
		return nil, "", err
	}
	if len(res.Changes) > 0 {
		newDoc, _, err := config.SetMany(doc, res.Changes)
		if err != nil {
			return nil, "", err
		}
		if !fresh {
			if _, err := sys.Backup(a.configPath, state.BackupDir); err != nil {
				return nil, "", err
			}
		}
		if err := sys.MkdirAll(filepath.Dir(a.configPath), 0o755); err != nil {
			return nil, "", err
		}
		if err := writeAtomic(a.configPath, newDoc, 0o644); err != nil {
			return nil, "", err
		}
		fmt.Fprintln(w.Out, "saved", a.configPath)
	}
	if res.Secret != "" {
		if err := config.WriteSecret(res.Cfg.Server.PasswordFile, res.Secret); err != nil {
			return nil, "", err
		}
	}
	return &res.Cfg, res.Secret, nil
}

func (a *app) configureCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "configure",
		Short: "change the settings interactively, then apply them",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			if a.json || !interactive() {
				return output.Errorf("usage", "configure asks questions: run it in a terminal, or use `trbo-bridge set key=value`")
			}
			if _, err := os.Stat(a.configPath); err != nil {
				return output.Errorf("no_config", "%s not found: run `sudo trbo-bridge install` first", a.configPath)
			}
			cfg, secret, err := a.runWizard(false)
			if err != nil {
				return err
			}
			if !system.Real().Exists(state.Path) {
				return a.out.Result(nil, "saved; run `sudo trbo-bridge install` to install the bridge")
			}
			if secret == "" {
				if secret, err = config.ReadSecret(cfg.Server.PasswordFile); err != nil {
					return err
				}
			}
			ctx, cancel := signalContext()
			defer cancel()
			e, err := a.newEnv(ctx, *cfg, secret)
			if err != nil {
				return err
			}
			res, runErr := steps.Run(e, steps.ApplySteps())
			return a.report(res, e.Warnings, runErr, "trbo-bridge configure")
		},
	}
}
