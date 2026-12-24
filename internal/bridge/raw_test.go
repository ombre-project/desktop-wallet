package bridge

import (
	"bufio"
	"net"
	"strings"
	"time"
)

// raw sends bytes that Go's own client would not send, and returns the first line of the answer.
func raw(t *test, text string) string {
	t.Helper()
	c, err := net.Dial("tcp4", t.b.Address())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	answer, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(answer)
}
