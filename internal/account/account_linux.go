package account

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const (
	sockets   = "/proc/net/tcp"
	listening = "0A"
)

// Peer says whose the other end of a connection on 127.0.0.1 is. It is somebody else's if it cannot be found: whoever is
// there has gone already.
func Peer(c net.Conn) Answer {
	here, one := address(c.LocalAddr())
	there, two := address(c.RemoteAddr())
	if !one || !two {
		return Foreign
	}
	return whose(func(local, remote, _ string) bool { return local == there && remote == here })
}

// Listener says whose the program is that listens on a port of 127.0.0.1.
func Listener(port int) Answer {
	at := entry(netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port)))
	return whose(func(local, _, state string) bool { return local == at && state == listening })
}

func whose(is func(local, remote, state string) bool) Answer {
	table, err := os.Open(sockets)
	if err != nil {
		return Unknown
	}
	defer table.Close()
	if owner(table, is) == os.Getuid() {
		return Own
	}
	return Foreign
}

// owner finds a socket in the kernel's table and returns the user ID of its owner, or -1.
func owner(table io.Reader, is func(local, remote, state string) bool) int {
	for lines := bufio.NewScanner(table); lines.Scan(); {
		// number, local address, remote address, state, queues, timer, retransmits, user ID, ...
		if f := strings.Fields(lines.Text()); len(f) > 7 && is(f[1], f[2], f[3]) {
			if id, err := strconv.Atoi(f[7]); err == nil {
				return id
			}
		}
	}
	return -1
}

func address(a net.Addr) (string, bool) {
	at, err := netip.ParseAddrPort(a.String())
	if err != nil || !at.Addr().Is4() {
		return "", false
	}
	return entry(at), true
}

// entry is an address as the table writes it: 127.0.0.1:80 is 0100007F:0050 on processors that put the low byte first.
func entry(at netip.AddrPort) string {
	four := at.Addr().As4()
	return fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32(four[:]), at.Port())
}
