// Ombre's desktop wallet. It runs Ombre's own programs and shows the wallet in a private window of the browser that is
// installed. README.md says how its parts work together.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/app"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/programs"
	"git.code.sf.net/p/ombre/desktop-wallet/ui"
)

const version = "0.1.3"

const usage = `Ombre wallet %s

ombre-wallet-gui [options]

  --network NAME   mainnet (the usual one), testnet or stagenet
  --offline        the wallet and Ombre's programs connect to no other computer
  --folder PATH    where the wallet keeps its files, in place of the usual folder; a test network has its own in it
  --programs PATH  the folder with ombred, ombre-wallet-rpc and ombre-wallet-cli, if it is not the wallet's own
  --browser NAME   chrome, firefox, opera or a path, in place of the first one that is installed
  --version        says which version this is
`

func main() {
	if len(os.Args) == 2 && os.Args[1] == "guard" { // the wallet's second process, which only the wallet starts
		guard.Main()
		return
	}
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	o := app.Options{Version: version, Page: ui.Page(), Say: func(text string) { fmt.Println(text) }}
	options := flag.NewFlagSet("ombre-wallet-gui", flag.ContinueOnError)
	options.SetOutput(new(strings.Builder)) // it is told below
	options.Usage = func() {}
	options.StringVar(&o.Network, "network", "mainnet", "")
	options.BoolVar(&o.Offline, "offline", false, "")
	options.StringVar(&o.Folder, "folder", "", "")
	options.StringVar(&o.Programs, "programs", "", "")
	options.StringVar(&o.Browser, "browser", "", "")
	says := options.Bool("version", false, "")
	err := options.Parse(args)
	if err == nil && options.NArg() > 0 {
		err = fmt.Errorf("%q is not an option", options.Arg(0))
	}
	if err == nil && !slices.Contains(programs.Networks, o.Network) {
		err = fmt.Errorf("there is no network %q", o.Network)
	}
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Printf(usage, version)
		return 0
	case err != nil:
		fmt.Fprintf(os.Stderr, "%v\n\n"+usage, err, version)
		return 2
	case *says:
		fmt.Printf("Ombre wallet %s\n", version)
		return 0
	}
	return app.Run(o)
}
