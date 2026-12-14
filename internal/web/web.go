// Package web serves the bridge's page at /asl-web-ui/trbo-bridge/, behind
// Apache, on a unix socket only Apache can reach (SPEC §8).
//
// It has no login of its own. Every API request is checked the way
// asl-web-ui checks its own (security.py in asl-web-ui 1.1): HTTPS, Origin on
// changes, a live asl-web-ui session for the browser's cookie, membership of
// the asl-web-ui group, and the session's CSRF token on changes. Anything
// unexpected, including asl-web-ui not answering, is a refusal.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os/user"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bctrbo/trbo-bridge/internal/config"
	"github.com/bctrbo/trbo-bridge/internal/output"
)

const (
	// Prefix is where Apache mounts us; it strips it before proxying.
	Prefix = "/asl-web-ui/trbo-bridge/"
	// ASLSocket is asl-web-ui's own server (asterisk:www-data 0660).
	ASLSocket = "/run/asl-web-ui/web.sock"
	// Group is the group asl-web-ui requires for login (its login_group).
	Group = "asl-web-ui"
	// CookieName is asl-web-ui's session cookie (path /asl-web-ui/).
	CookieName = "asl_web_ui_session"
	// CSRFHeader carries asl-web-ui's per-session CSRF token on changes.
	CSRFHeader = "X-CSRF-Token"
)

// Change is one setting from the page. Value is JSON, which is also valid
// YAML: a JSON string is a YAML double-quoted scalar, so free text is safe.
type Change struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// Backend does the work; cmd/trbo-bridge implements it with the CLI's code.
type Backend interface {
	Status(ctx context.Context) (any, error)
	Config() (any, error)
	Doctor(ctx context.Context) (any, error)
	Logs(ctx context.Context, name string, n int) (any, error)
	Backup() ([]byte, error)
	Set(ctx context.Context, changes []config.KV, live, save bool) (any, error)
	SetPassword(ctx context.Context, password string) (any, error)
	Mute(mode string) (any, error)
	Link(ctx context.Context, connect bool) (any, error)
}

// Session is what asl-web-ui says about a cookie.
type Session struct {
	User string
	CSRF string
}

// Server is the HTTP handler.
type Server struct {
	B      Backend
	Static fs.FS
	// Lookup asks asl-web-ui about a cookie; InGroup checks group membership.
	// Both default to the real ones; tests replace them.
	Lookup  func(ctx context.Context, r *http.Request) (*Session, error)
	InGroup func(user, group string) bool
	Log     *log.Logger

	mu sync.Mutex // one change at a time
}

// New returns a server using asl-web-ui's socket and the system group database.
func New(b Backend, static fs.FS, logger *log.Logger) *Server {
	s := &Server{B: b, Static: static, Log: logger, InGroup: inGroup}
	s.Lookup = NewLookup(ASLSocket)
	return s
}

func last(h string) string {
	if i := strings.LastIndex(h, ","); i >= 0 {
		h = h[i+1:]
	}
	return strings.TrimSpace(h)
}

func isHTTPS(r *http.Request) bool {
	return strings.EqualFold(last(r.Header.Get("X-Forwarded-Proto")), "https")
}

// publicHost is the host the browser used (Apache's X-Forwarded-Host).
func publicHost(r *http.Request) string {
	if h := last(r.Header.Get("X-Forwarded-Host")); h != "" {
		return h
	}
	return r.Host
}

func originOK(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	host := strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://")
	return strings.EqualFold(host, publicHost(r)) && strings.HasPrefix(o, "https://")
}

// aslTimeout bounds a question to asl-web-ui. It starts on demand from its
// socket, and its first answer after a start took about 8 s on a Pi 3B+.
const aslTimeout = 15 * time.Second

