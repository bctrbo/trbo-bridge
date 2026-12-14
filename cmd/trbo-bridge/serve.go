package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/render"
	"github.com/bctrbo/trbo-bridge/internal/system"
	"github.com/bctrbo/trbo-bridge/internal/web"
	"github.com/bctrbo/trbo-bridge/webui"
)

// backend implements web.Backend with the same code as the CLI commands.
type backend struct{ a *app }

func (b backend) Status(ctx context.Context) (any, error) {
	p, err := b.a.probe(ctx)
	if err != nil {
		return nil, err
	}
	return p.GetStatus(), nil
}

// liveKeys are the settings the page can change without a restart.
var liveKeys = []string{"talkgroup.tg", "audio.to_dmr.mode", "audio.to_dmr.gain",
	"audio.to_analog.mode", "audio.to_analog.gain", "audio.to_analog.agc"}

func (b backend) Config() (any, error) {
	cfg, err := b.a.load()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"config":      cfg, // no password: bridge.yaml only names the secret file
		"live_keys":   liveKeys,
		"to_dmr":      config.ToDMRModes,
		"to_analog":   config.ToAnalogModes,
		"logs":        LogNames,
		"max_dmr_id":  config.MaxDMRID,
		"version":     version,
		"config_path": b.a.configPath,
	}, nil
}

func (b backend) Doctor(ctx context.Context) (any, error) {
	p, err := b.a.probe(ctx)
	if err != nil {
		return nil, err
	}
	_, secretErr := config.ReadSecret(p.Cfg.Server.PasswordFile)
	return p.Doctor(secretErr), nil
}

func (b backend) Logs(ctx context.Context, name string, n int) (any, error) {
	res, _, err := b.a.readLogs(ctx, name, n)
	return res, err
}

func (b backend) Backup() ([]byte, error) { return os.ReadFile(b.a.configPath) }

// Changes run to the end even if the browser goes away: a restart cut off
// half way would leave the bridge down.
func (b backend) Set(ctx context.Context, kvs []config.KV, live, save bool) (any, error) {
	ctx = context.WithoutCancel(ctx)
	if live {
		return b.a.applyLive(ctx, kvs, save)
	}
	return b.a.saveAndApply(ctx, kvs, "")
}

func (b backend) SetPassword(ctx context.Context, pw string) (any, error) {
	if pw == "" {
		return nil, fmt.Errorf("empty password")
	}
	return b.a.saveAndApply(context.WithoutCancel(ctx), nil, pw)
}

func (b backend) Mute(mode string) (any, error) {
	m, err := mute(mode)
	return map[string]string{"mute": m}, err
}

// Link connects or disconnects the bridge node from the radio node, with the
// function codes the rpt include defines (811 disconnect, 813 connect).
func (b backend) Link(ctx context.Context, connect bool) (any, error) {
	ctx = context.WithoutCancel(ctx)
	cfg, err := b.a.load()
	if err != nil {
		return nil, err
	}
	fn := "11"
	if connect {
		fn = "13"
	}
	cmd := fmt.Sprintf("rpt cmd %d ilink %s %d", cfg.ASL.PrivateNode, fn, cfg.ASL.RadioNode)
	if out, err := (system.ExecRunner{}).Run(ctx, "asterisk", "-rx", cmd); err != nil {
		return nil, fmt.Errorf("%s: %v %s", cmd, err, out)
	}
	return map[string]bool{"connect": connect}, nil
}

func (a *app) serveCmd() *cobra.Command {
	var sock string
	cmd := &cobra.Command{
		Use:    "serve",
		Short:  "serve the web page for Apache (run by trbo-bridge-web.service)",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			if err := requireRoot(); err != nil {
				return err
			}
			logger := log.New(os.Stderr, "", 0) // journald adds the time
			if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
				return err
			}
			_ = os.Remove(sock)
			l, err := net.Listen("unix", sock)
			if err != nil {
				return err
			}
			// Only Apache (www-data) and root may connect.
			g, err := user.LookupGroup("www-data")
			if err != nil {
				return fmt.Errorf("group www-data: %w", err)
			}
			gid, _ := strconv.Atoi(g.Gid)
			if err := os.Chown(sock, 0, gid); err != nil {
				return err
			}
			if err := os.Chmod(sock, 0o660); err != nil {
				return err
			}
			srv := &http.Server{
				Handler:           web.New(backend{a}, webui.FS, logger),
				ReadHeaderTimeout: 10 * time.Second,
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			go func() {
				<-ctx.Done()
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = srv.Shutdown(sctx)
			}()
			logger.Printf("serving %s on %s (Apache: %s)", version, sock, web.Prefix)
			if err := srv.Serve(l); err != nil && err != http.ErrServerClosed {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sock, "socket", render.WebSocket, "unix socket to listen on")
	return cmd
}
