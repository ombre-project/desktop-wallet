// Package rpc calls Ombre's programs over their JSON-RPC on 127.0.0.1, with the login (HTTP digest) that the wallet gave
// them when it started them.
//
// Their servers tie a login to its connection: a challenge holds for the connection that it came over, and there every
// further request must carry the next number. So a Client keeps one connection of its own and sends one call at a time.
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
	path  = "/json_rpc"
	limit = 64 << 20 // bytes of an answer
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
	if params == nil {
		params = struct{}{}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "0", "method": method, "params": params})
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := c.post(ctx, body)
	if err != nil {
		c.drop()
		return err
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *Problem        `json:"error"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return fmt.Errorf("%s: the answer cannot be read: %w", method, err)
	}
	if answer.Error != nil {
		return answer.Error
	}
	if result == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, result)
}

// post sends a request, and again with the login after a challenge. Nothing else makes it send a request twice: a payment
// that got no answer may have been made.
func (c *Client) post(ctx context.Context, body []byte) ([]byte, error) {
	if c.conn != nil && c.isClosed() {
		c.drop()
	}
	if c.conn == nil {
		if err := c.dial(ctx); err != nil {
			return nil, err
		}
	}
	conn := c.conn
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) }) // long ago: it ends at once
	defer stop()
	for {
		status, challenges, data, err := c.exchange(body)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err != nil:
			return nil, err
		case status == http.StatusOK:
			return data, nil
		case status != http.StatusUnauthorized:
			return nil, fmt.Errorf("the program answers with status %d", status)
		case !c.challenged(challenges):
			return nil, ErrLogin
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

func (c *Client) exchange(body []byte) (status int, challenges []string, data []byte, err error) {
	r, err := http.NewRequest(http.MethodPost, "http://"+c.conn.RemoteAddr().String()+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	if c.nonce != "" {
		c.counter++
		r.Header.Set("Authorization", authorization(c.login.password, c.realm, c.nonce, c.counter, rand.Text()))
	}
	if err := r.Write(c.conn); err != nil {
		return 0, nil, nil, err
	}
	answer, err := http.ReadResponse(c.in, r)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("the program gave no answer: %w", err)
	}
	defer answer.Body.Close()
	data, err = io.ReadAll(io.LimitReader(answer.Body, limit+1))
	if err == nil && len(data) > limit {
		err = errors.New("the answer is too long")
	}
	return answer.StatusCode, answer.Header.Values("Www-Authenticate"), data, err
}

var parts = regexp.MustCompile(`(\w+)="?([^",]*)"?`)

// challenged takes what the login is computed with from the server's answer. It returns false if there is nothing to
// take, or if the server refuses the very first answer to its own challenge: then the login is wrong.
func (c *Client) challenged(lines []string) bool {
	if c.counter == 1 {
		return false
	}
	for _, line := range lines {
		found := map[string]string{}
		for _, part := range parts.FindAllStringSubmatch(line, -1) {
			found[part[1]] = part[2]
		}
		if found["algorithm"] == "MD5" && found["qop"] == "auth" && found["nonce"] != "" {
			c.realm, c.nonce, c.counter = found["realm"], found["nonce"], 0
			return true
		}
	}
	return false
}

// authorization computes the answer to a digest challenge (RFC 2617, algorithm MD5, qop "auth").
func authorization(password, realm, nonce string, counter int, own string) string {
	hash := func(text string) string {
		sum := md5.Sum([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	number := fmt.Sprintf("%08x", counter)
	response := hash(hash(user+":"+realm+":"+password) + ":" + nonce + ":" + number + ":" + own + ":auth:" +
		hash(http.MethodPost+":"+path))
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=MD5, qop=auth, nc=%s, `+
		`cnonce="%s", response="%s"`, user, realm, nonce, path, number, own, response)
}
