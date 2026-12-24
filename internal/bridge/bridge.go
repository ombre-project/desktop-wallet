// Package bridge serves the wallet's page to its window, and nothing to anybody else. It listens on a port of 127.0.0.1
// that the system chooses. Every program on this computer can connect there, and so can web pages in a browser, so what
// comes in must pass all of these:
//
//   - the connection comes from the wallet's own account, where the system says so (package account);
//   - it is meant for exactly this address: a web page that has its own name point to 127.0.0.1 fails here;
//   - it carries the cookie of the window that has the wallet. A window gets it for a code that works once, and the code
//     is in a file that only this account can read; no command line has it, and no other window;
//   - it comes from the wallet's own page, as browsers say of every request (Sec-Fetch-Site), and what is to change
//     something says so again (Origin) and carries JSON, which other pages cannot send without being asked first.
package bridge

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/account"
)

const (
	cookie     = "ombre"
	knock      = "X-Ombre-Knock" // carries the secret with which a wallet that is started again asks for a window
	longestAsk = 1 << 20         // bytes of a request
	quiet      = 20 * time.Second
	mostToTell = 100              // refusals that the log takes, so that nobody can fill the disk with them
	comeBack   = "retry: 500\n\n" // ms after which the page connects again: browsers wait for seconds by themselves
)

// Host is what the page talks to.
type Host interface {
	// Call does what the page asks for, and returns the answer or a sentence for the person.
	Call(name string, params json.RawMessage) (any, error)
	// Window says that the page has connected or that its connection is gone.
	Window(open bool)
	// Again opens another window, because the wallet was started again.
	Again() error
}

// Bridge is the server.
type Bridge struct {
	host     Host
	log      *log.Logger
	listener net.Listener
	server   *http.Server
	address  string
	files    map[string]file
	knocking string // the secret of Again

	mu      sync.Mutex
	code    string        // turns a window into the one that has the wallet; "" when there is none
	session string        // the cookie of that window; "" before there is one
	state   []byte        // what the page shows, as JSON
	over    string        // why the streams end: "" while they do not
	changed chan struct{} // closed, and made anew, at every change of the above
	refused int
}

type file struct {
	kind string
	data []byte
}

// New makes a bridge that listens, and serves the files of a page. It answers from Serve on.
func New(page fs.FS, host Host, logger *log.Logger) (*Bridge, error) {
	files, err := read(page)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := &Bridge{
		host: host, log: logger, address: l.Addr().String(), files: files, knocking: secret(),
		state: []byte("null"), changed: make(chan struct{}),
	}
	b.listener = &ownListener{Listener: l, log: logger}
	b.server = &http.Server{
		Handler:           http.HandlerFunc(b.answer),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	return b, nil
}

// secret is 32 random letters and digits, 160 bits of them.
func secret() string { return rand.Text() + rand.Text()[:6] }

// Serve answers until Close.
func (b *Bridge) Serve() { _ = b.server.Serve(b.listener) }

// Close ends all connections.
func (b *Bridge) Close() { _ = b.server.Close() }

// Address is where the bridge listens, such as 127.0.0.1:40000.
func (b *Bridge) Address() string { return b.address }

// Knock is the secret with which another process of this account may ask for a window (see Ask).
func (b *Bridge) Knock() string { return b.knocking }

// Open makes a new code for one window and returns a page that brings it here: a browser that opens that page gets the
// wallet. Codes that were made before work no more.
func (b *Bridge) Open() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.code = secret()
	return fmt.Appendf(nil, start, b.address, b.code)
}

// Expects says whether a window is still to come: the last code has not been used.
func (b *Bridge) Expects() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.code != ""
}

// start sends the code in the body of a request: neither the address of the page nor the history has it.
const start = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Ombre wallet</title>
<meta name="color-scheme" content="light dark">
<form method="post" action="http://%s/enter"><input type="hidden" name="code" value="%s"></form>
<script>document.forms[0].submit();</script>
</html>
`

// next leads on to the page from an address of its own, so that the browser sends the cookie along (SameSite=Strict). It
// names the page's icon, because browsers look for /favicon.ico in place of an icon that is not named.
const next = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Ombre wallet</title>
<meta name="color-scheme" content="light dark">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<meta http-equiv="refresh" content="0;url=/">
</html>
`

