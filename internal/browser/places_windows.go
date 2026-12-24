package browser

import (
	"os"
	"path/filepath"
)

// places are in the order in which the wallet takes a browser: first those that show it without tabs and address bar.
func places() []place {
	var all []place
	for _, p := range []place{
		{chromium, `Google\Chrome\Application\chrome.exe`},
		{chromium, `Chromium\Application\chrome.exe`},
		{firefox, `Mozilla Firefox\firefox.exe`},
		{opera, `Programs\Opera\opera.exe`},
		{opera, `Opera\opera.exe`},
	} {
		for _, name := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if folder := os.Getenv(name); folder != "" {
				all = append(all, place{p.kind, filepath.Join(folder, p.path)})
			}
		}
	}
	return all
}
