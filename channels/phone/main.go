// Command phone is a channel to a vessel: a small private chat page for its person, made for a phone.
// It knows the vessel only by the vessel command's two doors, `vessel append` (his words in) and
// `vessel follow --talk` (the conversation out), and reads and writes nothing in its folder. It
// listens on a loopback address only; `tailscale serve` in front of it ends https and names who asks
// (Tailscale-User-Login): one login gets in. See README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

// run is the program; log gets where it is open and what failed, never what was said.
func run(ctx context.Context, args []string, log io.Writer) int {
	fs := flag.NewFlagSet("phone", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dir := fs.String("dir", "", "the vessel's folder")
	addr := fs.String("addr", "127.0.0.1:8377", "the loopback address and port to listen on")
	login := fs.String("login", "", "the one Tailscale login let in")
	bin := fs.String("vessel", "vessel", "the vessel command")
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(log, "usage: phone --dir <vessel folder> --login <Tailscale login> [--addr 127.0.0.1:8377] [--vessel vessel]")
		fs.SetOutput(log)
		fs.PrintDefaults()
		return 0
	}
	if err == nil && fs.NArg() > 0 {
		err = fmt.Errorf("%q is not a flag", fs.Arg(0))
	}
	if err == nil {
		err = serve(ctx, *dir, *addr, *login, *bin, log)
	}
	if err != nil {
		fmt.Fprintln(log, "phone:", strings.ReplaceAll(err.Error(), "\n", " "))
		return 1
	}
	return 0
}

// serve checks the settings and serves the page until ctx ends. It returns once every stream, and
// with it every follow, has ended.
func serve(ctx context.Context, dir, addr, login, bin string, log io.Writer) error {
	if at, err := netip.ParseAddrPort(addr); err != nil || !at.Addr().IsLoopback() {
		return fmt.Errorf("--addr %q is not a loopback address (like 127.0.0.1:8377)", addr)
	}
	if strings.TrimSpace(login) == "" {
		return errors.New("--login is not set")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("--dir %q is not a folder", dir)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	bin, err = exec.LookPath(bin)
	if err != nil {
		return fmt.Errorf("--vessel: %w", err)
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{Handler: peerOnly(newPage(ctx, dir, login, bin, log), log), ConnContext: withPeer, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	fmt.Fprintf(log, "phone: open at http://%s\n", ln.Addr())
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	cancel()
	sh, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_ = srv.Shutdown(sh) // waits for the streams
	return err
}