// NewLookup asks asl-web-ui's public session endpoint, over its socket,
// about the browser's session cookie. Note: asl-web-ui counts this as
// activity on the session, like any of its own requests.
func NewLookup(socket string) func(ctx context.Context, r *http.Request) (*Session, error) {
	client := &http.Client{
		Timeout: aslTimeout,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}
	return func(ctx context.Context, r *http.Request) (*Session, error) {
		c, err := r.Cookie(CookieName)
		if err != nil || c.Value == "" {
			return &Session{}, nil
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/auth/session", nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: c.Value})
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", publicHost(r))
		if xff := last(r.Header.Get("X-Forwarded-For")); xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("asl-web-ui did not answer: %w", err)
		}
		defer resp.Body.Close()
		return ParseSession(resp.StatusCode, resp.Body)
	}
}

// ParseSession reads the session endpoint's answer: {"user": "name"|null,
// "csrf": "...", ...}. Anything else is an error, so a changed asl-web-ui
// locks the page rather than opening it.
func ParseSession(status int, body io.Reader) (*Session, error) {
	if status != http.StatusOK {
		return nil, fmt.Errorf("asl-web-ui session check returned HTTP %d", status)
	}
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(body, 64<<10)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("asl-web-ui session check: %w", err)
	}
	u, ok := raw["user"]
	if !ok {
		return nil, errors.New("asl-web-ui session check has no \"user\" field (asl-web-ui changed?)")
	}
	var s Session
	if string(u) == "null" {
		return &s, nil
	}
	if err := json.Unmarshal(u, &s.User); err != nil || s.User == "" {
		return nil, errors.New("asl-web-ui session check: unexpected \"user\"")
	}
	if c, ok := raw["csrf"]; ok {
		_ = json.Unmarshal(c, &s.CSRF)
	}
	if s.CSRF == "" {
		return nil, errors.New("asl-web-ui session check has no CSRF token (asl-web-ui changed?)")
	}
	return &s, nil
}

// CheckASL asks asl-web-ui's session endpoint with no cookie, as doctor does:
// it must answer {"user": null}. Anything else means asl-web-ui is down or
// has changed, and the page refuses everyone.
func CheckASL(ctx context.Context, socket string) error {
	client := &http.Client{Timeout: aslTimeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/auth/session", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("asl-web-ui did not answer on %s: %w", socket, err)
	}
	defer resp.Body.Close()
	s, err := ParseSession(resp.StatusCode, resp.Body)
	if err != nil {
		return err
	}
	if s.User != "" {
		return errors.New("asl-web-ui reported a user for a request without a cookie")
	}
	return nil
}

func inGroup(name, group string) bool {
	u, err := user.Lookup(name)
	if err != nil {
		return false
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return false
	}
	ids, err := u.GroupIds()
	return err == nil && slices.Contains(ids, g.Gid)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, output.Envelope{Error: &output.Error{Code: code, Message: msg}})
}

func (s *Server) logf(format string, a ...any) {
	if s.Log != nil {
		s.Log.Printf(format, a...)
	}
}

