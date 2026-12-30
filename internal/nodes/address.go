// Package nodes deals with the nodes that the wallet can get its blocks from: their addresses, whether one is a node of the
// right network and has all blocks, and handing on to it what Ombre's wallet program asks for.
package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
)

// Place is where an address leads. What may be sent there without https depends on it.
type Place string

const (
	Here     Place = "here"  // this computer: nothing leaves it
	Near     Place = "near"  // the network at home or at work, up to its router
	Onion    Place = "onion" // an onion service: Tor encrypts the whole way, and the name proves that it is the right one
	Internet Place = "internet"
)

// Address is the address of a node, such as https://node.example.org:29749. Everybody on the way can read and change what
// goes without https, so there is no such address for a node on the internet. Ombre's Android wallet has the same rules.
type Address struct {
	Secure bool   // https
	Host   string // a name in small letters or an IP address, the latter without brackets
	Port   int
	Place  Place
}

const httpsPort = 443

// String is the address as the wallet writes it everywhere, so that two of them can be compared.
func (a Address) String() string {
	host := a.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	switch {
	case !a.Secure:
		return "http://" + host + ":" + strconv.Itoa(a.Port)
	case a.Port == httpsPort:
		return "https://" + host
	}
	return "https://" + host + ":" + strconv.Itoa(a.Port)
}

// ParseAddress reads what somebody typed: [http[s]://]host[:port]. Without http or https it is https wherever the other is
// not allowed. Without a port it is that of https, or without https rpcPort, where ombred listens by itself. Errors are
// sentences for that person.
func ParseAddress(typed string, rpcPort int) (Address, error) {
	scheme, rest, found := strings.Cut(strings.TrimSpace(typed), "://")
	if !found {
		scheme, rest = "", scheme
	}
	scheme = strings.ToLower(scheme)
	if scheme != "" && scheme != "http" && scheme != "https" {
		return Address{}, errNoAddress
	}
	rest = strings.TrimSuffix(rest, "/")
	if strings.ContainsAny(rest, `/\?#@`) {
		return Address{}, errors.New("Enter the node's address only, without a path, a name or a password.")
	}
	host, port, place, err := split(rest)
	if err != nil {
		return Address{}, err
	}
	a := Address{Secure: scheme == "https" || scheme == "" && place == Internet, Host: host, Port: port, Place: place}
	switch {
	case !a.Secure && place == Internet:
		return Address{}, errors.New("On the internet, only https is safe. Plain http is for this computer, your own network and onion addresses.")
	case port == 0 && a.Secure:
		a.Port = httpsPort
	case port == 0:
		a.Port = rpcPort
	}
	return a, nil
}

var errNoAddress = errors.New("This is not the address of a node. One looks like https://node.example.org, or 192.168.1.10 in your own network.")

// ParsePeer reads the address of a node as other nodes want it, host[:port], and returns it as ombred takes it. That is not
// the address that wallets ask.
func ParsePeer(typed string) (string, error) {
	host, port, place, err := split(strings.TrimSpace(typed))
	if err != nil || place == Onion || strings.Contains(host, ":") {
		return "", fmt.Errorf("%q is not the address of another node. One looks like node.example.org or 203.0.113.7.", typed)
	}
	if port == 0 {
		return host, nil // ombred knows the usual one
	}
	return host + ":" + strconv.Itoa(port), nil
}

var lookUp = net.DefaultResolver.LookupNetIP // tests have another one, which asks nobody

// FindPeers looks up the names among the addresses of other nodes, which are as ParsePeer returns them. ombred would do that
// too, but it ends if one of them is not found.
func FindPeers(ctx context.Context, peers []string) (found, missing []string) {
	const most = 8 // addresses of one name
	all := make([][]string, len(peers))
	var wait sync.WaitGroup
	for i, peer := range peers {
		host, port, _ := strings.Cut(peer, ":")
		if _, err := netip.ParseAddr(host); err == nil {
			all[i] = []string{peer}
			continue
		}
		wait.Go(func() {
			ips, _ := lookUp(ctx, "ip4", host)
			for _, ip := range ips[:min(len(ips), most)] {
				address := ip.Unmap().String()
				if port != "" {
					address += ":" + port
				}
				all[i] = append(all[i], address)
			}
		})
	}
	wait.Wait()
	for i, peer := range peers {
		if len(all[i]) == 0 {
			missing = append(missing, peer)
		}
		found = append(found, all[i]...)
	}
	return found, missing
}

