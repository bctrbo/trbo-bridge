package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/bctrbo/trbo-bridge/internal/config"
)

type fakeBackend struct {
	set   []config.KV
	live  bool
	pw    string
	calls []string
}

func (f *fakeBackend) Status(context.Context) (any, error) {
	return map[string]string{"ok": "yes"}, nil
}
func (f *fakeBackend) Config() (any, error)                { return map[string]int{"tg": 8772}, nil }
func (f *fakeBackend) Doctor(context.Context) (any, error) { return nil, nil }
func (f *fakeBackend) Logs(_ context.Context, name string, n int) (any, error) {
	return map[string]int{name: n}, nil
}
func (f *fakeBackend) Backup() ([]byte, error) { return []byte("schema: 1\n"), nil }
func (f *fakeBackend) Set(_ context.Context, kvs []config.KV, live, _ bool) (any, error) {
	f.set, f.live = kvs, live
	return nil, nil
}
func (f *fakeBackend) SetPassword(_ context.Context, pw string) (any, error) {
	f.pw = pw
	return nil, nil
}
func (f *fakeBackend) Mute(m string) (any, error) {
	f.calls = append(f.calls, "mute "+m)
	return nil, nil
}
func (f *fakeBackend) Link(context.Context, bool) (any, error) { return nil, nil }

const host = "node.example"

func server(b Backend, sess *Session, member bool) *Server {
	return &Server{B: b, Static: fstest.MapFS{"index.html": {Data: []byte("<html>")}},
		Lookup:  func(context.Context, *http.Request) (*Session, error) { return sess, nil },
		InGroup: func(string, string) bool { return member }}
}

func req(method, path, body string, mod ...func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", host)
	if method == http.MethodPost {
		r.Header.Set("Origin", "https://"+host)
		r.Header.Set(CSRFHeader, "tok")
	}
	for _, m := range mod {
		m(r)
	}
	return r
}