// ServeHTTP routes. Paths arrive without the Apache prefix.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.api(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		fail(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	if !isHTTPS(r) {
		http.Redirect(w, r, "https://"+publicHost(r)+Prefix+strings.TrimPrefix(r.URL.Path, "/"), http.StatusPermanentRedirect)
		return
	}
	s.static(w, r)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	data, err := fs.ReadFile(s.Static, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

// auth applies asl-web-ui's checks, in its order. It returns the user, or
// writes the refusal and returns "".
func (s *Server) auth(w http.ResponseWriter, r *http.Request) string {
	if !isHTTPS(r) {
		fail(w, http.StatusForbidden, "https_required", "Use HTTPS.")
		return ""
	}
	unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead
	if unsafe && !originOK(r) {
		fail(w, http.StatusForbidden, "bad_origin", "The request did not come from this site.")
		return ""
	}
	sess, err := s.Lookup(r.Context(), r)
	if err != nil {
		s.logf("refused %s %s: %v", r.Method, r.URL.Path, err)
		fail(w, http.StatusServiceUnavailable, "auth_unavailable", "Cannot check your asl-web-ui login: "+err.Error())
		return ""
	}
	if sess.User == "" {
		fail(w, http.StatusUnauthorized, "not_logged_in", "Log in to asl-web-ui first.")
		return ""
	}
	if !s.InGroup(sess.User, Group) {
		fail(w, http.StatusUnauthorized, "not_permitted", "Your account is not in the asl-web-ui group.")
		return ""
	}
	if unsafe && (sess.CSRF == "" || r.Header.Get(CSRFHeader) != sess.CSRF) {
		fail(w, http.StatusForbidden, "bad_csrf", "Your session token is missing or out of date. Reload the page.")
		return ""
	}
	if r.URL.Path == "/api/session" {
		writeJSON(w, http.StatusOK, output.Envelope{OK: true, Data: map[string]string{"user": sess.User, "csrf": sess.CSRF}})
		return ""
	}
	return sess.User
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	usr := s.auth(w, r)
	if usr == "" {
		return
	}
	ctx := r.Context()
	reply := func(data any, err error) {
		if err != nil {
			e := output.ErrorOf(err)
			writeJSON(w, http.StatusBadRequest, output.Envelope{Error: e})
			return
		}
		writeJSON(w, http.StatusOK, output.Envelope{OK: true, Data: data})
	}
	get := r.Method == http.MethodGet
	route := r.Method + " " + r.URL.Path
	switch {
	case get && r.URL.Path == "/api/status":
		reply(s.B.Status(ctx))
		return
	case get && r.URL.Path == "/api/config":
		reply(s.B.Config())
		return
	case get && r.URL.Path == "/api/doctor":
		reply(s.B.Doctor(ctx))
		return
	case get && r.URL.Path == "/api/logs":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 500 {
			n = 50
		}
		reply(s.B.Logs(ctx, r.URL.Query().Get("name"), n))
		return
	case get && r.URL.Path == "/api/backup":
		data, err := s.B.Backup()
		if err != nil {
			reply(nil, err)
			return
		}
		w.Header().Set("Content-Type", "application/yaml")
		w.Header().Set("Content-Disposition", `attachment; filename="bridge.yaml"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
		return
	case get:
		fail(w, http.StatusNotFound, "not_found", "no such API")
		return
	}

	// Changes: one at a time, logged with the user (never the values of secrets).
	var body struct {
		Changes  []Change `json:"changes"`
		Live     bool     `json:"live"`
		Save     bool     `json:"save"`
		Password string   `json:"password"`
		Mode     string   `json:"mode"`
		Connect  bool     `json:"connect"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "bad_request", "request body is not valid JSON")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch route {
	case "POST /api/set":
		kvs := make([]config.KV, 0, len(body.Changes))
		keys := make([]string, 0, len(body.Changes))
		for _, c := range body.Changes {
			if c.Key == "" || len(c.Value) == 0 {
				fail(w, http.StatusBadRequest, "bad_request", "each change needs key and value")
				return
			}
			kvs = append(kvs, config.KV{Key: c.Key, Value: string(c.Value)})
			keys = append(keys, fmt.Sprintf("%s=%s", c.Key, c.Value))
		}
		s.logf("user %s: set %s live=%v save=%v", usr, strings.Join(keys, " "), body.Live, body.Save)
		reply(s.B.Set(ctx, kvs, body.Live, body.Save))
	case "POST /api/password":
		s.logf("user %s: replaced the server password", usr)
		reply(s.B.SetPassword(ctx, body.Password))
	case "POST /api/mute":
		s.logf("user %s: mute %s", usr, body.Mode)
		reply(s.B.Mute(body.Mode))
	case "POST /api/link":
		s.logf("user %s: link connect=%v", usr, body.Connect)
		reply(s.B.Link(ctx, body.Connect))
	default:
		fail(w, http.StatusNotFound, "not_found", "no such API")
	}
}
