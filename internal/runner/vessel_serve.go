package runner

// vessel serve <dir>: the vessel's opens over HTTP as its vessel.toml declares them
// ([open.<name>], package open), with this command (the oar inside) as its runner. It has only
// the built in kinds (say); a vessel whose opens need code of their own (pages) brings its own
// program, which registers its kinds and calls the same frame.
// vessel pack <dir>: the vessel as a container image that serves it.

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
	"github.com/havluma/vessel/pack"
)

func (a *app) vesselServe(ctx context.Context, args []string) error {
	fs := a.flags("serve")
	model := fs.String("model", "", "the model (default: the manifest's, else the settings')")
	cert := fs.String("cert", "", "TLS certificate file (PEM); with --key it speaks HTTPS, else plain HTTP")
	key := fs.String("key", "", "the certificate's private key file (PEM)")
	addr := fs.String("addr", "", "where to listen (default :$PORT, else :8080)")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"vessel serve takes one folder"}
	}
	dir, _ := filepath.Abs(pos[0])
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	cfg, err := a.vesselConfig(dir, m, *model)
	if err != nil {
		return err
	}
	opens, err := open.Frame{Dir: dir, Manifest: m, Config: cfg, Env: a.env}.Handler()
	if err != nil {
		return err
	}
	listen := cmp.Or(*addr, ":"+cmp.Or(strings.TrimSpace(a.env("PORT")), "8080"))
	scheme := map[bool]string{false: "http", true: "https"}[*cert != ""]
	return open.Serve(ctx, opens, open.Options{Addr: listen, CertFile: *cert, KeyFile: *key,
		Ready: func(at string) {
			fmt.Fprintf(a.errOut, "%s listens on %s://%s (folder %s)\n", m.Name, scheme, at, dir)
			if a.ready != nil {
				a.ready(at)
			}
		}})
}

func (a *app) vesselPack(args []string) error {
	fs := a.flags("pack")
	o := pack.Options{Log: a.errOut, Token: a.env("REGISTRY_TOKEN")}
	fs.StringVar(&o.Registry, "registry", a.env("REGISTRY"), "the registry, e.g. myacr.azurecr.io (default $REGISTRY); the token is REGISTRY_TOKEN")
	fs.StringVar(&o.Repo, "repo", "", "the repository in the registry (default: the vessel's name)")
	fs.StringVar(&o.Tag, "tag", "", "the tag besides latest (default: <git short sha, else dev-<unix seconds>>-<6 hex of the runner's sha256>)")
	fs.StringVar(&o.Out, "out", "", "write an OCI image layout to this folder instead of pushing")
	fs.StringVar(&o.Runner, "runner", "", "a folder with a Go main package to build as the runner (default: the vessel's own, else this vessel command)")
	pos, err := parseAnywhere(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"vessel pack takes one folder"}
	}
	o.Folder = pos[0]
	res, err := pack.Pack(o)
	if err != nil {
		return err
	}
	if o.Out != "" {
		fmt.Fprintf(a.out, "wrote %s (tags %s)\n", o.Out, strings.Join(res.Refs, ", "))
	} else {
		for _, r := range res.Refs {
			fmt.Fprintln(a.out, "pushed", r)
		}
	}
	fmt.Fprintln(a.out, res.Digest)
	return nil
}

// parseAnywhere parses flags before and after the other arguments, and gives those.
func parseAnywhere(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := parse(fs, args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
}
