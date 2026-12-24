package bridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type host struct {
	mu      sync.Mutex
	calls   []string
	windows int
	again   int
	busy    bool
}

func (h *host) Call(name string, params json.RawMessage) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, name+string(params))
	if name == "wrong" {
		return nil, errors.New("This does not work.")
	}
	return map[string]string{"done": name}, nil
}

func (h *host) Window(open bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if open {
		h.windows++
	} else {
		h.windows--
	}
}

func (h *host) Again() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy {
		return errors.New("closing")
	}
	h.again++
	return nil
}

func (h *host) open() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.windows
}

var page = fstest.MapFS{
	"index.html": {Data: []byte("<!doctype html>the page")},
	"app.js":     {Data: []byte("import './dom'")},
	"dom.js":     {Data: []byte("export {}")},
}

type ask struct {
	method, path, body string
	headers            map[string]string // "" takes a header away
}

// test is a bridge, and a client that keeps no cookies and follows nothing.
type test struct {
	*testing.T
	b      *Bridge
	h      *host
	logged *bytes.Buffer
	cookie string
	code   string // the last one that was used
}

func begin(t *testing.T) *test {
	h, logged := &host{}, &bytes.Buffer{}
	b, err := New(page, h, log.New(logged, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve()
	t.Cleanup(b.Close)
	return &test{T: t, b: b, h: h, logged: logged}
}

func (t *test) send(a ask) *http.Response {
	t.Helper()
	r, err := http.NewRequest(a.method, "http://"+t.b.Address()+a.path, strings.NewReader(a.body))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range a.headers {
		if name == "Host" {
			r.Host = value
		} else if value != "" {
			r.Header.Set(name, value)
		}
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	answer, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

func (t *test) read(a ask) (int, string) {
	t.Helper()
	answer := t.send(a)
	defer answer.Body.Close()
	data, err := io.ReadAll(answer.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer.StatusCode, string(data)
}

func codeOf(page []byte) string {
	return string(regexp.MustCompile(`name="code" value="(\w{32})"`).FindSubmatch(page)[1])
}

// enter opens the start page as a browser does and returns the cookie that comes back.
func (t *test) enter() string {
	t.Helper()
	t.code = codeOf(t.b.Open())
	if !t.b.Expects() {
		t.Error("the window that was asked for is not expected")
	}
	answer := t.send(ask{"POST", "/enter", "code=" + t.code, map[string]string{"Origin": "null", "Content-Type": "application/x-www-form-urlencoded"}})
	defer answer.Body.Close()
	set := answer.Header.Get("Set-Cookie")
	if answer.StatusCode != 200 || !strings.HasSuffix(set, "; Path=/; HttpOnly; SameSite=Strict") {
		t.Fatalf("%d, %q", answer.StatusCode, set)
	}
	if page, _ := io.ReadAll(answer.Body); !strings.Contains(string(page), "\n<link rel=\"icon\" href=\"/favicon.svg\" ") {
		t.Errorf("a page that names no icon: %s", page)
	}
	if t.b.Expects() {
		t.Error("a window is still expected after it has come")
	}
	value, _, _ := strings.Cut(set, ";")
	return value
}

// with is the headers of the wallet's page, with changes.
func (t *test) with(changes ...string) map[string]string {
	h := map[string]string{"Cookie": t.cookie, "Sec-Fetch-Site": "same-origin", "Origin": "http://" + t.b.Address(), "Content-Type": "application/json"}
	for i := 0; i+1 < len(changes); i += 2 {
		h[changes[i]] = changes[i+1]
	}
	return h
}

func TestPage(tt *testing.T) {
	t := begin(tt)
	t.cookie = t.enter()
	for path, want := range map[string]string{"/": "<!doctype html>the page", "/app.js": "import './dom'", "/dom": "export {}"} {
		if status, body := t.read(ask{"GET", path, "", t.with()}); status != 200 || body != want {
			t.Errorf("%s: %d %q", path, status, body)
		}
	}
	if status, _ := t.read(ask{"GET", "/", "", t.with("Sec-Fetch-Site", "none")}); status != 200 {
		t.Errorf("the page, loaded again: %d", status)
	}
	if status, _ := t.read(ask{"GET", "/index.html", "", t.with()}); status != 404 {
		t.Errorf("a file that is not there: %d", status)
	}
	answer := t.send(ask{"GET", "/dom", "", t.with()})
	answer.Body.Close()
	for name, value := range headers {
		if answer.Header.Get(name) != value {
			t.Errorf("%s: %q", name, answer.Header.Get(name))
		}
	}
	if kind := answer.Header.Get("Content-Type"); kind != "text/javascript; charset=utf-8" {
		t.Errorf("a script is %s", kind)
	}
	if status, body := t.read(ask{"POST", "/call/start", `{"a":1}`, t.with()}); status != 200 || body != `{"answer":{"done":"start"}}`+"\n" {
		t.Errorf("a call: %d %s", status, body)
	}
	if status, body := t.read(ask{"POST", "/call/wrong", `{}`, t.with()}); status != 200 || body != `{"answer":null,"problem":"This does not work."}`+"\n" {
		t.Errorf("a call that fails: %d %s", status, body)
	}
	if got := strings.Join(t.h.calls, " "); got != `start{"a":1} wrong{}` {
		t.Errorf("the host was asked for %s", got)
	}
}

func TestRefusals(tt *testing.T) {
	t := begin(tt)
	replaced := codeOf(t.b.Open())
	t.cookie = t.enter()
	form := map[string]string{"Origin": "null", "Content-Type": "application/x-www-form-urlencoded"}
	own := "http://" + t.b.Address()
	_, port, _ := strings.Cut(t.b.Address(), ":")
	for what, a := range map[string]ask{
		"no cookie":                      {"GET", "/", "", t.with("Cookie", "")},
		"a wrong cookie":                 {"GET", "/", "", t.with("Cookie", "ombre="+strings.Repeat("A", 32))},
		"an empty cookie":                {"GET", "/", "", t.with("Cookie", "ombre=")},
		"a script without the cookie":    {"GET", "/app.js", "", t.with("Cookie", "")},
		"the stream without the cookie":  {"GET", "/events", "", t.with("Cookie", "")},
		"another name for this computer": {"GET", "/", "", t.with("Host", "localhost:"+port)},
		"a page whose name points here":  {"GET", "/", "", t.with("Host", "wallet.example.org")},
		"another port":                   {"GET", "/", "", t.with("Host", "127.0.0.1:1")},
		"another page":                   {"GET", "/", "", t.with("Sec-Fetch-Site", "cross-site")},
		"a page on another port":         {"GET", "/", "", t.with("Sec-Fetch-Site", "same-site")},
		"no browser":                     {"GET", "/", "", t.with("Sec-Fetch-Site", "")},
		"a script by its address":        {"GET", "/app.js", "", t.with("Sec-Fetch-Site", "none")},
		"the stream by its address":      {"GET", "/events", "", t.with("Sec-Fetch-Site", "none")},
		"a call from another page":       {"POST", "/call/quit", "{}", t.with("Sec-Fetch-Site", "cross-site")},
		"a call by its address":          {"POST", "/call/quit", "{}", t.with("Sec-Fetch-Site", "none")},
		"a call with another origin":     {"POST", "/call/quit", "{}", t.with("Origin", "http://127.0.0.1:1")},
		"a call from a file":             {"POST", "/call/quit", "{}", t.with("Origin", "null")},
		"a call without an origin":       {"POST", "/call/quit", "{}", t.with("Origin", "")},
		"a call as a form":               {"POST", "/call/quit", "{}", t.with("Content-Type", "text/plain")},
		"a call without the cookie":      {"POST", "/call/quit", "{}", t.with("Cookie", "")},
		"a call that is no JSON":         {"POST", "/call/quit", "{", t.with()},
		"a call that is too long":        {"POST", "/call/quit", `"` + strings.Repeat("x", longestAsk) + `"`, t.with()},
		"a call that is no POST":         {"PUT", "/call/quit", "{}", t.with()},
		"a question before a call":       {"OPTIONS", "/call/quit", "", t.with("Origin", "https://example.org", "Access-Control-Request-Method", "POST")},
		"a code that was replaced":       {"POST", "/enter", "code=" + replaced, form},
		"a code that was used":           {"POST", "/enter", "code=" + t.code, form},
		"a wrong code":                   {"POST", "/enter", "code=" + strings.Repeat("A", 32), form},
		"no code":                        {"POST", "/enter", "code=", form},
		"a code in the address":          {"GET", "/enter?code=" + t.code, "", form},
		"a code from a page":             {"POST", "/enter", "code=" + t.code, map[string]string{"Origin": own}},
		"a knock without the secret":     {"POST", "/again", "", nil},
		"a knock with a wrong secret":    {"POST", "/again", "", map[string]string{knock: "x"}},
		"a knock from a browser":         {"POST", "/again", "", map[string]string{knock: t.b.Knock(), "Sec-Fetch-Site": "same-origin"}},
		"a knock from a page":            {"POST", "/again", "", map[string]string{knock: t.b.Knock(), "Origin": own}},
		"another way to ask for a file":  {"DELETE", "/app.js", "", t.with()},
	} {
		answer := t.send(a)
		answer.Body.Close()
		if answer.StatusCode != 403 || answer.Header.Get("Set-Cookie") != "" || answer.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %d %v", what, answer.StatusCode, answer.Header)
		}
	}
	if len(t.h.calls) != 0 || t.h.again != 0 || t.h.open() != 0 {
		t.Errorf("the host was asked for %v, %d windows", t.h.calls, t.h.again)
	}
	if status, _ := t.read(ask{"GET", "/", "", t.with()}); status != 200 {
		t.Errorf("after all this the page itself gets %d", status)
	}
	for _, text := range []string{t.cookie[len("ombre="):], replaced, t.code, t.b.Knock()} {
		if strings.Contains(t.logged.String(), text) {
			t.Error("the log has a secret")
		}
	}
}

// Browsers that use the bridge as a proxy, or open a tunnel, get nothing.
func TestProxy(tt *testing.T) {
	t := begin(tt)
	t.cookie = t.enter()
	for _, line := range []string{"GET http://example.org/ HTTP/1.1\r\nHost: example.org", "CONNECT example.org:443 HTTP/1.1\r\nHost: example.org:443",
		"GET http://" + t.b.Address() + "/ HTTP/1.1\r\nHost: " + t.b.Address()} {
		status := raw(t, line+"\r\nCookie: "+t.cookie+"\r\nSec-Fetch-Site: same-origin\r\n\r\n")
		if status != "HTTP/1.1 403 Forbidden" {
			t.Errorf("%s: %s", line, status)
		}
	}
}

func (t *test) stream(cookie string) (*bufio.Scanner, func()) {
	t.Helper()
	h := t.with("Cookie", cookie)
	answer := t.send(ask{"GET", "/events", "", h})
	if answer.StatusCode != 200 {
		t.Fatalf("the stream: %d", answer.StatusCode)
	}
	s := bufio.NewScanner(answer.Body)
	if got := line(t, s); got != "retry: 500" {
		t.Errorf("the stream begins with %q", got)
	}
	return s, func() { answer.Body.Close() }
}

func line(t *test, s *bufio.Scanner) string {
	t.Helper()
	for s.Scan() {
		if s.Text() != "" {
			return s.Text()
		}
	}
	return "END"
}

func (t *test) waitWindows(n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); t.h.open() != n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d windows, not %d", t.h.open(), n)
		}
	}
}

func TestStream(tt *testing.T) {
	t := begin(tt)
	t.cookie = t.enter()
	t.b.Show(map[string]int{"number": 1})
	s, stop := t.stream(t.cookie)
	if got := line(t, s); got != `data: {"number":1}` {
		t.Errorf("first: %s", got)
	}
	t.waitWindows(1)
	t.b.Show(map[string]string{"text": "two\nlines"})
	if got := line(t, s); got != `data: {"text":"two\nlines"}` {
		t.Errorf("then: %s", got)
	}
	stop() // the window is closed
	t.waitWindows(0)

	s, stop = t.stream(t.cookie)
	defer stop()
	line(t, s)
	newer := t.enter()
	if one, two, three := line(t, s), line(t, s), line(t, s); one+"|"+two+"|"+three != "event: end|data: moved|END" {
		t.Errorf("a window that has lost the wallet: %s, %s, %s", one, two, three)
	}
	if status, _ := t.read(ask{"GET", "/", "", t.with()}); status != 403 {
		t.Errorf("the page of that window: %d", status)
	}
	s, stop = t.stream(newer)
	defer stop()
	line(t, s)
	t.b.End()
	if one, two, three := line(t, s), line(t, s), line(t, s); one+"|"+two+"|"+three != "event: end|data: closed|END" {
		t.Errorf("at the end: %s, %s, %s", one, two, three)
	}
	t.waitWindows(0)
}

func TestAgain(tt *testing.T) {
	t := begin(tt)
	if err := Ask(t.b.Address(), t.b.Knock()); err != nil || t.h.again != 1 {
		t.Errorf("%v, asked %d times", err, t.h.again)
	}
	if err := Ask(t.b.Address(), "wrong"); err == nil || t.h.again != 1 {
		t.Errorf("a wrong secret: %v, asked %d times", err, t.h.again)
	}
	t.h.busy = true
	if err := Ask(t.b.Address(), t.b.Knock()); err == nil {
		t.Error("a wallet that is closing says that it opened a window")
	}
	t.b.Close()
	if err := Ask(t.b.Address(), t.b.Knock()); err == nil {
		t.Error("a wallet that is gone says that it opened a window")
	}
}

func TestFiles(t *testing.T) {
	for name, files := range map[string]fstest.MapFS{
		"without a page":            {"app.js": {}},
		"with a file of a new kind": {"index.html": {}, "app.exe": {}},
	} {
		if _, err := New(files, &host{}, log.New(io.Discard, "", 0)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLogIsBounded(tt *testing.T) {
	t := begin(tt)
	for range mostToTell + 20 {
		t.read(ask{"GET", "/", "", nil})
	}
	if lines := strings.Count(t.logged.String(), "\n"); lines != mostToTell+1 {
		t.Errorf("%d lines for %d refusals", lines, mostToTell+20)
	}
}
