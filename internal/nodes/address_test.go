package nodes

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

const onion = "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwx.onion"

func TestParseAddress(t *testing.T) {
	for typed, want := range map[string]string{
		"https://node.example.org:29749":     "https://node.example.org:29749 internet",
		"node.example.org":                   "https://node.example.org internet",
		" HTTPS://Node.Example.ORG:443/ ":    "https://node.example.org internet",
		"node.example.org:19749":             "https://node.example.org:19749 internet",
		"203.0.113.7":                        "https://203.0.113.7 internet",
		"100.64.0.1:1":                       "https://100.64.0.1:1 internet",
		"[2001:DB8::1]:29749":                "https://[2001:db8::1]:29749 internet",
		"https://[2001:db8::1]":              "https://[2001:db8::1] internet",
		"127.0.0.1":                          "http://127.0.0.1:29744 here",
		"127.9.9.9:65535":                    "http://127.9.9.9:65535 here",
		"localhost":                          "http://localhost:29744 here",
		"http://localhost:1/":                "http://localhost:1 here",
		"https://localhost":                  "https://localhost here",
		"[::1]:29744":                        "http://[::1]:29744 here",
		"[::ffff:127.0.0.1]":                 "http://[::ffff:127.0.0.1]:29744 here",
		"192.168.1.10":                       "http://192.168.1.10:29744 near",
		"http://10.0.0.1:80":                 "http://10.0.0.1:80 near",
		"172.31.0.1":                         "http://172.31.0.1:29744 near",
		"169.254.3.4":                        "http://169.254.3.4:29744 near",
		"[fd00::5]":                          "http://[fd00::5]:29744 near",
		"[fe80::5]":                          "http://[fe80::5]:29744 near",
		"https://192.168.1.10:29749":         "https://192.168.1.10:29749 near",
		"server":                             "http://server:29744 near",
		"node.local":                         "http://node.local:29744 near",
		"my_node.home.arpa":                  "http://my_node.home.arpa:29744 near",
		"node.lan:8080":                      "http://node.lan:8080 near",
		"node.internal":                      "http://node.internal:29744 near",
		onion:                                "http://" + onion + ":29744 onion",
		"http://www." + onion + ":80":        "http://www." + onion + ":80 onion",
		"https://" + strings.ToUpper(onion):  "https://" + onion + " onion",
		"xn--bcher-kva.example":              "https://xn--bcher-kva.example internet",
		"localhost.example.org":              "https://localhost.example.org internet",
		strings.Repeat("a", 63) + ".example": "https://" + strings.Repeat("a", 63) + ".example internet",
	} {
		got, err := ParseAddress(typed, 29744)
		if err != nil || got.String()+" "+string(got.Place) != want {
			t.Errorf("%q: %v %s, %v", typed, got, got.Place, err)
			continue
		}
		if again, err := ParseAddress(got.String(), 1); err != nil || again != got { // as from the settings, whatever the network
			t.Errorf("%q, read again: %v, %v", got, again, err)
		}
	}
	const noAddress, only = "not the address of a node", "without a path"
	for typed, want := range map[string]string{
		"":                                      noAddress,
		"   ":                                   noAddress,
		"https://":                              noAddress,
		"ftp://node.example.org":                noAddress,
		"javascript://node.example.org":         noAddress,
		"://node.example.org":                   "", // as if there were nothing before it
		"https://node.example.org/json_rpc":     only,
		"https://me:secret@node.example.org":    only,
		"node.example.org?x":                    only,
		"node.example.org#x":                    only,
		`node.example.org\x`:                    only,
		"node example.org":                      noAddress,
		"node.example.org ; rm":                 noAddress,
		"--proxy":                               noAddress,
		"-node.example.org":                     noAddress,
		"node-.example.org":                     noAddress,
		"node..org":                             noAddress,
		"node.example.org.":                     noAddress,
		"bücher.example":                        noAddress,
		"node.exa\u200bmple.org":                noAddress,
		"%6eode.example.org":                    noAddress,
		strings.Repeat("a", 64) + ".example":    noAddress,
		strings.Repeat("abcdefg.", 32) + "de":   noAddress, // 258 characters
		"127.1":                                 noAddress,
		"0x7f.1":                                noAddress,
		"0x7f000001":                            noAddress,
		"2130706433":                            noAddress,
		"192.168.1.256":                         noAddress,
		"192.168.01.1":                          noAddress,
		"node.123":                              noAddress,
		"0.0.0.0":                               noAddress,
		"255.255.255.255":                       noAddress,
		"224.0.0.1":                             noAddress,
		"[::]":                                  noAddress,
		"[ff02::1]":                             noAddress,
		"[fe80::1%eth0]":                        noAddress,
		"[127.0.0.1]":                           noAddress,
		"[::1":                                  noAddress,
		"[::1]29744":                            noAddress,
		"::1":                                   noAddress,
		"2001:db8::1":                           noAddress,
		"node.example.org:":                     "from 1 to 65535",
		"node.example.org:0":                    "from 1 to 65535",
		"node.example.org:65536":                "from 1 to 65535",
		"node.example.org:99999999999999999999": "from 1 to 65535",
		"node.example.org:+80":                  noAddress,
		"node.example.org:80:80":                noAddress,
		"http://node.example.org":               "only https is safe",
		"http://203.0.113.7:29744":              "only https is safe",
		"http://[2001:db8::1]":                  "only https is safe",
		"short.onion":                           "56 letters and digits",
		"onion":                                 "56 letters and digits",
		strings.Replace(onion, "a", "1", 1):     "56 letters and digits",
	} {
		got, err := ParseAddress(typed, 29744)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, %v", typed, got, err)
		}
	}
}

