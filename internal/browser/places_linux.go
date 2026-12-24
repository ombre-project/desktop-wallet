package browser

// places are in the order in which the wallet takes a browser: first those that show it without tabs and address bar.
func places() []place {
	return []place{
		{chromium, "google-chrome-stable"},
		{chromium, "google-chrome"},
		{chromium, "chromium"},
		{chromium, "chromium-browser"},
		{firefox, "firefox"},
		{firefox, "firefox-esr"},
		{opera, "opera"},
	}
}
