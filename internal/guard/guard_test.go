package guard

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test's own file plays the second process and the programs that it runs.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "guard":
			Main()
			return
		case "play":
			play(os.Args[2])
		}
	}
	os.Exit(m.Run())
}

// deathSignal is the signal that this process gets when its parent ends, on systems that have such a thing.
var deathSignal int32

// parts are for one system only. A part calls the function when it has begun.
var parts = map[string]func(begun func()){}

func play(part string) {
	asked := make(chan os.Signal, 10)
	signal.Notify(asked, ending, os.Interrupt)
	begun := func() { // tells run
		if path := os.Getenv("BEGUN"); path != "" {
			_ = os.WriteFile(path, nil, 0o600)
		}
	}
	switch part {
	case "polite":
		fmt.Println("ready", os.Getenv("SECRET"))
		begun()
		<-asked
		time.Sleep(200 * time.Millisecond)
		fmt.Println("stored")
	case "slow":
		begun()
		<-asked
		time.Sleep(700 * time.Millisecond)
	case "stubborn":
		begun()
		for {
			<-asked
		}
	case "failing":
		for i := range 100 {
			fmt.Printf("\x1b[0;31mline %d\x1b[0m\n", i)
		}
		fmt.Fprint(os.Stderr, "the port is taken")
		os.Exit(3)
	case "server": // it listens after a while, stops listening when it is asked to stop, and ends after another while
		say := os.Stdout
		if path := os.Getenv("TOLD"); path != "" { // nobody reads its output when the guard is gone
			say, _ = os.Create(path)
		}
		wait, _ := strconv.Atoi(os.Args[3])
		time.Sleep(time.Duration(wait) * time.Millisecond)
		if len(asked) > 0 {
			fmt.Fprintln(say, "asked too early")
		}
		l, err := net.Listen("tcp4", "127.0.0.1:"+os.Args[4])
		if err != nil {
			os.Exit(9)
		}
		fmt.Fprintln(say, "listens")
		<-asked
		_ = l.Close()
		fmt.Fprintln(say, "stops")
		time.Sleep(500 * time.Millisecond)
		fmt.Fprintf(say, "asked %d times\n", 1+len(asked))
	case "child":
		fmt.Println("death signal", deathSignal)
	case "parent":
		helper := exec.Command(os.Args[0], "play", "stubborn")
		helper.Env = append(os.Environ(), "BEGUN=")
		if err := helper.Start(); err != nil {
			os.Exit(9)
		}
		fmt.Println(helper.Process.Pid)
		if path := os.Getenv("HELPER"); path != "" { // for when nobody reads that
			_ = os.WriteFile(path, []byte(strconv.Itoa(helper.Process.Pid)), 0o600)
		}
		begun()
		<-asked
	default:
		parts[part](begun)
	}
	os.Exit(0)
}

func self(t *testing.T) string {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// guardFor starts a guard whose reports come out of the channel; lost is closed if the guard ends by itself.
func guardFor(t *testing.T) (*Guard, <-chan Report, <-chan struct{}) {
	reports, lost := make(chan Report, 100), make(chan struct{})
	g, err := Start(nil, func(r Report) { reports <- r }, func() { close(lost) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	return g, reports, lost
}

func next(t *testing.T, reports <-chan Report) Report {
	t.Helper()
	select {
	case r := <-reports:
		return r
	case <-time.After(15 * time.Second):
		t.Fatal("no report in 15 seconds")
		return Report{}
	}
}

// run has the guard run a part of play, and returns when that has begun and can be asked to stop.
func run(t *testing.T, g *Guard, reports <-chan Report, part string, p Program) (pid int) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "begun")
	p.Path, p.Args, p.Env = self(t), []string{"play", part}, append(p.Env, "BEGUN="+file)
	_ = g.Run(p)
	r := next(t, reports)
	if r.Name != p.Name || r.Pid == 0 {
		t.Fatalf("%s did not start: %+v", p.Name, r)
	}
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(file); err == nil {
			return r.Pid
		}
		if time.Now().After(end) {
			t.Fatalf("%s does not begin", p.Name)
		}
	}
}

func TestStopsWhenAsked(t *testing.T) {
	g, reports, _ := guardFor(t)
	run(t, g, reports, "polite", Program{Name: "a", Env: []string{"SECRET=word"}, Patience: 10})
	_ = g.Run(Program{Name: "a", Path: self(t), Args: []string{"play", "polite"}, Patience: 10})
	if r := next(t, reports); r.Problem != "it runs already" {
		t.Fatalf("a second one with the same name: %+v", r)
	}
	_ = g.Stop("a")
	_ = g.Stop("a")
	_ = g.Stop("nobody")
	r := next(t, reports)
	if r.Ending == nil || r.Ending.Why != "" || r.Ending.Killed || !slices.Equal(r.Ending.Lines, []string{"ready word", "stored"}) {
		t.Fatalf("it did not end well: %+v %+v", r, r.Ending)
	}
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestWaitsUntilAProgramHasStarted(t *testing.T) {
	g, reports, _ := guardFor(t)
	port := freePort(t)
	_ = g.Run(Program{Name: "a", Path: self(t), Args: []string{"play", "server", "700", strconv.Itoa(port)}, Port: port, Patience: 10})
	next(t, reports)
	_ = g.Stop("a")
	if e := next(t, reports).Ending; e == nil || e.Why != "" || !slices.Equal(e.Lines, []string{"listens", "stops", "asked 1 times"}) {
		t.Fatalf("%+v", e)
	}
}

func TestKillsWhatDoesNotStop(t *testing.T) {
	g, reports, _ := guardFor(t)
	run(t, g, reports, "stubborn", Program{Name: "a", Patience: 1})
	begun := time.Now()
	_ = g.Stop("a")
	r := next(t, reports)
	if took := time.Since(begun); r.Ending == nil || !r.Ending.Killed || r.Ending.Why == "" || took < time.Second || took > 8*time.Second {
		t.Fatalf("after %v: %+v %+v", took, r, r.Ending)
	}
}

func TestSaysWhyAProgramEnded(t *testing.T) {
	g, reports, _ := guardFor(t)
	_ = g.Run(Program{Name: "a", Path: self(t), Args: []string{"play", "failing"}})
	next(t, reports)
	e := next(t, reports).Ending
	if e == nil || !strings.Contains(e.Why, "3") || len(e.Lines) != keptLines || e.Lines[0] != "line 71" || e.Lines[keptLines-1] != "the port is taken" {
		t.Fatalf("%+v", e)
	}
	_ = g.Run(Program{Name: "b", Path: self(t) + "-that-is-not-there"})
	if r := next(t, reports); r.Name != "b" || r.Problem == "" {
		t.Fatalf("a file that is not there: %+v", r)
	}
}

func TestStopsAllInOrder(t *testing.T) {
	g, reports, lost := guardFor(t)
	run(t, g, reports, "polite", Program{Name: "node", Serves: "wallet", Patience: 10})
	run(t, g, reports, "slow", Program{Name: "wallet", Patience: 10})
	g.Close()
	first, second := next(t, reports), next(t, reports)
	if first.Name != "wallet" || second.Name != "node" || first.Ending.Why+second.Ending.Why != "" {
		t.Fatalf("%+v, then %+v", first, second)
	}
	if g.Run(Program{Name: "late", Path: self(t)}) == nil {
		t.Error("a closed guard takes orders")
	}
	select {
	case <-lost:
		t.Error("a closed guard counts as lost")
	default:
	}
}
