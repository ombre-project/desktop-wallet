package browser

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// install makes files that can be run, and has the shell's path name their folder only.
func install(t *testing.T, files map[string]string) string {
	folder := t.TempDir()
	for name, text := range files {
		path := filepath.Join(folder, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", folder)
	return folder
}

func TestFind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere browsers have fixed places")
	}
	folder := install(t, map[string]string{"firefox": "", "opera": "", "chromium": "", "my-opera-beta": ""})
	for named, want := range map[string]string{
		"":                                "chromium chrome",
		"chrome":                          "chromium chrome",
		"Firefox":                         "firefox firefox",
		"opera":                           "opera opera",
		"my-opera-beta":                   "my-opera-beta opera",
		filepath.Join(folder, "chromium"): "chromium chrome",
	} {
		b, err := Find(named)
		if got := filepath.Base(b.Path) + " " + b.kind.String(); err != nil || got != want || !filepath.IsAbs(b.Path) {
			t.Errorf("%q: %q at %s, %v", named, got, b.Path, err)
		}
	}
	if _, err := Find("netscape"); err == nil {
		t.Error("a browser that is not there is found")
	}
	install(t, nil)
	if _, err := Find(""); !errors.Is(err, ErrNone) {
		t.Errorf("without any browser: %v", err)
	}
}

func TestSnap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Snap packages are for Linux")
	}
	// the start of /usr/bin/firefox in Ubuntu's package 1:1snap1-0ubuntu5, and of the one that Mozilla's package has
	folder := install(t, map[string]string{
		"firefox":           "#!/bin/sh\nif ! [ -x /snap/bin/firefox ]; then\n    echo \"\" >&2\nfi\nexec /snap/bin/firefox \"$@\"\n",
		"chromium-browser":  "#!/bin/sh\nexec /snap/bin/chromium \"$@\"\n",
		"firefox-esr":       "#!/bin/sh\nexec /usr/lib/firefox-esr/firefox-esr \"$@\"\n",
		"google-chrome":     "\x7fELF /snap/bin/no",
		"snap/bin/chromium": "",
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	for file, want := range map[string]string{
		"firefox":           "snap/firefox/common/ombre-wallet-gui",
		"chromium-browser":  "snap/chromium/common/ombre-wallet-gui",
		"snap/bin/chromium": "snap/chromium/common/ombre-wallet-gui",
		"firefox-esr":       ".cache/ombre-wallet-gui",
		"google-chrome":     ".cache/ombre-wallet-gui",
	} {
		b, err := Find(filepath.Join(folder, file))
		if err != nil {
			t.Fatal(err)
		}
		profile, err := b.Profile("/wallet")
		if got, _ := filepath.Rel(home, filepath.Dir(profile)); err != nil || got != want {
			t.Errorf("%s: the profile is in %s, %v", file, got, err)
		}
		if other, _ := b.Profile("/another"); other == profile {
			t.Errorf("%s: two wallets share the profile %s", file, profile)
		}
		if b.snap != "" && strings.Contains(strings.TrimPrefix(profile, home), "/.") {
			t.Errorf("%s: a Snap package cannot look into %s", file, profile)
		}
	}
}

func TestPrepare(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "cache", "window")
	for _, k := range []kind{firefox, chromium, opera} {
		b := Browser{Path: "/browser", kind: k}
		if err := b.Prepare(profile, "127.0.0.1:40000"); err != nil {
			t.Fatal(err)
		}
		want := map[kind]struct{ file, line string }{
			firefox:  {"user.js", "\nuser_pref(\"network.proxy.no_proxies_on\", \"127.0.0.1:40000\");\n"},
			chromium: {"Local State", `{"dns_over_https":{"mode":"off"}}`},
			opera:    {"Local State", `{"dns_over_https":{"mode":"off"}}`},
		}[k]
		if files, err := os.ReadDir(profile); err != nil || len(files) != 1 || files[0].Name() != want.file {
			t.Errorf("%v: a new profile holds %v, %v", k, files, err)
		}
		if settings, err := os.ReadFile(filepath.Join(profile, want.file)); err != nil || !strings.Contains(string(settings), want.line) {
			t.Errorf("%v: %v, %s", k, err, settings)
		}
		if err := os.WriteFile(filepath.Join(profile, "left"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Remove(profile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(profile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the profile is still there: %v", err)
	}
}

func TestArgs(t *testing.T) {
	page := Page("/home/a b/#1/launch.html")
	if page != "file:///home/a%20b/%231/launch.html" {
		t.Errorf("the page's address is %s", page)
	}
	for _, k := range []kind{chromium, opera, firefox} {
		args := Browser{kind: k}.Args("/profile", page, "127.0.0.1:40000", false)
		if k == firefox {
			end := []string{page}
			if runtime.GOOS == "windows" {
				end = append(end, "--wait-for-browser") // before the page, it could make Firefox ignore that
			}
			if !slices.Contains(args, "--new-instance") || !slices.Equal(args[len(args)-len(end):], end) {
				t.Errorf("%v: %v", k, args)
			}
			continue
		}
		last, wanted := args[len(args)-1], page
		if k == chromium {
			wanted = "--app=" + page
		}
		if last != wanted || !slices.Contains(args, "--do-not-de-elevate") || !slices.Contains(args, "--use-mock-keychain") ||
			!slices.Contains(args, "--user-data-dir=/profile") || !slices.Contains(args, "--proxy-server="+nowhere) ||
			!slices.Contains(args, "--proxy-bypass-list=<-loopback>;127.0.0.1:40000") {
			t.Errorf("%v: %v", k, args)
		}
	}
	for line := range strings.Lines(firefoxSettings) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "//") &&
			(!strings.HasPrefix(line, `user_pref("`) || !strings.HasSuffix(line, ");")) {
			t.Errorf("not a setting: %s", line)
		}
	}
}

func TestCrashesStayInTheProfile(t *testing.T) {
	for k, want := range map[kind]string{
		chromium: "BREAKPAD_DUMP_LOCATION=" + filepath.Join("/profile", "crashes"),
		opera:    "BREAKPAD_DUMP_LOCATION=" + filepath.Join("/profile", "crashes"),
		firefox:  "MOZ_CRASHREPORTER_DISABLE=1",
	} {
		if env := (Browser{kind: k}).Env("/profile"); !slices.Equal(env, []string{want}) {
			t.Errorf("%v: %v", k, env)
		}
	}
}
