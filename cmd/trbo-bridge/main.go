// Command trbo-bridge installs, configures and checks an ASL3 analog-to-DMR
// bridge node. See docs/SPEC.md.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/fetch"
	"github.com/bctrbo/trbo-bridge/internal/output"
	"github.com/bctrbo/trbo-bridge/internal/render"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

type app struct {
	json       bool
	configPath string
	out        output.Printer
}

func main() {
	a := &app{}
	root := a.root()
	if err := root.Execute(); err != nil {
		a.out = output.Printer{W: os.Stdout, JSON: a.json}
		if !a.json {
			a.out.W = os.Stderr
		}
		a.out.Fail(err)
		os.Exit(1)
	}
}

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "trbo-bridge",
		Short:         "Analog-to-DMR bridge node for ASL3",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			a.out = output.Printer{W: cmd.OutOrStdout(), JSON: a.json}
		},
	}
	root.PersistentFlags().BoolVar(&a.json, "json", false, "machine-readable JSON output")
	root.PersistentFlags().StringVar(&a.configPath, "config", config.DefaultConfigPath, "path to bridge.yaml")

	root.AddCommand(a.versionCmd(), a.validateCmd(), a.getCmd(), a.setCmd(), a.renderCmd(),
		a.installCmd(), a.applyCmd(), a.uninstallCmd(),
		a.statusCmd(), a.doctorCmd(), a.logsCmd(), a.muteCmd(), a.configureCmd(), a.serveCmd())
	return root
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "our version, plus the pinned DVSwitch commits and md380-emu version",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			p, err := fetch.LoadPins()
			if err != nil {
				return err
			}
			md := map[string]string{}
			for _, d := range p.MD380Emu.Debs {
				md[d.Arch] = d.Version
			}
			data := map[string]any{
				"version":       version,
				"analog_bridge": p.DVSwitch.AnalogBridge,
				"mmdvm_bridge":  p.DVSwitch.MMDVMBridge,
				"md380_emu":     md,
			}
			text := fmt.Sprintf("trbo-bridge %s\nAnalog_Bridge  %s@%s\nMMDVM_Bridge   %s@%s\nmd380-emu      amd64 %s, arm64 %s",
				version, p.DVSwitch.AnalogBridge.Repo, p.DVSwitch.AnalogBridge.Commit,
				p.DVSwitch.MMDVMBridge.Repo, p.DVSwitch.MMDVMBridge.Commit, md["amd64"], md["arm64"])
			return a.out.Result(data, text)
		},
	}
}

func (a *app) load() (config.Config, error) {
	c, err := config.Load(a.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return c, output.Errorf("no_config", "%s not found (run `trbo-bridge install`, or pass --config)", a.configPath)
	}
	return c, err
}

func (a *app) validateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "check bridge.yaml without changing anything",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := a.load()
			if err != nil {
				return err
			}
			if err := c.Validate(); err != nil {
				return err
			}
			return a.out.Result(map[string]any{"config": a.configPath, "valid": true}, a.configPath+": valid")
		},
	}
}

func (a *app) getCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get [key]",
		Short: "read a setting by dotted key (e.g. talkgroup.tg); no key prints everything",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := a.load()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return a.out.Result(c, "")
			}
			v, err := config.Get(c, args[0])
			if err != nil {
				return output.Errorf("unknown_key", "%v", err)
			}
			text := fmt.Sprint(v)
			if _, isMap := v.(map[string]any); isMap {
				text = ""
			}
			return a.out.Result(map[string]any{"key": args[0], "value": v}, text)
		},
	}
}

func (a *app) setCmd() *cobra.Command {
	var live, save bool
	cmd := &cobra.Command{
		Use:   "set key=value [key=value...]",
		Short: "change settings in bridge.yaml (then `apply`), or live with --live [--save]",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if live {
				var kvs []config.KV
				for _, kv := range args {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || k == "" {
						return output.Errorf("usage", "%q is not key=value", kv)
					}
					kvs = append(kvs, config.KV{Key: k, Value: v})
				}
				r, err := a.applyLive(context.Background(), kvs, save)
				if err != nil {
					return err
				}
				msg := "sent " + strings.Join(r.Sent, ", ") + " (not saved: `--save` to keep it)"
				if r.Saved {
					msg = "sent " + strings.Join(r.Sent, ", ") + " and saved"
				}
				return a.out.Result(r, msg)
			}
			if save {
				return output.Errorf("usage", "--save goes with --live (without --live, set always saves)")
			}
			doc, err := os.ReadFile(a.configPath)
			if errors.Is(err, os.ErrNotExist) {
				return output.Errorf("no_config", "%s not found", a.configPath)
			}
			if err != nil {
				return err
			}
			changed := map[string]string{}
			for _, kv := range args {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || k == "" {
					return output.Errorf("usage", "%q is not key=value", kv)
				}
				if doc, _, err = config.Set(doc, k, v); err != nil {
					return err
				}
				changed[k] = v
			}
			if err := writeAtomic(a.configPath, doc, 0o644); err != nil {
				return err
			}
			keys := make([]string, 0, len(changed))
			for k := range changed {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return a.out.Result(map[string]any{"saved": changed, "applied": false},
				"saved "+strings.Join(keys, ", ")+" to "+a.configPath+" (run `trbo-bridge apply`)")
		},
	}
	cmd.Flags().BoolVar(&live, "live", false, "send the change to the running Analog_Bridge (audio, talkgroup); not saved")
	cmd.Flags().BoolVar(&save, "save", false, "with --live: also save to bridge.yaml and the rendered files")
	return cmd
}

// render --out writes every file under a directory, for review. The password
// is always replaced: a dry run must never leak it.
func (a *app) renderCmd() *cobra.Command {
	var outDir string
	cmd := &cobra.Command{
		Use:   "render --out DIR",
		Short: "dry run: render every managed file under DIR (password redacted)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			c, err := a.load()
			if err != nil {
				return err
			}
			p, err := fetch.LoadPins()
			if err != nil {
				return err
			}
			files, err := render.Render(c, "REDACTED", p)
			if err != nil {
				return err
			}
			type entry struct {
				render.File
				SHA256 string `json:"sha256"`
				Wrote  string `json:"wrote"`
			}
			var list []entry
			var lines []string
			for _, f := range files {
				dst := filepath.Join(outDir, filepath.FromSlash(strings.TrimPrefix(f.Path, "/")))
				if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(dst, f.Content, 0o644); err != nil {
					return err
				}
				list = append(list, entry{File: f, SHA256: f.SHA256(), Wrote: dst})
				lines = append(lines, fmt.Sprintf("%-50s %04o %-18s -> %s", f.Path, f.Mode, f.Owner, strings.Join(f.Affects, ",")))
			}
			return a.out.Result(map[string]any{"out": outDir, "files": list}, strings.Join(lines, "\n"))
		},
	}
	cmd.Flags().StringVar(&outDir, "out", "", "directory to write into (required)")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
