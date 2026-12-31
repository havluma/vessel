// Package pack packs a vessel folder as a linux/amd64 container image and pushes it to a
// registry, without docker: one layer (a static runner, the vessel's folder, a CA bundle and
// an empty /tmp), a config and an OCI manifest, sent over the registry HTTP API v2 or written
// as an OCI image layout. The image's entrypoint serves the folder: /runner serve /vessel,
// on port 8080.
//
// The runner is the vessel command (cross-compiled from havluma/vessel at the version of the
// running one; the oar inside it), unless the vessel has a program of its own: a folder with a go.mod and a main
// package is built instead, and gets the same arguments (see serve for its opens).
package pack

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/havluma/vessel"
)

// caBundle is Mozilla's set of root certificates (PEM), written to /etc/ssl/certs/ca-certificates.crt
// in the image, where Go on linux finds it: a vessel calls its model (and more) over HTTPS.
// To refresh it, replace the file with a newer one (e.g. https://curl.se/ca/cacert.pem).
//
//go:embed ca-certificates.crt
var caBundle []byte

// RegistryUser is the user name that goes with an ACR access token
// (az acr login --expose-token).
const RegistryUser = "00000000-0000-0000-0000-000000000000"

// Options say what to pack and where it goes.
type Options struct {
	Folder   string // the vessel's folder
	Registry string // host (or URL) of the registry; with Token, the image is pushed
	Token    string // the registry token (REGISTRY_TOKEN)
	Repo     string // repository in the registry (default: the vessel's name)
	Tag      string // tag besides latest (default: the folder's git short sha, else dev-<unix seconds>)
	Out      string // write an OCI image layout here (instead of a push)
	// Runner is a folder with a Go main package to build as the runner ("": the vessel's own
	// program when its folder has one, else the vessel command).
	Runner string
	Log    io.Writer // what is done, line by line (nil: nothing)
}

// Result is what came of it.
type Result struct {
	Digest string   // the manifest's digest
	Refs   []string // registry/repo:tag pushed, or the layout's tags
	Runner string   // what the runner was built from
}

// Pack builds the image and pushes it, or writes it as a layout.
func Pack(o Options) (Result, error) {
	logf := func(format string, a ...any) {
		if o.Log != nil {
			fmt.Fprintf(o.Log, format+"\n", a...)
		}
	}
	dir, err := filepath.Abs(o.Folder)
	if err != nil {
		return Result{}, err
	}
	m, err := vessel.Read(dir)
	if err != nil {
		return Result{}, err
	}
	if o.Out == "" && (o.Registry == "" || o.Token == "") {
		return Result{}, errors.New("pack: give a registry (--registry or REGISTRY) and REGISTRY_TOKEN, or --out <dir>")
	}
	repo := o.Repo
	if repo == "" {
		repo = strings.ToLower(m.Name)
	}
	skip := ""
	if o.Out != "" {
		skip, _ = filepath.Abs(o.Out)
	}
	files, err := readFolder(dir, skip)
	if err != nil {
		return Result{}, err
	}
	src := o.Runner
	if src == "" && hasMain(dir) {
		src = dir
	}
	var runner []byte
	if src != "" {
		logf("building the runner from %s (linux/amd64)", src)
		runner, err = buildMain(src)
	} else {
		var ver string
		if ver, err = ownVersion(); err == nil {
			src = "github.com/havluma/vessel/cmd/vessel@" + ver
			logf("building the runner from %s (linux/amd64)", src)
			runner, err = buildVessel(ver)
		}
	}
	if err != nil {
		return Result{}, err
	}
	tag := o.Tag
	if tag == "" {
		tag = defaultTag(dir, runner)
	}
	tags := []string{tag, "latest"}
	img, err := buildImage(runner, files, caBundle)
	if err != nil {
		return Result{}, err
	}
	res := Result{Digest: img.manifest.digest(), Runner: src}
	if o.Out != "" {
		if err := writeLayout(o.Out, img, tags); err != nil {
			return Result{}, err
		}
		res.Refs = tags
		return res, nil
	}
	reg, err := newRegistry(o.Registry, repo, RegistryUser, o.Token)
	if err != nil {
		return Result{}, err
	}
	if err := reg.push(img, tags); err != nil {
		return Result{}, err
	}
	host := strings.TrimPrefix(strings.TrimPrefix(o.Registry, "https://"), "http://")
	for _, t := range tags {
		res.Refs = append(res.Refs, host+"/"+repo+":"+t)
	}
	return res, nil
}

// hasMain says whether dir is a Go module with a main package of its own.
func hasMain(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return false
	}
	gos, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, g := range gos {
		if strings.HasSuffix(g, "_test.go") {
			continue
		}
		f, err := os.Open(g)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); strings.HasPrefix(line, "package ") {
				f.Close()
				if line == "package main" {
					return true
				}
				break
			}
		}
		f.Close()
	}
	return false
}

// goBuild builds pkg for linux/amd64, static (no cgo), in dir, and returns the binary.
func goBuild(dir, pkg string, flags ...string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "vessel-pack")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "runner")
	cmd := exec.Command("go", append(append([]string{"build", "-trimpath", "-ldflags=-s -w", "-o", bin}, flags...), pkg)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go build in %s: %w\n%s", dir, err, out)
	}
	return os.ReadFile(bin)
}

// buildMain builds the main package in dir (with its vendor folder when it has one).
func buildMain(dir string) ([]byte, error) {
	if fi, err := os.Stat(filepath.Join(dir, "vendor")); err == nil && fi.IsDir() {
		return goBuild(dir, ".", "-mod=vendor")
	}
	return goBuild(dir, ".")
}

// ownVersion is the module version of the running vessel command (a pseudo-version or tag, else its
// commit), to build the same command for linux.
func ownVersion() (string, error) {
	bi, ok := debug.ReadBuildInfo()
	if ok && bi.Main.Path == "github.com/havluma/vessel" {
		if v := strings.TrimSuffix(bi.Main.Version, "+dirty"); v != "" && v != "(devel)" {
			return v, nil
		}
		for _, s := range bi.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value, nil
			}
		}
	}
	return "", errors.New("pack: the version of this vessel command is unknown (built from a checkout?): give --runner <folder of a main package to build> (e.g. havluma/vessel's cmd/vessel)")
}

// buildVessel builds the vessel command at version ver in a module of its own (in a temp folder).
func buildVessel(ver string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "vessel-pack-runner")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module packrunner\n\ngo 1.26.0\n"), 0o644); err != nil {
		return nil, err
	}
	get := exec.Command("go", "get", "github.com/havluma/vessel/cmd/vessel@"+ver)
	get.Dir = tmp
	get.Env = os.Environ() // the caller's own Go settings (GOPROXY, GOFLAGS, ...)
	if out, err := get.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("go get the vessel command %s: %w\n%s", ver, err, out)
	}
	return goBuild(tmp, "github.com/havluma/vessel/cmd/vessel")
}

// defaultTag is the folder's git short sha, or dev-<unix seconds> when the folder is not in git,
// then "-" and the first 6 hex of the runner binary's sha256: the same commit packed with another
// runner gets another tag (a registry that starts a revision only on a new tag then does so).
func defaultTag(dir string, runner []byte) string {
	base := fmt.Sprintf("dev-%d", time.Now().Unix())
	sha, err := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
	if t := strings.TrimSpace(string(sha)); err == nil && t != "" {
		base = t
	}
	sum := sha256.Sum256(runner)
	return base + "-" + hex.EncodeToString(sum[:])[:6]
}
