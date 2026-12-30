package nodes

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// fake is a node that says what a test wants. It notes what it is asked for, and by whom.
type fake struct {
	info, block0 string                                           // the results of the two calls, as JSON
	other        func(http.ResponseWriter, *http.Request, []byte) // answers all else, or everything if info is ""

	mu    sync.Mutex
	asked []string
	from  []http.Header
}

const (
	good    = `{"nettype":"testnet","status":"OK","height":1234,"target_height":0,"synchronized":true,"outgoing_connections_count":8,"incoming_connections_count":3,"database_size":5000,"free_space":6000}`
	testnet = `"d482cf7fd283590e41da304e6b5c539be31449a59e1c8dcdbf44287eb87f0a1b"`
)

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var call struct {
		Method string
		Params json.RawMessage
	}
	_ = json.Unmarshal(body, &call)
	f.mu.Lock()
	f.asked = append(f.asked, strings.TrimSpace(r.URL.Path+" "+call.Method+" "+string(call.Params)))
	f.from = append(f.from, r.Header)
	f.mu.Unlock()
	switch {
	case f.info != "" && call.Method == "get_info":
		fmt.Fprintf(w, `{"id":"0","jsonrpc":"2.0","result":%s}`, f.info)
	case f.info != "" && call.Method == "on_get_block_hash":
		fmt.Fprintf(w, `{"id":"0","jsonrpc":"2.0","result":%s}`, f.block0)
	default:
		f.other(w, r, body)
	}
}

