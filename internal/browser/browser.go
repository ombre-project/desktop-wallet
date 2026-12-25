// Package browser finds an installed Chrome, Chromium, Opera or Firefox, and starts it with a window for the wallet.
//
// The window has a browser profile of its own, in a folder that only this account can look into, made anew at every
// start and removed at the end. So no extension of the person's everyday browser is in it, and nothing stays behind of
// what the page showed. It is a private window besides, which writes down less while it is open. And it reaches one
// address, that of the wallet: everything else goes to a proxy that does not exist, which also ends what browsers send on
// their own.
package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
)

type kind int

const (
	chromium kind = iota // Chrome too. It shows the wallet without tabs and address bar
	opera                // it takes Chromium's options, except the one for such a window
	firefox
)

// Browser is an installed browser.
type Browser struct {
	Path string
	kind kind
	snap string // the name of its Snap package, or ""
}

// place is where to look for a browser: a name, looked up as a shell would, or a path.
type place struct {
	kind kind
	path string
}

// ErrNone says that there is no browser for the wallet.
var ErrNone = errors.New("the wallet shows itself in a browser, and found none: install Google Chrome, Chromium, Firefox or Opera, " +
	"or name one with --browser")

// Find returns the browser that somebody has named, by its name or its path, or else the first one that is installed.
func Find(named string) (Browser, error) {
	if named == "" {
		for _, p := range places() {
			if path, err := exec.LookPath(p.path); err == nil {
				return at(path, p.kind), nil
			}
		}
		return Browser{}, ErrNone
	}
	for _, p := range places() {
		if strings.EqualFold(named, p.kind.String()) {
			if path, err := exec.LookPath(p.path); err == nil {
				return at(path, p.kind), nil
			}
		}
	}
	path, err := exec.LookPath(named)
	if err != nil {
		return Browser{}, fmt.Errorf("there is no browser %s", named)
	}
	k, file := chromium, strings.ToLower(filepath.Base(path))
	for _, other := range []kind{opera, firefox} {
		if strings.Contains(file, other.String()) {
			k = other
		}
	}
	return at(path, k), nil
}

func (k kind) String() string { return [...]string{"chrome", "opera", "firefox"}[k] }

func at(path string, k kind) Browser {
	if full, err := filepath.Abs(path); err == nil {
		path = full
	}
	return Browser{Path: path, kind: k, snap: snapOf(path)}
}

var snapCommand = regexp.MustCompile(`/snap/bin/([a-z0-9][a-z0-9-]*)`)

// snapOf says which Snap package a browser is from. Its command is a link to snap itself, or a script that starts
// another command: Ubuntu's /usr/bin/firefox is one.
func snapOf(path string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	if m := snapCommand.FindStringSubmatch(filepath.ToSlash(path)); m != nil {
		return m[1]
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	start, err := io.ReadAll(io.LimitReader(f, 8<<10))
	if err != nil || !bytes.HasPrefix(start, []byte("#!")) {
		return ""
	}
	if m := snapCommand.FindSubmatch(start); m != nil {
		return string(m[1])
	}
	return ""
}

// Profile is the folder for the browser's profile, for the wallet that has the folder `wallet`. It is in the account's
// folder for caches. A Snap package cannot look into that one, or into any other whose name starts with a dot; it has a
// folder of its own, which is as private.
func (b Browser) Profile(wallet string) (string, error) {
	sum := sha256.Sum256([]byte(wallet))
	name := "window-" + hex.EncodeToString(sum[:6]) // two wallets that run do not share a profile
	if b.snap != "" {
		home, err := os.UserHomeDir()
		return filepath.Join(home, "snap", b.snap, "common", "ombre-wallet-gui", name), err
	}
	caches, err := os.UserCacheDir()
	return filepath.Join(caches, "ombre-wallet-gui", name), err
}

// Prepare makes the profile folder anew, with settings for a window that reaches one address, such as 127.0.0.1:40000.
func (b Browser) Prepare(profile, address string) error {
	if err := os.RemoveAll(profile); err != nil {
		return err
	}
	if err := errors.Join(folder.Private(filepath.Dir(profile)), folder.Private(profile)); err != nil {
		return err
	}
	if b.kind == firefox {
		return folder.Write(filepath.Join(profile, "user.js"), fmt.Appendf(nil, firefoxSettings, address))
	}
	return folder.Write(filepath.Join(profile, "Local State"), []byte(chromiumState))
}

// chromiumState is a file of Chrome's own, with settings for which there is no option. Chrome looks up names over HTTPS if
// the computer's name server can do that. To find that out it asks the server, a few seconds after it has started, and it
// does so past the proxy.
const chromiumState = `{"dns_over_https":{"mode":"off"}}`

// Remove removes the profile folder. The browser has ended, but one of its helpers may still write into it.
func Remove(profile string) error {
	var err error
	for range 20 {
		if err = os.RemoveAll(profile); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return err
}

// nowhere is a proxy that does not exist: port 9 of this computer.
const nowhere = "127.0.0.1:9"

// Args are the options that open the wallet's page, in a window that reaches one address. more is for another window of the
// browser that runs already.
func (b Browser) Args(profile, page, address string, more bool) []string {
	if b.kind == firefox {
		if more {
			return []string{"--profile", profile, "--new-window", page}
		}
		args := []string{"--new-instance", "--profile", profile, page}
		if runtime.GOOS == "windows" {
			// There a launcher starts the browser, and would end at once. The option has to be the last one: where the
			// launcher is not used, Firefox does not know it, and ignores what comes after it.
			args = append(args, "--wait-for-browser")
		}
		return args
	}
	args := []string{
		"--user-data-dir=" + profile,
		"--proxy-server=" + nowhere,
		"--proxy-bypass-list=<-loopback>;" + address,          // without the first part, all of 127.0.0.1 is reached without a proxy
		"--webrtc-ip-handling-policy=disable_non_proxied_udp", // or calls of a page go around the proxy
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-domain-reliability",
		"--disable-default-apps",
		"--disable-sync",
		"--disable-breakpad", // it sends no crash reports
		"--no-pings",
		"--hide-crash-restore-bubble",
		"--password-store=basic", // on Linux it does not ask for the desktop's keyring: nothing is kept
		"--use-mock-keychain",    // nor for the Mac's
		"--do-not-de-elevate",    // on Windows, if the wallet runs as administrator, it would go on outside of the wallet
		"--disable-features=Translate,MediaRouter,OptimizationHints,WebRtcHideLocalIpsWithMdns",
		"--window-size=1000,900",
	}
	if b.kind == opera {
		return append(args, "--private", "--new-window", page)
	}
	return append(args, "--incognito", "--app="+page)
}

// Env is what the browser finds in its environment. A browser that crashes writes down what it had in its memory, which
// can be what somebody has typed. Firefox can be told not to. Chrome can only be told where: in the profile folder, which
// is removed at the end.
func (b Browser) Env(profile string) []string {
	if b.kind == firefox {
		return []string{"MOZ_CRASHREPORTER_DISABLE=1"}
	}
	return []string{"BREAKPAD_DUMP_LOCATION=" + filepath.Join(profile, "crashes")}
}

// Page is the address of a file.
func Page(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") { // C:/...
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}
