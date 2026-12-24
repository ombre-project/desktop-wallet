// Package account tells which account of this computer has the other end of a connection. Every account can connect to
// 127.0.0.1, and see there which ports are in use; the wallet deals with its own account only.
//
// Linux says it. On other systems the answer is always Unknown, and only the secrets that both ends know tell who it is.
package account

// Answer to the question whether a socket belongs to the wallet's own account.
type Answer int

const (
	Unknown Answer = iota // this system does not say
	Own
	Foreign
)
