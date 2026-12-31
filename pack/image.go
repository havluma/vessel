package pack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Media types of an OCI image (ACR and Container Apps take them).
const (
	mediaManifest = "application/vnd.oci.image.manifest.v1+json"
	mediaConfig   = "application/vnd.oci.image.config.v1+json"
	mediaLayer    = "application/vnd.oci.image.layer.v1.tar+gzip"
	mediaIndex    = "application/vnd.oci.image.index.v1+json"
)

// Where things are in the image.
const (
	RunnerPath = "/runner" // the linux binary: the vessel command, or the vessel's own program
	FolderPath = "/vessel" // the vessel's folder
)

// Entrypoint is the image's entrypoint: the runner serves the vessel's folder. A vessel's
// own program gets the same arguments.
var Entrypoint = []string{RunnerPath, "serve", FolderPath}

// blob is a piece of the image addressed by its digest.
type blob struct {
	media string
	data  []byte
}

func (b blob) digest() string { return digestOf(b.data) }

func (b blob) descriptor() descriptor {
	return descriptor{MediaType: b.media, Digest: b.digest(), Size: int64(len(b.data))}
}

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        descriptor   `json:"config"`
	Layers        []descriptor `json:"layers"`
}

// image is a scratch image of one layer: its layer, config and manifest blobs.
type image struct {
	layer, config, manifest blob
	diffID                  string // digest of the uncompressed layer tar
}

// epoch is the time stamped on every file and the image, so the same inputs give the same digests.
var epoch = time.Unix(0, 0).UTC()

// file is one file of the vessel's folder: its slash path in the folder, mode and content.
type file struct {
	name string
	mode int64
	data []byte
}

// skipped says whether a file or folder of the vessel stays out of the image: what it said
// and saw (logs), hidden things, Go sources and builds (its program is the runner), tests.
func skipped(name string, dir bool) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	if dir {
		return name == "vendor" || name == "testdata" || name == "node_modules"
	}
	switch name {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return true
	}
	for _, ext := range []string{".log", ".log.tmp", ".test", ".exe", ".go"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

// readFolder reads the vessel's folder as it goes into the image (sorted), leaving out
// skip (an absolute folder, e.g. the --out layout, or "").
func readFolder(dir, skip string) ([]file, error) {
	var files []file
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if skipped(d.Name(), d.IsDir()) || (skip != "" && p == skip) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			files = append(files, file{name: rel + "/", mode: 0o755})
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if strings.HasSuffix(rel, ".sh") || strings.HasPrefix(rel, "tools/") {
			mode = 0o755
		}
		files = append(files, file{name: rel, mode: mode, data: b})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, err
}

// buildImage makes the image: the runner (the linux binary), the vessel's folder, the CA bundle
// where Go on linux looks for it (/etc/ssl/certs/ca-certificates.crt) and an empty /tmp.
func buildImage(runner []byte, folder []file, caBundle []byte) (image, error) {
	entries := []file{
		{name: "etc/", mode: 0o755},
		{name: "etc/ssl/", mode: 0o755},
		{name: "etc/ssl/certs/", mode: 0o755},
		{name: "etc/ssl/certs/ca-certificates.crt", mode: 0o644, data: caBundle},
		{name: strings.TrimPrefix(RunnerPath, "/"), mode: 0o755, data: runner},
		{name: "tmp/", mode: 0o1777},
		{name: strings.TrimPrefix(FolderPath, "/") + "/", mode: 0o755},
	}
	for _, f := range folder {
		f.name = strings.TrimPrefix(FolderPath, "/") + "/" + f.name
		entries = append(entries, f)
	}
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, ModTime: epoch, Format: tar.FormatPAX, Typeflag: tar.TypeReg, Size: int64(len(e.data))}
		if strings.HasSuffix(e.name, "/") {
			h.Typeflag, h.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			return image{}, err
		}
		if _, err := tw.Write(e.data); err != nil {
			return image{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return image{}, err
	}
	var gzBuf bytes.Buffer
	gw, _ := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if _, err := gw.Write(tarBuf.Bytes()); err != nil {
		return image{}, err
	}
	if err := gw.Close(); err != nil {
		return image{}, err
	}
	img := image{layer: blob{mediaLayer, gzBuf.Bytes()}, diffID: digestOf(tarBuf.Bytes())}

	cfg := map[string]any{
		"created":      epoch.Format(time.RFC3339),
		"architecture": "amd64",
		"os":           "linux",
		"config": map[string]any{
			"Entrypoint":   Entrypoint,
			"WorkingDir":   FolderPath,
			"ExposedPorts": map[string]struct{}{"8080/tcp": {}},
			"Env":          []string{"PORT=8080", "HOME=/tmp"},
		},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{img.diffID}},
	}
	cb, err := json.Marshal(cfg)
	if err != nil {
		return image{}, err
	}
	img.config = blob{mediaConfig, cb}
	mb, err := json.Marshal(manifest{
		SchemaVersion: 2,
		MediaType:     mediaManifest,
		Config:        img.config.descriptor(),
		Layers:        []descriptor{img.layer.descriptor()},
	})
	if err != nil {
		return image{}, err
	}
	img.manifest = blob{mediaManifest, mb}
	return img, nil
}

// writeLayout writes the image as an OCI image layout in dir (oci-layout, index.json, blobs/sha256),
// with the tags as ref names.
func writeLayout(dir string, img image, tags []string) error {
	blobs := filepath.Join(dir, "blobs", "sha256")
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		return err
	}
	for _, b := range []blob{img.layer, img.config, img.manifest} {
		if err := os.WriteFile(filepath.Join(blobs, b.digest()[len("sha256:"):]), b.data, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644); err != nil {
		return err
	}
	idx := struct {
		SchemaVersion int          `json:"schemaVersion"`
		MediaType     string       `json:"mediaType"`
		Manifests     []descriptor `json:"manifests"`
	}{SchemaVersion: 2, MediaType: mediaIndex}
	for _, t := range tags {
		d := img.manifest.descriptor()
		d.Annotations = map[string]string{"org.opencontainers.image.ref.name": t}
		idx.Manifests = append(idx.Manifests, d)
	}
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "index.json"), b, 0o644)
}
