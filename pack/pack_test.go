package pack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func testImage(t *testing.T) image {
	t.Helper()
	folder := []file{{name: "PURPOSE.md", mode: 0o644, data: []byte("watch")}, {name: "tools/", mode: 0o755}, {name: "tools/look.sh", mode: 0o755, data: []byte("echo")}}
	img, err := buildImage([]byte("ELF binary"), folder, []byte("-----BEGIN CERTIFICATE-----\n"))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestImageDigests(t *testing.T) {
	img := testImage(t)

	// The layer: gzip of a tar with the binary, the CA bundle and /tmp; diff_id is the tar's digest.
	zr, err := gzip.NewReader(bytes.NewReader(img.layer.data))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	if got := digestOf(raw); got != img.diffID {
		t.Errorf("diff_id %s, tar digest %s", img.diffID, got)
	}
	files := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(raw))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		files[h.Name] = string(b)
		if (h.Name == "runner" || h.Name == "vessel/tools/look.sh") && h.Mode != 0o755 {
			t.Errorf("%s mode %o", h.Name, h.Mode)
		}
	}
	if files["runner"] != "ELF binary" || files["etc/ssl/certs/ca-certificates.crt"] == "" || files["vessel/PURPOSE.md"] != "watch" {
		t.Errorf("layer files %v", files)
	}
	for _, d := range []string{"tmp/", "vessel/", "vessel/tools/"} {
		if _, ok := files[d]; !ok {
			t.Errorf("no %s in the layer", d)
		}
	}

	// The config: entrypoint, port, env and the layer's diff_id.
	var cfg struct {
		OS, Architecture string
		Config           struct {
			Entrypoint   []string
			ExposedPorts map[string]struct{}
			Env          []string
		}
		RootFS struct {
			DiffIDs []string `json:"diff_ids"`
		}
	}
	if err := json.Unmarshal(img.config.data, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.OS != "linux" || cfg.Architecture != "amd64" || strings.Join(cfg.Config.Entrypoint, " ") != "/runner serve /vessel" ||
		len(cfg.RootFS.DiffIDs) != 1 || cfg.RootFS.DiffIDs[0] != img.diffID {
		t.Errorf("config %s", img.config.data)
	}
	if _, ok := cfg.Config.ExposedPorts["8080/tcp"]; !ok || cfg.Config.Env[0] != "PORT=8080" {
		t.Errorf("config %s", img.config.data)
	}

	// The manifest points at both by digest and size.
	var m manifest
	if err := json.Unmarshal(img.manifest.data, &m); err != nil {
		t.Fatal(err)
	}
	if m.SchemaVersion != 2 || m.MediaType != mediaManifest ||
		m.Config.Digest != img.config.digest() || m.Config.Size != int64(len(img.config.data)) || len(m.Layers) != 1 || m.Layers[0].Digest != img.layer.digest() || m.Layers[0].MediaType != mediaLayer {
		t.Errorf("manifest %s", img.manifest.data)
	}

	// The same inputs give the same image.
	if again := testImage(t); again.manifest.digest() != img.manifest.digest() {
		t.Error("image is not reproducible")
	}
}

func TestLayout(t *testing.T) {
	img := testImage(t)
	dir := t.TempDir()
	if err := writeLayout(dir, img, []string{"abc123", "latest"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "oci-layout")); err != nil || !strings.Contains(string(b), `"1.0.0"`) {
		t.Fatalf("oci-layout %q %v", b, err)
	}
	var idx struct {
		SchemaVersion int
		Manifests     []descriptor
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		t.Fatal(err)
	}
	if idx.SchemaVersion != 2 || len(idx.Manifests) != 2 || idx.Manifests[1].Annotations["org.opencontainers.image.ref.name"] != "latest" {
		t.Fatalf("index.json %s", b)
	}
	// Every blob is in blobs/sha256 under its digest, and the manifest's references resolve.
	read := func(d descriptor) []byte {
		b, err := os.ReadFile(filepath.Join(dir, "blobs", "sha256", strings.TrimPrefix(d.Digest, "sha256:")))
		if err != nil || digestOf(b) != d.Digest || int64(len(b)) != d.Size {
			t.Fatalf("blob %s: %v", d.Digest, err)
		}
		return b
	}
	var m manifest
	if err := json.Unmarshal(read(idx.Manifests[0]), &m); err != nil {
		t.Fatal(err)
	}
	read(m.Config)
	read(m.Layers[0])
}

// fakeRegistry is a registry with a bearer token flow, like ACR.
type fakeRegistry struct {
	mu        sync.Mutex
	blobs     map[string][]byte
	manifests map[string][]byte
	types     map[string]string
}

