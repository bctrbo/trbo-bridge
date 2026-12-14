// Command screenshots serves the real web page (webui + internal/web) on
// 127.0.0.1 with data captured from a box, behind a fake asl-web-ui login,
// so the documentation screenshots can be regenerated. Not part of the
// product; changes are accepted and ignored.
//
// Capture the data on a box:
//
//	sudo trbo-bridge status --json, doctor --json, logs --json -n 40
//
// (the "data" of each into status.json, doctor.json, logs.json) and copy
// /etc/trbo-bridge/bridge.yaml. Then:
//
//	go run ./tools/screenshots -data DIR [-signed-out]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/web"
	"github.com/bctrbo/trbo-bridge/webui"
)

type demo struct{ dir string }

func (d demo) json(name string) (any, error) {
	var v any
	b, err := os.ReadFile(filepath.Join(d.dir, name))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok && m["checks"] != nil { // doctor --json wraps the list
		return m["checks"], nil
	}
	return v, nil
}

func (d demo) Status(context.Context) (any, error) { return d.json("status.json") }
func (d demo) Doctor(context.Context) (any, error) { return d.json("doctor.json") }
func (d demo) Logs(_ context.Context, name string, _ int) (any, error) {
	all, err := d.json("logs.json")
	if err != nil {
		return nil, err
	}
	return map[string]any{name: all.(map[string]any)[name]}, nil
}
func (d demo) Backup() ([]byte, error) { return os.ReadFile(filepath.Join(d.dir, "bridge.yaml")) }
func (d demo) Config() (any, error) {
	b, err := os.ReadFile(filepath.Join(d.dir, "bridge.yaml"))
	if err != nil {
		return nil, err
	}
	c, err := config.Parse(b)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config": c, "to_dmr": config.ToDMRModes, "to_analog": config.ToAnalogModes,
		"logs": []string{"mmdvm", "analog", "emulator", "asterisk"}, "max_dmr_id": config.MaxDMRID}, nil
}
func (d demo) Set(context.Context, []config.KV, bool, bool) (any, error) {
	return map[string]any{}, nil
}
func (d demo) SetPassword(context.Context, string) (any, error) { return map[string]any{}, nil }
func (d demo) Mute(string) (any, error)                         { return map[string]any{}, nil }
func (d demo) Link(context.Context, bool) (any, error)          { return map[string]any{}, nil }

func main() {
	dir := flag.String("data", "", "directory with status.json, doctor.json, logs.json, bridge.yaml")
	addr := flag.String("addr", "127.0.0.1:8099", "listen address (keep it on loopback)")
	user := flag.String("user", "ve7ka", "the asl-web-ui user shown as logged in")
	signedOut := flag.Bool("signed-out", false, "show the page as signed out")
	flag.Parse()
	s := &web.Server{B: demo{*dir}, Static: webui.FS, InGroup: func(string, string) bool { return true },
		Lookup: func(context.Context, *http.Request) (*web.Session, error) {
			if *signedOut {
				return &web.Session{}, nil
			}
			return &web.Session{User: *user, CSRF: "demo"}, nil
		}}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Forwarded-Proto", "https") // as Apache would
		r.Header.Set("X-Forwarded-Host", r.Host)
		s.ServeHTTP(w, r)
	})
	log.Printf("http://%s/", *addr)
	log.Fatal(http.ListenAndServe(*addr, h))
}
