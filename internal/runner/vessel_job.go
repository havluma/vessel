package runner

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// ExitCode is an error that ends the command with that code (a job's own).
type ExitCode int

func (c ExitCode) Error() string { return fmt.Sprintf("exit code %d", int(c)) }

// job is `vessel job <dir>`: it runs the job in <vessel>/run/jobs/<id>; when the job went
// on away from the turn, its result comes to the vessel's inbox as news.
func (a *app) job(args []string) error {
	if len(args) != 1 {
		return usageError{"usage: vessel job <dir>"}
	}
	j, end, away, err := oar.RunJob(args[0])
	if err != nil {
		return err
	}
	if away {
		dir := filepath.Dir(filepath.Dir(filepath.Dir(args[0])))
		lines := strings.Split(strings.TrimSpace(oar.JobOutput(args[0])), "\n")
		if len(lines) > 40 {
			lines = lines[len(lines)-40:]
		}
		news := fmt.Sprintf("[job %s %s] %s\n%s", j.ID, end.Words(), j.About, strings.Join(lines, "\n"))
		if err := addInbox(filepath.Join(dir, "run", "inbox"), news); err != nil {
			return err
		}
		vessel.Poke(dir)
	}
	if end.Code != 0 {
		return ExitCode(end.Code)
	}
	return nil
}
