package rpc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// server behaves as the one in Ombre's programs does (contrib/epee/src/http_auth.cpp): every connection has a nonce of
// its own, and the first request with it is number 1, the next one number 2.
type server struct {
	login  Login
	mu     sync.Mutex
	nonces map[string]string // by the connection's other end
	counts map[string]int
	calls  []string
	slow   time.Duration
}

var field = func(header, name string) string {
	m := regexp.MustCompile(name + `="?([^",]*)`).FindStringSubmatch(header)
	if m == nil {
		return ""
	}
	return m[1]
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	who, given := r.RemoteAddr, r.Header.Get("Authorization")
	s.counts[who]++
	number := s.counts[who]
	want := ""
	if s.nonces[who] != "" {
		want = authorization(s.login.password, r.URL.Path, "ombre-rpc", s.nonces[who], number, field(given, "cnonce"))
	}
	if given == "" || given != want {
		s.counts[who] = 0
		s.nonces[who] = fmt.Sprintf("nonce%d+/==", len(s.nonces))
		for _, algorithm := range []string{"MD5-sess", "MD5"} {
			w.Header().Add("WWW-authenticate", fmt.Sprintf(`Digest qop="auth",algorithm=%s,realm="ombre-rpc",nonce="%s",stale=false`, algorithm, s.nonces[who]))
		}
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	method := field(strings.ReplaceAll(string(body), `":"`, `="`), "method")
	s.calls = append(s.calls, method)
	time.Sleep(s.slow)
	if method == "vanish" {
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
		return
	}
	if method == "wrong" {
		fmt.Fprint(w, `{"id":"0","jsonrpc":"2.0","error":{"code":-13,"message":"No wallet file"}}`)
		return
	}
	if r.URL.Path != Path {
		_, _ = w.Write(append([]byte(r.URL.Path+" "+r.Header.Get("Content-Type")+" "), body...))
		return
	}
	fmt.Fprint(w, `{"id":"0","jsonrpc":"2.0","result":{"height":18446744073709551615}}`)
}

func start(t *testing.T, login Login) (*server, *httptest.Server, int) {
	s := &server{login: login, nonces: map[string]string{}, counts: map[string]int{}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	return s, h, h.Listener.Addr().(*net.TCPAddr).Port
}

func anybody(int) error { return nil }

func TestCalls(t *testing.T) {
	login := NewLogin()
	s, h, port := start(t, login)
	c := New(port, login, anybody)
	defer c.Close()
	for i := range 5 {
		var r struct{ Height uint64 }
		if err := c.Call(t.Context(), "get_height", nil, &r); err != nil || r.Height != 1<<64-1 {
			t.Fatalf("call %d: %v, %d", i, err, r.Height)
		}
	}
	var p *Problem
	if err := c.Call(t.Context(), "wrong", nil, nil); !errors.As(err, &p) || p.Code != -13 || p.Error() != "No wallet file" {
		t.Errorf("a problem: %v", err)
	}
	for _, all := range []bool{true, false} { // the second time it does not read the answer to its end
		data := make([]byte, 4)
		err := c.Send(t.Context(), "/a.bin", "a/b", []byte("\x00\xff"), func(got *http.Response) (err error) {
			if all {
				data, err = io.ReadAll(got.Body)
			} else {
				_, err = io.ReadFull(got.Body, data)
			}
			return err
		})
		if err != nil || string(data) != "/a.bin a/b \x00\xff"[:len(data)] {
			t.Errorf("another request: %q, %v", data, err)
		}
	}
	stop := errors.New("no more")
	if err := c.Send(t.Context(), "/b.bin", "", nil, func(*http.Response) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a request whose answer nobody wants: %v", err)
	}
	if err := c.Call(t.Context(), "get_height", nil, new(string)); !errors.Is(err, ErrAnswer) {
		t.Errorf("an answer of another kind: %v", err)
	}
	h.CloseClientConnections() // as after a while without a call
	if err := c.Call(t.Context(), "after", nil, nil); err != nil {
		t.Errorf("after the server closed the connection: %v", err)
	}
	if err := c.Call(t.Context(), "vanish", nil, nil); err == nil {
		t.Error("a call without an answer counts as done")
	}
	s.mu.Lock() // it may still be at the last call
	defer s.mu.Unlock()
	if got := strings.Join(s.calls, " "); got != "get_height get_height get_height get_height get_height wrong    get_height after vanish" {
		t.Errorf("the program was asked for: %s", got)
	}
	if len(s.nonces) != 3 { // the second one ends with the answer that nobody wanted
		t.Errorf("%d challenges for 3 connections", len(s.nonces))
	}
}

func TestRefusals(t *testing.T) {
	s, _, port := start(t, NewLogin())
	if err := New(port, NewLogin(), anybody).Call(t.Context(), "x", nil, nil); !errors.Is(err, ErrLogin) || len(s.calls) != 0 {
		t.Errorf("a wrong login: %v, %v", err, s.calls)
	}
	stranger := errors.New("this is somebody else's program")
	if err := New(port, s.login, func(int) error { return stranger }).Call(t.Context(), "x", nil, nil); !errors.Is(err, stranger) || len(s.calls) != 0 {
		t.Errorf("somebody else's program: %v, %v", err, s.calls)
	}
	s.slow = 2 * time.Second
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	begun := time.Now()
	if err := New(port, s.login, anybody).Call(ctx, "x", nil, nil); !errors.Is(err, context.DeadlineExceeded) || time.Since(begun) > time.Second {
		t.Errorf("a call that takes too long: %v after %v", err, time.Since(begun))
	}
}

func TestDoor(t *testing.T) {
	login := NewLogin()
	door := NewDoor(login)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if door.Admits(w, r) {
			fmt.Fprint(w, `{"result":7}`)
		}
	}))
	defer h.Close()
	port := h.Listener.Addr().(*net.TCPAddr).Port
	c := New(port, login, anybody)
	defer c.Close()
	for range 3 {
		var seven int
		if err := c.Call(t.Context(), "x", nil, &seven); err != nil || seven != 7 {
			t.Errorf("with the login: %d, %v", seven, err)
		}
	}
	if err := New(port, NewLogin(), anybody).Call(t.Context(), "x", nil, nil); !errors.Is(err, ErrLogin) {
		t.Errorf("with another one: %v", err)
	}
	right := func(path, nonce string) string { return authorization(login.password, path, realm, nonce, 1, "x") }
	for name, r := range map[string]struct {
		method, path, given string
		want                int
	}{
		"right":               {"POST", "/a", right("/a", door.nonce), 200},
		"nothing":             {"POST", "/a", "", 401},
		"for another path":    {"POST", "/a", right("/b", door.nonce), 401},
		"for another method":  {"GET", "/a", right("/a", door.nonce), 401},
		"for another server":  {"POST", "/a", right("/a", "x"), 401},
		"without the proof":   {"POST", "/a", strings.Split(right("/a", door.nonce), ", response")[0], 401},
		"with an empty proof": {"POST", "/a", strings.Split(right("/a", door.nonce), ", response")[0] + `, response=""`, 401},
	} {
		ask := httptest.NewRequest(r.method, r.path, nil)
		ask.Header.Set("Authorization", r.given)
		got := httptest.NewRecorder()
		if door.Admits(got, ask) != (r.want == 200) || got.Code != r.want || (got.Header().Get("Www-Authenticate") != "") != (r.want == 401) {
			t.Errorf("%s: %d %v", name, got.Code, got.Header())
		}
	}
}

// The example of RFC 2617, section 3.5, with this package's name, method and path in it, computed by hand with md5sum.
func TestAuthorization(t *testing.T) {
	got := authorization("Circle Of Life", Path, "testrealm@host.com", "dcd98b7102dd2f0e8b11d0f600bfb0c093", 1, "0a4f113b")
	if !strings.HasSuffix(got, `response="615b9d497b98afc46d5a56a52ee1e7f2"`) {
		t.Error(got)
	}
}
