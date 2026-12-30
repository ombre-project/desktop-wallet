package account

import "net"

// Only passes on connections from the wallet's own account, where the system says whose they are. All others are closed
// before anything is read of them, and refused is called, by whoever calls Accept.
func Only(l net.Listener, refused func()) net.Listener { return &only{l, refused} }

type only struct {
	net.Listener
	refused func()
}

func (l *only) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if Peer(c) != Foreign {
			return c, nil
		}
		_ = c.Close()
		l.refused()
	}
}