func do(s *Server, r *http.Request) (int, map[string]any) {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func code(m map[string]any) string {
	if e, ok := m["error"].(map[string]any); ok {
		return e["code"].(string)
	}
	return ""
}

func TestAuthRefusals(t *testing.T) {
	good := &Session{User: "ve7ka", CSRF: "tok"}
	cases := []struct {
		name   string
		s      *Server
		r      *http.Request
		status int
		code   string
	}{
		{"plain http", server(&fakeBackend{}, good, true),
			req("GET", "/api/status", "", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") }), 403, "https_required"},
		{"spoofed proto: last value counts", server(&fakeBackend{}, good, true),
			req("GET", "/api/status", "", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https, http") }), 403, "https_required"},
		{"not logged in", server(&fakeBackend{}, &Session{}, true), req("GET", "/api/status", ""), 401, "not_logged_in"},
		{"not in group", server(&fakeBackend{}, good, false), req("GET", "/api/status", ""), 401, "not_permitted"},
		{"post from elsewhere", server(&fakeBackend{}, good, true),
			req("POST", "/api/mute", `{"mode":"BOTH"}`, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }), 403, "bad_origin"},
		{"post without origin", server(&fakeBackend{}, good, true),
			req("POST", "/api/mute", `{"mode":"BOTH"}`, func(r *http.Request) { r.Header.Del("Origin") }), 403, "bad_origin"},
		{"post with wrong csrf", server(&fakeBackend{}, good, true),
			req("POST", "/api/mute", `{"mode":"BOTH"}`, func(r *http.Request) { r.Header.Set(CSRFHeader, "nope") }), 403, "bad_csrf"},
		{"post without csrf", server(&fakeBackend{}, good, true),
			req("POST", "/api/mute", `{"mode":"BOTH"}`, func(r *http.Request) { r.Header.Del(CSRFHeader) }), 403, "bad_csrf"},
	}
	for _, c := range cases {
		st, m := do(c.s, c.r)
		if st != c.status || code(m) != c.code {
			t.Errorf("%s: got %d %q, want %d %q", c.name, st, code(m), c.status, c.code)
		}
	}
	// Lookup failing (asl-web-ui down or changed) refuses.
	s := server(&fakeBackend{}, nil, true)
	s.Lookup = func(context.Context, *http.Request) (*Session, error) { return nil, os.ErrNotExist }
	if st, m := do(s, req("GET", "/api/status", "")); st != 503 || code(m) != "auth_unavailable" {
		t.Errorf("lookup error: %d %v", st, m)
	}
}

func TestAuthorisedRequests(t *testing.T) {
	b := &fakeBackend{}
	s := server(b, &Session{User: "ve7ka", CSRF: "tok"}, true)
	if st, m := do(s, req("GET", "/api/status", "")); st != 200 || m["ok"] != true {
		t.Errorf("status: %d %v", st, m)
	}
	if st, m := do(s, req("GET", "/api/session", "")); st != 200 || m["data"].(map[string]any)["csrf"] != "tok" {
		t.Errorf("session: %d %v", st, m)
	}
	body := `{"changes":[{"key":"identity.location","value":"BC: bench"},{"key":"talkgroup.tg","value":91}],"live":true}`
	if st, m := do(s, req("POST", "/api/set", body)); st != 200 {
		t.Fatalf("set: %d %v", st, m)
	}
	// JSON values pass through as YAML: the string stays quoted.
	if len(b.set) != 2 || b.set[0].Value != `"BC: bench"` || b.set[1].Value != "91" || !b.live {
		t.Errorf("set got %+v", b.set)
	}
	if st, _ := do(s, req("POST", "/api/password", `{"password":"x y"}`)); st != 200 || b.pw != "x y" {
		t.Errorf("password: %d %q", st, b.pw)
	}
}

func TestStaticRedirectsToHTTPS(t *testing.T) {
	s := server(&fakeBackend{}, nil, true)
	r := req("GET", "/", "", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "http") })
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "https://"+host+Prefix {
		t.Errorf("got %d %q", w.Code, w.Header().Get("Location"))
	}
	w = httptest.NewRecorder()
	s.ServeHTTP(w, req("GET", "/", ""))
	if w.Code != 200 || w.Body.String() != "<html>" {
		t.Errorf("index: %d %q", w.Code, w.Body.String())
	}
}

func TestParseSession(t *testing.T) {
	for body, want := range map[string]string{
		`{"user": "ve7ka", "csrf": "abc", "keep": false}`: "ve7ka",
		`{"user": null, "hostname": "asl-node"}`:          "",
	} {
		s, err := ParseSession(200, strings.NewReader(body))
		if err != nil || s.User != want {
			t.Errorf("%s: %+v %v", body, s, err)
		}
	}
	for _, body := range []string{`{"name": "ve7ka"}`, `{"user": "ve7ka"}`, `{"user": 7, "csrf": "x"}`, `not json`} {
		if _, err := ParseSession(200, strings.NewReader(body)); err == nil {
			t.Errorf("%s: want error (fail closed)", body)
		}
	}
	if _, err := ParseSession(500, strings.NewReader(`{"user":"x","csrf":"y"}`)); err == nil {
		t.Error("HTTP 500 must fail")
	}
}

// The real lookup, against a fake asl-web-ui on a unix socket.
func TestLookupOverSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "web.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var gotProto, gotOtherCookie string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotProto = r.Header.Get("X-Forwarded-Proto")
		if c, err := r.Cookie("other"); err == nil {
			gotOtherCookie = c.Value
		}
		if c, err := r.Cookie(CookieName); err == nil && c.Value == "good" {
			w.Write([]byte(`{"user": "ve7ka", "csrf": "tok"}`))
			return
		}
		w.Write([]byte(`{"user": null}`))
	})}
	go srv.Serve(l)
	defer srv.Close()

	lookup := NewLookup(sock)
	r := req("GET", "/api/status", "")
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "good"})
	r.AddCookie(&http.Cookie{Name: "other", Value: "leak"})
	s, err := lookup(context.Background(), r)
	if err != nil || s.User != "ve7ka" || s.CSRF != "tok" {
		t.Fatalf("%+v %v", s, err)
	}
	if gotProto != "https" || gotOtherCookie != "" {
		t.Errorf("proto %q, forwarded other cookie %q", gotProto, gotOtherCookie)
	}
	r = req("GET", "/api/status", "")
	r.AddCookie(&http.Cookie{Name: CookieName, Value: "bad"})
	if s, err := lookup(context.Background(), r); err != nil || s.User != "" {
		t.Errorf("bad cookie: %+v %v", s, err)
	}
	if _, err := NewLookup(filepath.Join(t.TempDir(), "none.sock"))(context.Background(), r); err == nil {
		t.Error("no socket must be an error")
	}
}
