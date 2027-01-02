package runner

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// fenceEntry is one vessel of the fence's policy file (oar cmd/fence): the lists its turns in Root get.
type fenceEntry struct {
	Root    string   `json:"root"`
	Write   []string `json:"write"`
	Read    []string `json:"read"`
	Protect []string `json:"protect"`
	Secrets []string `json:"secrets"`
	Trusted []string `json:"trusted"`
	Program string   `json:"program"`
}

// fenceEntries are the policies of the turns of the vessel in dir, built as its turns are
// (harborOar, fullTurn), and for a harbor its deckhands' (<sea>/*/work: each deckhand's own
// live writes its whole lists). Each protects dir's *.toml, the oar home and its fence.d.
func fenceEntries(dir string, m vessel.Manifest, sea, home string) []fenceEntry {
	work := m.WorkDir(dir)
	own := fenceEntry{Root: work, Write: append([]string{dir}, globRoots(work, m.Write)...), Read: append(globRoots(work, m.Read), dir),
		Protect: m.Protect, Secrets: m.Secrets, Trusted: m.Trusted}
	switch m.Kind {
	case HarborKind:
		own.Write, own.Read = append([]string{dir}, absPaths(m.Write)...), append(globRoots(work, absPaths(m.Read)), filepath.Dir(dir))
	case DeckhandKind:
		own.Write, own.Read = m.Write, append(slices.Clone(m.Read), dir)
		if len(m.Trusted) > 0 {
			own.Program = m.Trusted[0]
		}
	}
	es := []fenceEntry{own}
	if m.Kind == HarborKind && sea != "" {
		es = append(es, fenceEntry{Root: filepath.Join(resolved(sea), "*", "work")}) // write: nil, its work only
	}
	tomls, _ := filepath.Glob(filepath.Join(dir, "*.toml"))
	guard := append(tomls, home, filepath.Join(home, "fence.d"))
	for i, e := range es {
		for _, l := range []*[]string{&e.Write, &e.Read, &e.Protect, &e.Secrets} {
			*l = slices.Clone(*l)
			for j, p := range *l {
				if filepath.IsAbs(p) { // not a friend path (vant@vant:/x/**)
					(*l)[j] = resolved(p)
				}
			}
		}
		e.Root, e.Protect = resolved(e.Root), append(e.Protect, guard...)
		for j := len(e.Protect) - len(guard); j < len(e.Protect); j++ {
			e.Protect[j] = resolved(e.Protect[j])
		}
		es[i] = e
	}
	return es
}

// resolved is p absolute with its links followed (only absolute when it is not there yet).
func resolved(p string) string {
	p, _ = filepath.Abs(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// absPaths are the absolute paths and friend paths (vant@vant:/x/**) of ps.
func absPaths(ps []string) []string {
	return slices.DeleteFunc(slices.Clone(ps), func(p string) bool { return !filepath.IsAbs(p) && !isFriendPath(p) })
}

// isFriendPath: host:/path (vant@vant:/x/**), not a local path; a drive path (C:/x) is local on any OS.
func isFriendPath(p string) bool {
	if len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') {
		return false
	}
	return strings.Contains(p, ":/") && !filepath.IsAbs(p)
}

// fenceOwner is the folder of the vessel that wrote the fence file; "" when there is none.
func fenceOwner(file string) string {
	var f struct{ Dir string }
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return ""
	}
	return f.Dir
}

// removeFence removes the fence file if the vessel in own wrote it.
func removeFence(file, own string) {
	if fenceOwner(file) == own {
		_ = os.Remove(file)
	}
}

// writeFence writes the fence policy of the vessel in dir once (a snapshot at its live start) to
// <oar home>/fence.d/<name>.json, or to <name>-<hash of dir>.json while a live vessel in another
// folder holds that one; what it gives removes it. A failure is logged: the fence fails closed.
func (a *app) writeFence(dir string) func() {
	m, err := vessel.Read(dir)
	home := oar.Home(a.env)
	name, own := cmp.Or(m.Name, filepath.Base(dir)), resolved(dir)
	file := filepath.Join(home, "fence.d", name+".json")
	hashed := filepath.Join(home, "fence.d", fmt.Sprintf("%s-%.4x.json", name, sha256.Sum256([]byte(own))))
	if other := fenceOwner(file); other != "" && other != own {
		lock, _ := os.ReadFile(filepath.Join(other, "run", LiveLock))
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(lock))); pid > 0 && alive(pid) {
			fmt.Fprintf(a.out, "%s fence: %s is of the live vessel in %s, this one writes %s\n", time.Now().Format("15:04:05"), file, other, hashed)
			file = hashed
		}
	}
	var b []byte
	if err == nil {
		es := fenceEntries(dir, m, a.env(SeaEnv), resolved(home))
		if b, err = json.MarshalIndent(map[string]any{"dir": own, "vessels": es}, "", "  "); err == nil {
			err = os.MkdirAll(filepath.Dir(file), 0o755)
		}
		if err == nil {
			err = os.WriteFile(file+".tmp", b, 0o644)
		}
		if err == nil {
			err = os.Rename(file+".tmp", file)
		}
		if err == nil {
			fmt.Fprintf(a.out, "%s fence: wrote %s (%d entries)\n", time.Now().Format("15:04:05"), file, len(es))
			if file != hashed {
				removeFence(hashed, own) // of an earlier life: two files for one root make the fence refuse
			}
			return func() { removeFence(file, own) }
		}
	}
	fmt.Fprintf(a.out, "%s fence: not written: %v\n", time.Now().Format("15:04:05"), err)
	return func() {}
}
