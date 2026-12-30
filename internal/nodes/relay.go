package nodes

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/account"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// Relay is the only node that Ombre's wallet program knows: a server on a port of 127.0.0.1 that hands its requests on to
// the node in use, and the answers back. So the wallet program connects to nobody else, the certificate of a node is
// checked by the system's rules, and another node can be used without the wallet program noticing.
type Relay struct {
	log      *log.Logger
	listener net.Listener
	server   *http.Server
	door     *rpc.Door
	failed   func(rpc.Sender)

	mu   sync.Mutex
	node rpc.Sender // or nil
	told int        // lines of the log
}

const (
	longestAsk = 64 << 20 // bytes of a request
	mostToTell = 200      // failures that the log takes in one run
)

// paths are what the wallet program asks a node for (src/wallet/wallet2.cpp, node_rpc_proxy.cpp and wallet_rpc_server.cpp in
// Ombre's source), without those for mining and for paying a node.
var paths = []string{
	rpc.Path,
	"/get_outs.bin",
	"/get_output_distribution.bin",
	"/get_transaction_pool_hashes.bin",
	"/getblocks.bin",
	"/getblocks_by_height.bin",
	"/gethashes.bin",
	"/getheight",
	"/gettransactions",
	"/is_key_image_spent",
	"/sendrawtransaction",
}

// NewRelay makes a relay that listens, for the program that knows a login. It answers from Serve on. failed is called when
// a node gave no answer.
func NewRelay(login rpc.Login, failed func(rpc.Sender), logger *log.Logger) (*Relay, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &Relay{log: logger, door: rpc.NewDoor(login), failed: failed}
	r.listener = account.Only(l, func() { r.tell("refused a connection from another account to the wallet program's node") })
	r.server = &http.Server{
		Handler:           http.HandlerFunc(r.answer),
		ReadHeaderTimeout: 10 * time.Second, // of a request that has begun
		IdleTimeout:       time.Hour,        // the wallet program keeps its connection from one request to the next
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	return r, nil
}

// Serve answers until Close.
func (r *Relay) Serve() { _ = r.server.Serve(r.listener) }

// Close ends all connections.
func (r *Relay) Close() { _ = r.server.Close() }

// Port is where it listens.
func (r *Relay) Port() int { return r.listener.Addr().(*net.TCPAddr).Port }

// Use has it ask another node from the next request on; nil for none.
func (r *Relay) Use(node rpc.Sender) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.node = node
}

func (r *Relay) tell(format string, values ...any) {
	r.mu.Lock()
	r.told++
	count := r.told
	r.mu.Unlock()
	if count <= mostToTell {
		r.log.Printf(format, values...)
	}
	if count == mostToTell {
		r.log.Printf("further lines like this are left out")
	}
}

func (r *Relay) answer(w http.ResponseWriter, ask *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, ask.Body, longestAsk)) // also of one that is refused: the next one follows it
	if err != nil {
		http.Error(w, "the request cannot be read", http.StatusBadRequest)
		return
	}
	if !r.door.Admits(w, ask) {
		return
	}
	if !slices.Contains(paths, ask.URL.Path) {
		r.tell("the wallet program asked for %.60q, which no node gets to see", ask.URL.Path)
		http.Error(w, "the wallet hands this on to no node", http.StatusForbidden)
		return
	}
	r.mu.Lock()
	node := r.node
	r.mu.Unlock()
	if node == nil {
		http.Error(w, "the wallet has no node", http.StatusServiceUnavailable)
		return
	}
	begun := false
	err = node.Send(ask.Context(), ask.URL.Path, ask.Header.Get("Content-Type"), body, func(got *http.Response) error {
		begun = true
		w.Header().Set("Content-Type", "application/octet-stream")
		if got.ContentLength >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(got.ContentLength, 10))
		}
		_, err := io.Copy(w, got.Body)
		return err
	})
	if err == nil {
		return
	}
	if ask.Context().Err() == nil && !errors.Is(err, context.Canceled) { // the wallet program still waits
		r.tell("a node did not answer %s: %s", ask.URL.Path, Brief(err))
		r.failed(node)
	}
	if begun {
		panic(http.ErrAbortHandler) // the connection ends, so nobody takes a part of the answer for all of it
	}
	http.Error(w, "the node does not answer", http.StatusBadGateway)
}
