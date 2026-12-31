// Command fardluma is the fardluma vessel's own program: it registers the open kind "pages" (the
// journey's pages, package fardluma) and then serves the vessel as `vessel serve` does, with the
// same frame (package open) and the same model settings:
//
//	fardluma [serve] [--model m] [--cert f --key f] [--addr a] <dir>
//
// `vessel pack examples/fardluma --runner examples/fardluma/cmd/fardluma` builds it as the
// image's runner, started as `/runner serve /vessel`.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/havluma/vessel/examples/fardluma"
	"github.com/havluma/vessel/internal/runner"
	"github.com/havluma/vessel/open"
)

func main() {
	open.Register("pages", fardluma.Kind())
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	if err := runner.Run("serve", args); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "fardluma:", err)
		os.Exit(1)
	}
}