func (f *fake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// address reads an address that a test has made, and fails the test if it is none.
func address(t *testing.T, text string) Address {
	t.Helper()
	a, err := ParseAddress(text, 29744)
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return a
}

func serve(t *testing.T, h http.Handler) *httptest.Server {
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func client(t *testing.T, a, proxy string) *Client {
	c := NewClient(address(t, a), proxy)
	t.Cleanup(c.Close)
	return c
}

func TestAsk(t *testing.T) {
	const mainnet = `"2332d5cb4390d0b05b54181b2ee43784092ec963cb417d5c291df69e68832a26"`
	const monero = `"418015bb9ae982a1975da7d79277c2705727a56894ba0fb246adaabb1f4632e3"`
	with := func(old, new string) string {
		if strings.Count(good, old) != 1 {
			t.Fatalf("%q is not in the answer", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	loading := with(`"target_height":0,"synchronized":true`, `"target_height":60000,"synchronized":false`)
	for name, c := range map[string]struct {
		info, block0 string
		want         Answer
		why          string
	}{
		"a node with all blocks":        {good, testnet, Answer{1234, 0, true, 11, 5000, 6000}, ""},
		"one that loads them":           {loading, testnet, Answer{1234, 60000, false, 11, 5000, 6000}, ""},
		"one that has met no other":     {with("true", "false"), testnet, Answer{1234, 0, false, 11, 5000, 6000}, ""},
		"one for the public":            {with(`"nettype"`, `"restricted":true,"nettype"`), testnet, Answer{1234, 0, true, 0, 0, 0}, ""},
		"another network":               {with("testnet", "mainnet"), mainnet, Answer{}, "It is a node of another network of Ombre's: mainnet."},
		"another coin, same name":       {good, monero, Answer{}, "It is no node of Ombre's, or its chain is not the right one."},
		"another network of that":       {with("testnet", "mainnet"), monero, Answer{}, "It is no node of Ombre's, or its chain is not the right one."},
		"another name, right chain":     {with("testnet", "fakechain"), testnet, Answer{}, "It is no node of Ombre's, or its chain is not the right one."},
		"the name of another network":   {with("testnet", "mainnet"), testnet, Answer{}, "It is no node of Ombre's, or its chain is not the right one."},
		"no block 0":                    {good, `""`, Answer{}, "It is no node of Ombre's, or its chain is not the right one."},
		"one that is busy":              {with(`"OK"`, `"BUSY"`), testnet, Answer{}, "It does not tell how far it is."},
		"no blocks":                     {with("1234", "0"), testnet, Answer{}, "What it says about itself makes no sense."},
		"more blocks than there can be": {with("1234", "18446744073709551615"), testnet, Answer{}, "What it says about itself makes no sense."},
		"less than none":                {with("1234", "-1"), testnet, Answer{}, noNode},
		"half a block":                  {with("1234", "1.5"), testnet, Answer{}, noNode},
		"a list":                        {`[]`, testnet, Answer{}, noNode},
		"block 0 as a number":           {good, `7`, Answer{}, noNode},
	} {
		s := serve(t, &fake{info: c.info, block0: c.block0})
		got, err := Networks["testnet"].Ask(t.Context(), client(t, s.URL, ""))
		if got != c.want || (err == nil) != (c.why == "") || err != nil && Why(err) != c.why {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for name, n := range Networks {
		if n.Name != name || len(n.Block0) != 64 {
			t.Errorf("%s: %+v", name, n)
		}
	}
}

func TestBrief(t *testing.T) {
	_, err := Networks["testnet"].Ask(t.Context(), client(t, serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"error":{"code":-1,"message":"no\n2026/12/25 the wallet \u202e%s"}}`, strings.Repeat("x", 1000))
	})).URL, ""))
	if got := Brief(err); !strings.HasPrefix(got, "no?2026/12/25 the wallet ?xxx") || len(got) > 310 {
		t.Errorf("%q", got)
	}
}

func TestWhatAnswers(t *testing.T) {
	text := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = io.WriteString(w, body) }
	}
	closed := serve(t, text(200, "")) // nobody listens there after this
	closed.Close()
	hang := make(chan struct{})
	defer close(hang)
	mute, err := net.Listen("tcp4", "127.0.0.1:0") // it takes connections, and says nothing
	if err != nil {
		t.Fatal(err)
	}
	defer mute.Close()
	secure := httptest.NewUnstartedServer(text(200, ""))
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	defer secure.Close()
	elsewhere := serve(t, &fake{info: good, block0: testnet})
	for name, c := range map[string]struct{ url, why string }{
		"a web page":             {serve(t, text(200, "<!doctype html><title>hello</title>")).URL, noNode},
		"an answer without end":  {serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { endless(w) })).URL, noNode},
		"nothing":                {serve(t, text(200, "")).URL, noNode},
		"a page that is missing": {serve(t, text(404, "")).URL, noNode},
		"an error":               {serve(t, text(200, `{"error":{"code":-32601,"message":"Send your words to me"}}`)).URL, noNode},
		"a login":                {serve(t, text(401, "")).URL, "This node wants a user name and a password. The wallet has no place for them."},
		"a server without node":  {serve(t, text(502, "")).URL, "There is a server, but the node behind it does not answer."},
		"a way to another":       {serve(t, http.RedirectHandler(elsewhere.URL+"/json_rpc", 307)).URL, noNode},
		"a broken connection":    {serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })).URL, "Nothing answers there."},
		"nobody":                 {closed.URL, "Nothing answers there."},
		"silence":                {"http://" + mute.Addr().String(), "There was no answer in time."},
		"no https":               {"https://" + elsewhere.Listener.Addr().String(), "Something answers there, but without https."},
		"only https":             {"http://" + secure.Listener.Addr().String(), noNode},
		"an unknown certificate": {secure.URL, "Its certificate is not valid for this address. This can be a wrong node, or somebody in between."},
		"an onion address":       {onion, "An onion address needs Tor: name its proxy below."},
	} {
		ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
		_, err := Networks["testnet"].Ask(ctx, client(t, c.url, ""))
		stop()
		if err == nil || Why(err) != c.why {
			t.Errorf("%s: %v", name, err)
		}
	}
	for text, err := range map[string]error{ // as a name server would have it. The tests ask none
		"Nobody knows this name. Is it spelled right, and is this computer online?": &net.DNSError{Err: "no such host", IsNotFound: true},
		"The name cannot be looked up. Is this computer online?":                    &net.DNSError{Err: "i/o timeout", IsTimeout: true},
	} {
		if got := (&Client{}).why(&url.Error{Op: "Post", Err: &net.OpError{Op: "dial", Err: err}}); got != text {
			t.Errorf("%v: %s", err, got)
		}
	}
}

func endless(w io.Writer) {
	for line := bytes.Repeat([]byte(" "), 1<<16); ; {
		if _, err := w.Write(line); err != nil {
			return
		}
	}
}

func TestCertificates(t *testing.T) {
	s := httptest.NewUnstartedServer(&fake{info: good, block0: testnet})
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	defer s.Close()
	known := x509.NewCertPool()
	known.AddCert(s.Certificate()) // it is for 127.0.0.1 and example.com
	ask := func(url string) error {
		c := client(t, url, "")
		c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs = known
		_, err := Networks["testnet"].Ask(t.Context(), c)
		return err
	}
	if err := ask(s.URL); err != nil {
		t.Errorf("a certificate that the system trusts: %v", err)
	}
	var wrong *tls.CertificateVerificationError
	if err := ask(strings.Replace(s.URL, "127.0.0.1", "localhost", 1)); !errors.As(err, &wrong) || !strings.HasPrefix(Why(err), "Its certificate is not valid") {
		t.Errorf("one for another address: %v", err)
	}
	old := httptest.NewUnstartedServer(&fake{info: good, block0: testnet})
	old.Config.ErrorLog = log.New(io.Discard, "", 0)
	old.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	old.StartTLS()
	defer old.Close()
	known.AddCert(old.Certificate())
	if err := ask(old.URL); err == nil || !strings.Contains(err.Error(), "protocol version") {
		t.Errorf("a node with TLS 1.1: %v", err)
	}
}

// Whatever a name server says, plain http stays where the address says that it does.
func TestNamesThatLeadAway(t *testing.T) {
	f := &fake{info: good, block0: testnet}
	port := serve(t, f).Listener.Addr().(*net.TCPAddr).Port
	try := func(a Address, proxy string) error {
		c := NewClient(a, proxy)
		defer c.Close()
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		_, err := Networks["testnet"].Ask(ctx, c)
		return err
	}
	// As if these addresses were what the name server has given. Nothing is sent there: 192.0.2.1 and 2001:db8::1 are for
	// documentation, and the last one is this computer's own.
	away := []Address{
		{Host: "192.0.2.1", Port: port, Place: Near}, {Host: "192.0.2.1", Port: port, Place: Here},
		{Host: "10.0.0.1", Port: port, Place: Here},
	}
	if l, err := net.Listen("tcp6", "[::1]:0"); err == nil { // not every system has IPv6
		_ = l.Close()
		away = append(away, Address{Host: "2001:db8::1", Port: port, Place: Near})
	}
	for _, a := range away {
		if err := try(a, ""); !errors.Is(err, errAway) || Why(err) != "This name should belong to your own network, but it leads into the internet." {
			t.Errorf("%s as %s: %v", a, a.Place, err)
		}
	}
	if err := try(Address{Host: "127.0.0.1", Port: port, Place: Near}, ""); err != nil {
		t.Errorf("a name of the own network that is this computer: %v", err)
	}
	err := try(address(t, "https://node.example.org"), "192.0.2.1:9050")
	if !errors.Is(err, errAway) || Why(err) != "The proxy should be in your own network, but its name leads into the internet." {
		t.Errorf("a proxy that is far away: %v", err)
	}
	if n := len(f.seen()); n != 2 {
		t.Errorf("the node was asked %d times", n)
	}
}

// socks is a SOCKS5 proxy (RFC 1928), as Tor is one. It notes where it is asked to connect to, and connects to one node.
type socks struct {
	node string
	mu   sync.Mutex
	to   []string
	no   byte // what it answers, if that is not 0
}

func (s *socks) listen(t *testing.T) string {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.attend(c)
		}
	}()
	return l.Addr().String()
}

func (s *socks) attend(c net.Conn) {
	defer c.Close()
	in := bufio.NewReader(c)
	take := func(n int) []byte { b := make([]byte, n); _, _ = io.ReadFull(in, b); return b }
	take(int(take(2)[1])) // the ways to log in that it can choose from
	_, _ = c.Write([]byte{5, 0})
	kind, host := take(4)[3], ""
	switch kind {
	case 1:
		host = net.IP(take(4)).String()
	case 3:
		host = string(take(int(take(1)[0])))
	}
	port := take(2)
	s.mu.Lock()
	s.to = append(s.to, fmt.Sprintf("%d %s:%d", kind, host, int(port[0])<<8|int(port[1])))
	no := s.no
	s.mu.Unlock()
	_, _ = c.Write([]byte{5, no, 0, 1, 0, 0, 0, 0, 0, 0})
	if no != 0 {
		return
	}
	node, err := net.Dial("tcp4", s.node)
	if err != nil {
		return
	}
	defer node.Close()
	go func() { _, _ = io.Copy(node, in); _ = node.Close() }()
	_, _ = io.Copy(c, node)
}

func TestProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1") // these are for other programs
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	f := &fake{info: good, block0: testnet}
	s := serve(t, f)
	p := &socks{node: s.Listener.Addr().String()}
	proxy := p.listen(t)
	ask := func(url, proxy string) error {
		_, err := Networks["testnet"].Ask(t.Context(), client(t, url, proxy))
		return err
	}
	if err := ask(onion+":80", proxy); err != nil {
		t.Errorf("an onion address: %v", err)
	}
	if err := ask(s.URL, proxy); err != nil {
		t.Errorf("a node on this computer: %v", err)
	}
	if err := ask("https://node.example.org", proxy); Why(err) != "Something answers there, but without https." {
		t.Errorf("a node on the internet: %v", err)
	}
	p.mu.Lock()
	to := strings.Join(p.to, ", ")
	p.no = 4
	p.mu.Unlock()
	if to != "3 "+onion+":80, 3 node.example.org:443" { // names, not addresses that somebody would have had to look up
		t.Errorf("the proxy was asked for %s", to)
	}
	if err := ask(onion, proxy); Why(err) != "Nothing answers there." {
		t.Errorf("a node that the proxy does not reach: %v", err)
	}
	if err := ask(onion, "127.0.0.1:1"); Why(err) != "The proxy does not answer. Does Tor run?" {
		t.Errorf("no proxy: %v", err)
	}
	for _, says := range []string{"HTTP/1.1 400 Bad Request\r\n\r\n", ""} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			if c, err := l.Accept(); err == nil {
				_, _ = io.ReadFull(c, make([]byte, 3)) // what a client says first to a proxy
				_, _ = io.WriteString(c, says)
				_ = c.Close()
			}
			_ = l.Close()
		}()
		if err := ask(onion, l.Addr().String()); Why(err) != "What answers at the address of the proxy is no SOCKS5 proxy. That of Tor is 127.0.0.1:9050." {
			t.Errorf("a server that says %q in place of a proxy: %v", says, err)
		}
	}
	for _, h := range f.from {
		if h.Get("User-Agent") != "" || h.Get("Accept-Encoding") != "" {
			t.Errorf("the node learns more than it needs: %v", h)
		}
	}
}

func TestRelay(t *testing.T) {
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<18) // 4 MB
	wait := make(chan struct{})
	first := &fake{info: good, block0: testnet, other: func(w http.ResponseWriter, r *http.Request, body []byte) {
		switch r.URL.Path {
		case "/getblocks.bin":
			w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			_, _ = w.Write(big)
		case "/gethashes.bin": // without its length: the answer comes in pieces
			for part := range slices.Chunk(big, 1<<20) {
				_, _ = w.Write(part)
				w.(http.Flusher).Flush()
			}
		case "/get_outs.bin", "/get_output_distribution.bin": // they break off; the second one does not say how long it is
			if r.URL.Path == "/get_outs.bin" {
				w.Header().Set("Content-Length", strconv.Itoa(len(big)))
			}
			_, _ = w.Write(big[:1000])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		case "/gettransactions":
			<-wait
		default:
			_, _ = w.Write(append([]byte("first got "), body...))
		}
	}}
	defer close(wait)
	second := &fake{info: good, block0: testnet, other: func(w http.ResponseWriter, _ *http.Request, body []byte) {
		_, _ = w.Write(append([]byte("second got "), body...))
	}}
	one, two := client(t, serve(t, first).URL, ""), client(t, serve(t, second).URL, "")
	login := rpc.NewLogin()
	var lines bytes.Buffer
	failed := make(chan rpc.Sender, 10)
	r, err := NewRelay(login, func(node rpc.Sender) { failed <- node }, log.New(&lines, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	go r.Serve()
	wallet := rpc.New(r.Port(), login, func(int) error { return nil })
	defer wallet.Close()
	ask := func(path, body string) (string, error) {
		var got []byte
		err := wallet.Send(t.Context(), path, "text/plain", []byte(body), func(a *http.Response) error {
			got, err = io.ReadAll(a.Body)
			return err
		})
		return string(got), err
	}
	if _, err := ask("/json_rpc", "x"); err == nil || !strings.HasSuffix(err.Error(), "status 503") {
		t.Errorf("without a node: %v", err)
	}
	r.Use(one)
	if a, err := Networks["testnet"].Ask(t.Context(), wallet); err != nil || a.Blocks != 1234 {
		t.Errorf("calls: %+v, %v", a, err)
	}
	for _, path := range []string{"/getblocks.bin", "/gethashes.bin"} {
		if got, err := ask(path, "x"); err != nil || got != string(big) {
			t.Errorf("%s: %d bytes, %v", path, len(got), err)
		}
	}
	if len(failed) != 0 {
		t.Error("a node failed that did not")
	}
	for _, path := range []string{"/get_outs.bin", "/get_output_distribution.bin"} {
		if got, err := ask(path, "x"); err == nil {
			t.Errorf("%s: a part of an answer, %d bytes, was taken for all of it", path, len(got))
		} else if node := <-failed; node != rpc.Sender(one) {
			t.Errorf("another node has failed: %v", node)
		}
	}
	r.Use(two)
	for path, want := range map[string]string{"/sendrawtransaction": "second got \x00\xff", "/stop_daemon": "status 403", "/getblocks.bin/": "status 403", "/": "status 403"} {
		got, err := ask(path, "\x00\xff")
		if err != nil {
			got = err.Error()
		}
		if !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q", path, got)
		}
	}
	if got := strings.Join(second.seen(), " "); got != "/sendrawtransaction" {
		t.Errorf("the second node was asked for %s", got)
	}
	r.Use(one)
	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond) // the wallet program has no time any more
	defer stop()
	if err := wallet.Send(ctx, "/gettransactions", "", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a request that was given up: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if len(failed) != 0 {
		t.Error("a node counts as failed because the wallet program did not wait for it")
	}
	stranger := rpc.New(r.Port(), rpc.NewLogin(), func(int) error { return nil })
	defer stranger.Close()
	if err := stranger.Call(t.Context(), "get_info", nil, nil); !errors.Is(err, rpc.ErrLogin) {
		t.Errorf("a wrong login: %v", err)
	}
	r.Close()
	if _, err := ask("/json_rpc", "x"); err == nil {
		t.Error("the relay answers after its end")
	}
	if n := strings.Count(lines.String(), "\n"); n != 5 { // two answers that broke off, and three wrong paths
		t.Errorf("the log has %d lines:\n%s", n, lines.String())
	}
}
