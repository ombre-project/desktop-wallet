// Package rpc calls Ombre's programs over HTTP on 127.0.0.1, with the login (HTTP digest) that the wallet gave them when
// it started them.
//
// Their servers tie a login to its connection: a challenge holds for the connection that it came over, and there every
// further request must carry the next number. So a Client keeps one connection of its own and sends one request at a time.
package rpc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	// Path is where Ombre's programs, and nodes of others, take calls over JSON-RPC.
	Path = "/json_rpc"

	limit = 64 << 20 // bytes of an answer to a call
	user  = "ombre"
)

// Login is what a program and the wallet know, and nobody else.
type Login struct{ password string }

// NewLogin makes up a login.
func NewLogin() Login {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails: Go ends the program instead
	return Login{hex.EncodeToString(b)}
}

// String is the login as Ombre's programs take it, name:password.
func (l Login) String() string { return user + ":" + l.password }

// Problem is an answer that says why the program did not do what it was asked to.
type Problem struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (p *Problem) Error() string { return p.Message }

// ErrLogin says that whoever listens does not take the login.
var ErrLogin = errors.New("the program does not accept the wallet's login")

// Sender sends a request to one server. If the answer has the status 200, take gets it to read. kind is the content type of
// body.
type Sender interface {
	Send(ctx context.Context, path, kind string, body []byte, take func(*http.Response) error) error
}

// Call calls a method over JSON-RPC and reads its result into result, which may be nil. ctx says how long it may take, and
// most how many bytes the answer may have.
func Call(ctx context.Context, s Sender, most int64, method string, params, result any) error {
	if params == nil {
		params = struct{}{}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
	if err != nil {
		return err
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *Problem        `json:"error"`
	}
	err = s.Send(ctx, Path, "application/json", body, func(got *http.Response) error {
		data, err := io.ReadAll(io.LimitReader(got.Body, most+1))
		if err != nil {
			return err
		}
		if int64(len(data)) > most {
			return fmt.Errorf("%s: %w: it is too long", method, ErrAnswer)
		}
		if err := json.Unmarshal(data, &answer); err != nil {
			return fmt.Errorf("%s: %w: %w", method, ErrAnswer, err)
		}
		return nil
	})
	switch {
	case err != nil:
		return err
	case answer.Error != nil:
		return answer.Error
	case result == nil:
		return nil
	}
	if err := json.Unmarshal(answer.Result, result); err != nil {
		return fmt.Errorf("%s: %w: %w", method, ErrAnswer, err)
	}
	return nil
}

// ErrAnswer says that an answer is not one to a call over JSON-RPC.
var ErrAnswer = errors.New("the answer cannot be read")

// Client calls one program.
type Client struct {
	port  int
	login Login
	trust func(port int) error // whether the listener is who it should be; asked before every new connection

	mu      sync.Mutex
	conn    net.Conn
	in      *bufio.Reader
	realm   string
	nonce   string // "" until the server has given one for this connection
	counter int    // of the requests with this nonce
}

// New makes a client for the program that listens on a port of 127.0.0.1.
func New(port int, login Login, trust func(port int) error) *Client {
	return &Client{port: port, login: login, trust: trust}
}

// Close closes the connection. Another call opens one again.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drop()
}

func (c *Client) drop() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.conn, c.nonce, c.counter = nil, "", 0
}

// Call calls a method and reads its result into result, which may be nil. ctx says how long it may take.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	return Call(ctx, c, limit, method, params, result)
}

// Send sends a request (Sender).
func (c *Client) Send(ctx context.Context, path, kind string, body []byte, take func(*http.Response) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.post(ctx, path, kind, body, take)
	if err != nil {
		c.drop()
	}
	return err
}

// post sends a request, and again with the login after a challenge. Nothing else makes it send a request twice: a payment
// that got no answer may have been made.
func (c *Client) post(ctx context.Context, path, kind string, body []byte, take func(*http.Response) error) error {
	if c.conn != nil && c.isClosed() {
		c.drop()
	}
	if c.conn == nil {
		if err := c.dial(ctx); err != nil {
			return err
		}
	}
	conn := c.conn
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) }) // long ago: it ends at once
	defer stop()
	for {
		answer, err := c.exchange(path, kind, body)
		if err == nil && answer.StatusCode == http.StatusOK {
			err = take(answer)
		}
		if err == nil { // what is left of the answer stands before the next one
			_, err = io.Copy(io.Discard, answer.Body)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return err
		case answer.StatusCode == http.StatusOK:
			return nil
		case answer.StatusCode != http.StatusUnauthorized:
			return fmt.Errorf("the program answers with status %d", answer.StatusCode)
		case !c.challenged(answer.Header.Values("Www-Authenticate")):
			return ErrLogin
		}
	}
}

// isClosed says whether the server has closed the connection since the last call, as it does after a while.
func (c *Client) isClosed() bool {
	_ = c.conn.SetReadDeadline(time.Now().Add(time.Millisecond))
	_, err := c.in.Peek(1)
	return !errors.Is(err, os.ErrDeadlineExceeded) || c.conn.SetReadDeadline(time.Time{}) != nil
}

func (c *Client) dial(ctx context.Context) error {
	if err := c.trust(c.port); err != nil {
		return err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(c.port)))
	if err != nil {
		return err
	}
	c.conn, c.in = conn, bufio.NewReader(conn)
	return nil
}

func (c *Client) exchange(path, kind string, body []byte) (*http.Response, error) {
	r, err := http.NewRequest(http.MethodPost, "http://"+c.conn.RemoteAddr().String()+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", kind)
	if c.nonce != "" {
		c.counter++
		r.Header.Set("Authorization", authorization(c.login.password, path, c.realm, c.nonce, c.counter, rand.Text()))
	}
	if err := r.Write(c.conn); err != nil {
		return nil, err
	}
	answer, err := http.ReadResponse(c.in, r)
	if err != nil {
		return nil, fmt.Errorf("the program gave no answer: %w", err)
	}
	return answer, nil
}

var parts = regexp.MustCompile(`(\w+)="?([^",]*)"?`)

// read takes the parts of a digest header, such as nonce="abc", qop=auth.
func read(header string) map[string]string {
	found := map[string]string{}
	for _, part := range parts.FindAllStringSubmatch(header, -1) {
		found[part[1]] = part[2]
	}
	return found
}

// challenged takes what the login is computed with from the server's answer. It returns false if there is nothing to
// take, or if the server refuses the very first answer to its own challenge: then the login is wrong.
func (c *Client) challenged(lines []string) bool {
	if c.counter == 1 {
		return false
	}
	for _, line := range lines {
		if found := read(line); found["algorithm"] == "MD5" && found["qop"] == "auth" && found["nonce"] != "" {
			c.realm, c.nonce, c.counter = found["realm"], found["nonce"], 0
			return true
		}
	}
	return false
}

// authorization computes the answer to a digest challenge.
func authorization(password, path, realm, nonce string, counter int, own string) string {
	number := fmt.Sprintf("%08x", counter)
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=MD5, qop=auth, nc=%s, `+
		`cnonce="%s", response="%s"`, user, realm, nonce, path, number, own, proof(password, path, realm, nonce, number, own))
}

// proof shows that somebody knows the password (RFC 2617, algorithm MD5, qop "auth").
func proof(password, path, realm, nonce, number, own string) string {
	hash := func(text string) string {
		sum := md5.Sum([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	return hash(hash(user+":"+realm+":"+password) + ":" + nonce + ":" + number + ":" + own + ":auth:" +
		hash(http.MethodPost+":"+path))
}