func (f *fakeRegistry) serve(t *testing.T) *httptest.Server {
	const token = "access-123"
	mux := http.NewServeMux()
	var srv string
	mux.HandleFunc("/oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != RegistryUser || p != "refresh-xyz" || r.URL.Query().Get("scope") != "repository:lookout:pull,push" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": token})
	})
	mux.HandleFunc("/v2/lookout/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv+`/oauth2/token",service="fake.azurecr.io"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/v2/lookout")
		switch {
		case r.Method == http.MethodHead && strings.HasPrefix(p, "/blobs/"):
			if _, ok := f.blobs[strings.TrimPrefix(p, "/blobs/")]; !ok {
				w.WriteHeader(http.StatusNotFound)
			}
		case r.Method == http.MethodPost && p == "/blobs/uploads/":
			w.Header().Set("Location", "/v2/lookout/blobs/uploads/u1?_state=x")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut && strings.HasPrefix(p, "/blobs/uploads/"):
			b, _ := io.ReadAll(r.Body)
			d := r.URL.Query().Get("digest")
			if r.URL.Query().Get("_state") != "x" || digestOf(b) != d {
				http.Error(w, "digest mismatch", http.StatusBadRequest)
				return
			}
			f.blobs[d] = b
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPut && strings.HasPrefix(p, "/manifests/"):
			b, _ := io.ReadAll(r.Body)
			var m manifest
			json.Unmarshal(b, &m)
			for _, d := range append(m.Layers, m.Config) {
				if _, ok := f.blobs[d.Digest]; !ok {
					http.Error(w, "blob unknown "+d.Digest, http.StatusBadRequest)
					return
				}
			}
			tag := strings.TrimPrefix(p, "/manifests/")
			f.manifests[tag], f.types[tag] = b, r.Header.Get("Content-Type")
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	srv = s.URL
	return s
}

func TestPush(t *testing.T) {
	f := &fakeRegistry{blobs: map[string][]byte{}, manifests: map[string][]byte{}, types: map[string]string{}}
	s := f.serve(t)
	img := testImage(t)
	reg, err := newRegistry(s.URL, "lookout", RegistryUser, "refresh-xyz")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.push(img, []string{"abc123", "latest"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.blobs[img.layer.digest()], img.layer.data) || !bytes.Equal(f.blobs[img.config.digest()], img.config.data) {
		t.Error("blobs not uploaded")
	}
	for _, tag := range []string{"abc123", "latest"} {
		if !bytes.Equal(f.manifests[tag], img.manifest.data) || f.types[tag] != mediaManifest {
			t.Errorf("manifest %s: %s %s", tag, f.types[tag], f.manifests[tag])
		}
	}
	// A second push finds the blobs there and only puts the manifests.
	if err := reg.push(img, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
}

// What of a vessel's folder goes into the image: not what it said or saw, not its Go
// sources, builds or tests.
func TestReadFolder(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"PURPOSE.md", "vessel.toml", "memory.md", "voice.log", "watch.log", "main.go", "go.mod",
		"go.sum", "x.test", "lookout.exe", "vendor/a/b.go", "tools/look.sh", ".git/HEAD", "notes/a.md", "image/index.json"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755)
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	files, err := readFolder(dir, filepath.Join(dir, "image"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.name)
	}
	if want := "PURPOSE.md memory.md notes/ notes/a.md tools/ tools/look.sh vessel.toml"; strings.Join(got, " ") != want {
		t.Fatalf("%s, want %s", strings.Join(got, " "), want)
	}
}

// A vessel with a program of its own is packed with that program as the runner, and pushed
// (here to a fake registry) or written as a layout.
func TestPackOwnProgram(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) { os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644) }
	write("vessel.toml", "[vessel]\nname = \"lookout\"\npurpose = \"watch\"\n")
	write("go.mod", "module example.com/lookout\n\ngo 1.26.0\n")
	write("main.go", "package main\n\nfunc main() {}\n")
	if !hasMain(dir) || hasMain(t.TempDir()) {
		t.Fatal("hasMain")
	}
	out := filepath.Join(t.TempDir(), "image")
	res, err := Pack(Options{Folder: dir, Tag: "abc123", Out: out})
	if err != nil {
		t.Fatal(err)
	}
	if res.Runner != dir || strings.Join(res.Refs, " ") != "abc123 latest" {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(out, "index.json")); err != nil {
		t.Fatal(err)
	}

	f := &fakeRegistry{blobs: map[string][]byte{}, manifests: map[string][]byte{}, types: map[string]string{}}
	s := f.serve(t)
	res2, err := Pack(Options{Folder: dir, Tag: "abc123", Registry: s.URL, Token: "refresh-xyz"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Digest != res.Digest || len(f.manifests) != 2 || !strings.HasSuffix(res2.Refs[0], "/lookout:abc123") {
		t.Fatalf("%+v %d manifests", res2, len(f.manifests))
	}
	if _, err := Pack(Options{Folder: dir, Tag: "x"}); err == nil {
		t.Error("packed with neither a registry nor --out")
	}
}

func TestDefaultTagOutsideGit(t *testing.T) {
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
	tag := defaultTag(t.TempDir(), []byte("a"))
	if !strings.HasPrefix(tag, "dev-") {
		t.Fatalf("tag %q", tag)
	}
}

// The same commit with another runner binary gets another tag; the same runner the same one.
func TestDefaultTagFollowsRunner(t *testing.T) {
	dir := t.TempDir()
	a, b := defaultTag(dir, []byte("old runner")), defaultTag(dir, []byte("new runner"))
	if a == b {
		t.Fatalf("tags %q %q", a, b)
	}
	if len(a) < 7 || a[len(a)-7] != '-' {
		t.Fatalf("tag %q has no -<6 hex> end", a)
	}
}
