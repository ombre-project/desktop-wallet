package rpc

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"net/http"
)

// Door is the other side of a login: a server of the wallet's own lets in only who knows it. Ombre's wallet program does,
// from its configuration file (Config in package programs).
type Door struct {
	login Login
	nonce string
}

const realm = "ombre-wallet"

// NewDoor makes a door for those who know a login.
func NewDoor(login Login) *Door { return &Door{login, rand.Text()} }

// Admits says whether a request shows that who sends it knows the login. One that does not is answered, with the challenge
// that it takes for the next try.
func (d *Door) Admits(w http.ResponseWriter, r *http.Request) bool {
	given := read(r.Header.Get("Authorization"))
	want := proof(d.login.password, r.RequestURI, realm, d.nonce, given["nc"], given["cnonce"])
	if r.Method == http.MethodPost && subtle.ConstantTimeCompare([]byte(given["response"]), []byte(want)) == 1 {
		return true
	}
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest qop="auth",algorithm=MD5,realm="%s",nonce="%s",stale=false`, realm, d.nonce))
	w.WriteHeader(http.StatusUnauthorized)
	return false
}
