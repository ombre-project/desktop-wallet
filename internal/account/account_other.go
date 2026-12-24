//go:build !linux

package account

import "net"

// Peer says whose the other end of a connection on 127.0.0.1 is.
func Peer(net.Conn) Answer { return Unknown }

// Listener says whose the program is that listens on a port of 127.0.0.1.
func Listener(int) Answer { return Unknown }