// Show gives the page a new state.
func (b *Bridge) Show(state any) {
	data, err := json.Marshal(state)
	if err != nil {
		b.log.Printf("the page's state cannot be written: %v", err)
		return
	}
	b.change(func() { b.state = data })
}

// End tells the page that the wallet is closed, and ends its connection.
func (b *Bridge) End() { b.change(func() { b.over = "closed" }) }

func (b *Bridge) change(do func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	do()
	close(b.changed)
	b.changed = make(chan struct{})
}

// ------------------------------------------------------------------------------------------------ who may ask

// ownListener passes on connections from the wallet's own account only.
type ownListener struct {
	net.Listener
	log     *log.Logger
	refused int
}

func (l *ownListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if account.Peer(c) != account.Foreign {
			return c, nil
		}
		_ = c.Close()
		if l.refused++; l.refused <= mostToTell {
			l.log.Printf("refused a connection from another account")
		}
	}
}

func same(a, b string) bool { return b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// headers are on every answer. The page can load what this address serves, and nothing else, and no page can hold it.
var headers = map[string]string{
	"Cache-Control": "no-store",
	"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; " +
		"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; " +
		"require-trusted-types-for 'script'; trusted-types 'none'",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
	"Permissions-Policy":           "camera=(), display-capture=(), geolocation=(), microphone=(), payment=(), usb=()",
	"Referrer-Policy":              "no-referrer",
	"X-Content-Type-Options":       "nosniff",
	"X-Frame-Options":              "DENY",
}

func (b *Bridge) answer(w http.ResponseWriter, r *http.Request) {
	for name, value := range headers {
		w.Header().Set(name, value)
	}
	if r.Host != b.address || r.URL.Host != "" {
		b.refuse(w, r, "it is meant for another address")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, longestAsk)
	switch {
	case r.URL.Path == "/enter":
		b.enter(w, r)
	case r.URL.Path == "/again":
		b.again(w, r)
	case !b.hasWallet(r):
		b.refuse(w, r, "it does not come from the wallet's window")
	case !fromPage(r):
		b.refuse(w, r, "it comes from another page")
	case r.URL.Path == "/events" && r.Method == http.MethodGet:
		b.events(w, r)
	case strings.HasPrefix(r.URL.Path, "/call/") && r.Method == http.MethodPost:
		b.call(w, r)
	case r.Method == http.MethodGet:
		b.file(w, r)
	default:
		b.refuse(w, r, "it is nothing that the page asks for")
	}
}

// refuse says no. The reason is for the log: whoever asked learns nothing.
func (b *Bridge) refuse(w http.ResponseWriter, r *http.Request, why string) {
	b.mu.Lock()
	b.refused++
	count := b.refused
	b.mu.Unlock()
	if count <= mostToTell {
		b.log.Printf("refused %.10q %.60q: %s", r.Method, r.URL.Path, why)
	}
	if count == mostToTell {
		b.log.Printf("further refusals are not logged")
	}
	w.Header().Set("Connection", "close")
	http.Error(w, "Only the wallet's own window can open this.", http.StatusForbidden)
}

func (b *Bridge) hasWallet(r *http.Request) bool {
	c, err := r.Cookie(cookie)
	b.mu.Lock()
	defer b.mu.Unlock()
	return err == nil && same(c.Value, b.session)
}

// fromPage says whether the browser made a request for the wallet's page itself, or, for the page, because somebody
// asked for it there, as with the key to load it again.
func fromPage(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "same-origin" || site == "none" && r.URL.Path == "/" && r.Method == http.MethodGet
}

// enter gives the cookie to the window that brings the code.
func (b *Bridge) enter(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); r.Method != http.MethodPost || origin != "null" { // it comes from a file
		b.refuse(w, r, "it does not come from the start page")
		return
	}
	given := r.PostFormValue("code")
	b.mu.Lock()
	right := same(given, b.code)
	if right {
		b.code, b.session = "", secret()
	}
	session := b.session
	b.mu.Unlock()
	if !right {
		b.refuse(w, r, "it has no code, or one that was used")
		return
	}
	b.change(func() {}) // the stream of a window that had the wallet before ends
	b.log.Printf("a window has the wallet: %.200q", r.UserAgent())
	http.SetCookie(w, &http.Cookie{Name: cookie, Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, next)
}

// ------------------------------------------------------------------------------------------------ what the page asks for

func (b *Bridge) file(w http.ResponseWriter, r *http.Request) {
	f, found := b.files[r.URL.Path]
	if !found {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.kind)
	_, _ = w.Write(f.data)
}

// events is the page's stream: every state of the wallet, as it changes. While it is open, the window is.
func (b *Bridge) events(w http.ResponseWriter, r *http.Request) {
	own, _ := r.Cookie(cookie)
	out := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(text string) bool {
		_ = out.SetWriteDeadline(time.Now().Add(quiet))
		_, err := io.WriteString(w, text)
		return err == nil && out.Flush() == nil
	}
	b.host.Window(true)
	defer b.host.Window(false)
	if !send(comeBack) {
		return
	}
	var shown []byte
	for {
		b.mu.Lock()
		state, over, changed := b.state, b.over, b.changed
		if !same(own.Value, b.session) {
			over = "moved" // to a newer window
		}
		b.mu.Unlock()
		if over != "" {
			send("event: end\ndata: " + over + "\n\n")
			return
		}
		if string(state) != string(shown) {
			if !send("data: " + string(state) + "\n\n") {
				return
			}
			shown = state
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-time.After(quiet):
			if !send(": still here\n\n") {
				return
			}
		}
	}
}

func (b *Bridge) call(w http.ResponseWriter, r *http.Request) {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Header.Get("Origin") != "http://"+b.address || kind != "application/json" {
		b.refuse(w, r, "it is not a call of the page")
		return
	}
	params, err := io.ReadAll(r.Body)
	if err != nil || !json.Valid(params) {
		b.refuse(w, r, "it cannot be read")
		return
	}
	var answer struct {
		Answer  any    `json:"answer"`
		Problem string `json:"problem,omitempty"`
	}
	if answer.Answer, err = b.host.Call(strings.TrimPrefix(r.URL.Path, "/call/"), params); err != nil {
		answer.Answer, answer.Problem = nil, err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// ------------------------------------------------------------------------------------------------ a wallet that is started again

func (b *Bridge) again(w http.ResponseWriter, r *http.Request) {
	switch { // browsers add Sec-Fetch-Site to all that they send, and Ask does not
	case r.Method != http.MethodPost, r.Header.Get("Sec-Fetch-Site") != "", r.Header.Get("Origin") != "", !same(r.Header.Get(knock), b.knocking):
		b.refuse(w, r, "it does not come from another process of the wallet")
	default:
		if err := b.host.Again(); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		}
	}
}

// Ask asks the wallet that listens at address to open a window.
func Ask(address, secret string) error {
	r, err := http.NewRequest(http.MethodPost, "http://"+address+"/again", nil)
	if err != nil {
		return err
	}
	r.Header.Set(knock, secret)
	direct := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}} // no proxy
	answer, err := direct.Do(r)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return errors.New("the wallet that is running opened no window")
	}
	return nil
}

// ------------------------------------------------------------------------------------------------ the page's files

var kinds = map[string]string{
	".html":  "text/html; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".svg":   "image/svg+xml",
	".txt":   "text/plain; charset=utf-8",
	".woff2": "font/woff2",
}

// read takes the files of the page into memory. A script is there without its .js too: that is how the scripts name one
// another, as in the web wallet's, where a bundler follows such names.
func read(page fs.FS) (map[string]file, error) {
	files := map[string]file{}
	err := fs.WalkDir(page, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		kind := kinds[path.Ext(name)]
		if kind == "" {
			return fmt.Errorf("the page has a file of an unknown kind: %s", name)
		}
		data, err := fs.ReadFile(page, name)
		if err != nil {
			return err
		}
		files["/"+name] = file{kind, data}
		if script, is := strings.CutSuffix(name, ".js"); is {
			files["/"+script] = file{kind, data}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	index, found := files["/index.html"]
	if !found {
		return nil, errors.New("the page has no index.html")
	}
	delete(files, "/index.html")
	files["/"] = index
	return files, nil
}