// ParseProxy reads the address of a SOCKS5 proxy, host[:port]. Nothing encrypts the way to it, so it has to be near.
func ParseProxy(typed string) (string, error) {
	const torPort = 9050
	host, port, place, err := split(strings.TrimSpace(typed))
	switch {
	case err != nil:
		return "", errors.New("This is not the address of a proxy. That of Tor is 127.0.0.1:9050.")
	case place != Here && place != Near:
		return "", errors.New("A proxy has to be on this computer or in your own network: nothing encrypts the way to it.")
	case port == 0:
		port = torPort
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// split takes host[:port] apart; the port is 0 if there is none. An IPv6 address stands in brackets.
func split(text string) (host string, port int, place Place, err error) {
	host, after := text, ""
	if inside, ok := strings.CutPrefix(text, "["); ok {
		host, after, ok = strings.Cut(inside, "]")
		if ip, err := netip.ParseAddr(host); !ok || err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", 0, "", errNoAddress
		}
	} else if at := strings.IndexByte(text, ':'); at >= 0 {
		host, after = text[:at], text[at:]
	}
	if after != "" {
		digits := after[1:]
		port, err = strconv.Atoi(digits)
		if after[0] != ':' || strings.Trim(digits, "0123456789") != "" {
			return "", 0, "", errNoAddress
		}
		if err != nil || port < 1 || port > 65535 {
			return "", 0, "", errors.New("The port has to be a number from 1 to 65535.")
		}
	}
	host = strings.ToLower(host)
	if place, err = placeOf(host); err != nil {
		return "", 0, "", err
	}
	return host, port, place, nil
}

// Endings of names that nobody can register, so they lead to nothing on the internet: .local (RFC 6762), .home.arpa (RFC
// 8375), .internal (reserved by ICANN), and .lan, which many routers use.
var nearEndings = []string{".local", ".home.arpa", ".internal", ".lan"}

// placeOf says where a name or an IP address leads, as far as it tells. What a name server makes of the name has the last
// word: see Client.
func placeOf(host string) (Place, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if place, some := placeOfIP(ip); some {
			return place, nil
		}
		return "", errNoAddress
	}
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	switch {
	case !isName(labels) || len(host) > 253:
		return "", errNoAddress
	case strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x"):
		return "", errNoAddress // old programs read anything like that as an IP address, 0x7f.1 and 2130706433 too
	case last == "onion":
		if len(labels) < 2 || !isOnion(labels[len(labels)-2]) {
			return "", errors.New("This is not an onion address. One has 56 letters and digits before .onion.")
		}
		return Onion, nil
	case host == "localhost":
		return Here, nil
	case len(labels) == 1:
		return Near, nil
	}
	for _, ending := range nearEndings {
		if strings.HasSuffix(host, ending) {
			return Near, nil
		}
	}
	return Internet, nil
}

func isName(labels []string) bool {
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return false
		}
	}
	return true
}

// isOnion knows onion addresses of version 3, the only ones that Tor still has.
func isOnion(label string) bool {
	return len(label) == 56 && strings.Trim(label, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

// placeOfIP says where an IP address is, or that no single computer can have it.
func placeOfIP(ip netip.Addr) (place Place, some bool) {
	ip = ip.Unmap()
	if ip.Is4() {
		if first := ip.As4()[0]; first == 0 || first >= 224 {
			return "", false
		}
	}
	switch {
	case ip.IsLoopback():
		return Here, true
	case ip.IsPrivate(), ip.IsLinkLocalUnicast():
		return Near, true
	case ip.IsUnspecified(), ip.IsMulticast():
		return "", false
	}
	return Internet, true
}
