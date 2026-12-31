// Command vessel runs, talks to, listens to, serves and packs a vessel (a being in a folder,
// see CONCEPT.md), on the oar as its engine.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/havluma/vessel/internal/runner"
)

const usage = `usage: vessel <command>

` + runner.Usage

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// errUsage marks a mistake in the command line (exit code 2).
var errUsage = errors.New("usage")

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch cmd, rest := args[0], args[1:]; cmd {
	case "run", "talk", "listen", "serve", "pack", "live", "hear", "up", "revive", "end", "wash", "say", "install", "wake", "spawn", "rest", "append", "follow", "mirror", "job":
		if err = runner.Run(cmd, rest); errors.Is(err, runner.ErrUsage) {
			err = fmt.Errorf("%w: %s", errUsage, strings.TrimPrefix(err.Error(), "usage: "))
		}
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		err = fmt.Errorf("%w: unknown command %q", errUsage, cmd)
	}
	var code runner.ExitCode
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, &code): // a job's own exit code
		return int(code)
	case errors.Is(err, errUsage):
		fmt.Fprintf(stderr, "vessel: %s\n\n%s", strings.TrimPrefix(err.Error(), "usage: "), usage)
		return 2
	default:
		fmt.Fprintln(stderr, "vessel:", err)
		return 1
	}
}
