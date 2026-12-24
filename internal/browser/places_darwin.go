package browser

import (
	"os"
	"path/filepath"
)

// places are in the order in which the wallet takes a browser: first those that show it without tabs and address bar.
func places() []place {
	var all []place
	home, _ := os.UserHomeDir()
	for _, p := range []place{
		{chromium, "Google Chrome.app/Contents/MacOS/Google Chrome"},
		{chromium, "Chromium.app/Contents/MacOS/Chromium"},
		{firefox, "Firefox.app/Contents/MacOS/firefox"},
		{opera, "Opera.app/Contents/MacOS/Opera"},
	} {
		all = append(all, place{p.kind, filepath.Join("/Applications", p.path)}, place{p.kind, filepath.Join(home, "Applications", p.path)})
	}
	return all
}
