package account

import (
	"net"
	"net/netip"
	"strings"
	"testing"
)

// Made of real lines: account 1000 listens on port 40000 and has a connection from 1001 there, and one that it closed.
const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:9C40 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 90001 1 0000000000000000 100 0 0 10 0
   1: 0100007F:9C40 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 90002 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:C350 0100007F:9C40 01 00000000:00000000 00:00000000 00000000  1001        0 90003 1 0000000000000000 20 4 30 10 -1
   3: 0100007F:C351 0100007F:9C40 06 00000000:00000000 03:00000F9A 00000000     0        0 0 3 0000000000000000
   4: 0100007F:C352 0100007F:9C40 01 00000000:0000
`

func TestOwner(t *testing.T) {
	at := func(port uint16) string { return entry(netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port)) }
	if at(40000) != "0100007F:9C40" {
		t.Skipf("a processor that puts the high byte first: %s", at(40000))
	}
	for port, want := range map[uint16]int{50000: 1001, 50001: 0, 50002: -1, 50003: -1} {
		is := func(local, remote, _ string) bool { return local == at(port) && remote == at(40000) }
		if got := owner(strings.NewReader(table), is); got != want {
			t.Errorf("the connection from port %d belongs to %d, not %d", port, want, got)
		}
	}
	is := func(local, _, state string) bool { return local == at(40000) && state == listening }
	if got := owner(strings.NewReader(table), is); got != 1000 {
		t.Errorf("the listener belongs to 1000, not %d", got)
	}
}

func TestOwnSockets(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if a := Listener(l.Addr().(*net.TCPAddr).Port); a != Own {
		t.Errorf("this test's own listener: %v", a)
	}
	if a := Listener(1); a != Foreign {
		t.Errorf("a port where nobody listens: %v", a)
	}
	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if a := Peer(s); a != Own {
		t.Errorf("this test's own connection: %v", a)
	}
}
