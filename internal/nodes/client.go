package nodes

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// limit is how many bytes a node's answer to a call may have. Those to the check of a node are far shorter.
const limit = 1 << 20

// Client sends requests to a node that the wallet does not run itself. With https, the node has to have a certificate that
// the system trusts, for this address. The wallet program could not ask for that: it takes every certificate, and even
// goes on without https, unless it gets a file with those that it is to trust.
type Client struct {
	address Address
	proxied bool
	http    *http.Client
}

// Errors of the wallet's own, before anything is sent.
var (
	errAway  = errors.New("the name leads to an address on the internet")
	errProxy = &Trouble{Text: "An onion address needs Tor: name its proxy below."}
)

// NewClient makes a client for a node. Nodes that are not near are asked through proxy, unless that is "". The proxy gets the
// name of the node, and no name server hears about it.
func NewClient(address Address, proxy string) *Client {
	near := address.Place == Here || address.Place == Near
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	c := &Client{address: address, proxied: proxy != "" && !near}
	if near || c.proxied {
		// Names of the own network have to lead into it, whatever a name server says: plain http never leaves it.
		dialer.ControlContext = func(_ context.Context, _, to string, _ syscall.RawConn) error {
			at, err := netip.ParseAddrPort(to)
			if err != nil {
				return err
			}
			if place, _ := placeOfIP(at.Addr().WithZone("")); place != Here && (place != Near || address.Place == Here) {
				return errAway
			}
			return nil
		}
	}
	transport := &http.Transport{ // no proxy but the one that the person names: not those of the environment either
		DialContext:            dialer.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    30 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		MaxIdleConnsPerHost:    2,
		MaxResponseHeaderBytes: 64 << 10,
		DisableCompression:     true, // the relay hands answers on as they are
	}
	if c.proxied {
		transport.Proxy = http.ProxyURL(&url.URL{Scheme: "socks5h", Host: proxy})
	}
	c.http = &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

// Patience is how long the node may take to say how far it is. Tor takes longer.
func (c *Client) Patience() time.Duration {
	if c.proxied {
		return time.Minute
	}
	return 20 * time.Second
}

// Close closes the connections that wait for the next request.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Call calls a method of the node over JSON-RPC (Caller).
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	return rpc.Call(ctx, c, limit, method, params, result)
}

// Send sends a request to the node (rpc.Sender). Nothing makes it send one a second time that may have arrived.
func (c *Client) Send(ctx context.Context, path, kind string, body []byte, take func(*http.Response) error) error {
	if c.address.Place == Onion && !c.proxied {
		return errProxy
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address.String()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", kind)
	r.Header.Set("User-Agent", "") // the node need not know what asks it
	answer, err := c.http.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &Trouble{Text: c.why(err), Cause: err}
	}
	defer answer.Body.Close()
	switch status := fmt.Errorf("status %d", answer.StatusCode); {
	case answer.StatusCode == http.StatusOK:
		return take(answer)
	case answer.StatusCode == http.StatusUnauthorized:
		return &Trouble{Text: "This node wants a user name and a password. The wallet has no place for them.", Cause: status}
	case answer.StatusCode >= 500:
		return &Trouble{Text: "There is a server, but the node behind it does not answer.", Cause: status}
	default:
		return &Trouble{Text: noNode, Cause: status}
	}
}

// why finds the sentence for a request that got no answer.
func (c *Client) why(err error) string {
	var (
		certificate *tls.CertificateVerificationError
		record      tls.RecordHeaderError
		name        *net.DNSError
		network     *net.OpError
		timeout     interface{ Timeout() bool }
	)
	switch {
	case errors.Is(err, errAway) && c.proxied:
		return "The proxy should be in your own network, but its name leads into the internet."
	case errors.Is(err, errAway):
		return "This name should belong to your own network, but it leads into the internet."
	case errors.As(err, &network) && network.Op == "proxyconnect":
		return "The proxy does not answer. Does Tor run?"
	case errors.As(err, &network) && strings.HasPrefix(network.Op, "socks") && !strings.HasPrefix(network.Err.Error(), "unknown error "):
		// With those two words Go begins what a proxy says that cannot reach the node. This is another trouble.
		return "What answers at the address of the proxy is no SOCKS5 proxy. That of Tor is 127.0.0.1:9050."
	case errors.As(err, &certificate):
		return "Its certificate is not valid for this address. This can be a wrong node, or somebody in between."
	case errors.As(err, &record), errors.Is(err, http.ErrSchemeMismatch):
		return "Something answers there, but without https."
	case errors.As(err, &name) && name.IsNotFound:
		return "Nobody knows this name. Is it spelled right, and is this computer online?"
	case errors.As(err, &name):
		return "The name cannot be looked up. Is this computer online?"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "There was no answer in time."
	}
	return "Nothing answers there."
}