func TestParsePeer(t *testing.T) {
	for typed, want := range map[string]string{
		" Node.Example.org ":     "node.example.org",
		"node.example.org:29743": "node.example.org:29743",
		"203.0.113.7":            "203.0.113.7",
		"127.0.0.1:21000":        "127.0.0.1:21000",
		"server":                 "server",
		"":                       "",
		"--offline":              "",
		"https://node.example":   "",
		"node.example.org/x":     "",
		"[2001:db8::1]:29743":    "",
		onion:                    "",
		"node.example.org:0":     "",
		"a,b":                    "",
	} {
		got, err := ParsePeer(typed)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", typed, got, err)
		}
	}
}

func TestFindPeers(t *testing.T) {
	defer func(before func(context.Context, string, string) ([]netip.Addr, error)) { lookUp = before }(lookUp)
	lookUp = func(_ context.Context, kind, name string) ([]netip.Addr, error) {
		if kind != "ip4" || name != "node.example.org" {
			return nil, errors.New("no such name")
		}
		return []netip.Addr{netip.MustParseAddr("5.6.7.8"), netip.MustParseAddr("::ffff:5.6.7.9")}, nil
	}
	found, missing := FindPeers(t.Context(), []string{"1.2.3.4", "node.example.org:5", "gone.example.org:7", "9.9.9.9:9", "node.example.org", "gone"})
	if got := strings.Join(found, " "); got != "1.2.3.4 5.6.7.8:5 5.6.7.9:5 9.9.9.9:9 5.6.7.8 5.6.7.9" {
		t.Errorf("found: %s", got)
	}
	if got := strings.Join(missing, " "); got != "gone.example.org:7 gone" {
		t.Errorf("missing: %s", got)
	}
	if found, missing := FindPeers(t.Context(), nil); found != nil || missing != nil {
		t.Errorf("%v and %v out of nothing", found, missing)
	}
}

func TestParseProxy(t *testing.T) {
	for typed, want := range map[string]string{
		"127.0.0.1:9050":   "127.0.0.1:9050",
		" localhost ":      "localhost:9050",
		"192.168.1.1:1080": "192.168.1.1:1080",
		"[::1]:9150":       "[::1]:9150",
		"router.lan":       "router.lan:9050",
		"proxy.example":    "",
		"203.0.113.7:9050": "",
		onion:              "",
		"socks5://x":       "",
		"":                 "",
		"127.0.0.1:x":      "",
	} {
		got, err := ParseProxy(typed)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", typed, got, err)
		}
	}
}
