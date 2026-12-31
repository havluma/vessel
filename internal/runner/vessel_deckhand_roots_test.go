package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// A deckhand's shell writes only in its work folder: a write outside is refused,
// vessel install stays allowed.
func TestDeckhandWriteRoots(t *testing.T) {
	sea := t.TempDir()
	dir, work := filepath.Join(sea, "d", "vessel"), filepath.Join(sea, "d", "work")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(work, 0o755)
	toml := "[vessel]\nname = \"d\"\nkind = \"deckhand\"\npurpose = \"a chore\"\nwork = " + strconvQ(work) +
		"\n[allowed]\nfiles = { write = [" + strconvQ(work) + "], protect = [" + strconvQ(sea) + "], trusted = [\"maren\"] }\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	m, err := vessel.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	cfg, err := ta.turnConfig(dir, vessel.Turn{Dir: m.WorkDir(dir), WriteDirs: m.Write, ReadDirs: m.Read, Protect: m.Protect, Trusted: m.Trusted, Program: "maren"})
	if err != nil {
		t.Fatal(err)
	}
	g := oar.Guard{Root: m.WorkDir(dir), Write: cfg.WriteDirs, Read: cfg.ReadDirs, Protect: cfg.Protect, Trusted: cfg.Trusted, Program: cfg.Program}
	w, x := filepath.ToSlash(work), filepath.ToSlash(filepath.Join(sea, "x"))
	cases := map[string]bool{
		"echo hi > out/x.txt":                        false,
		"echo hi > " + w + "/out/x.txt":              false,
		"vessel install " + x + " " + w + "/out/x":   false,
		"echo x > " + x + "/outside-test.txt":        true,
		"echo x > /c/Users/someone/outside-test.txt": true,
	}
	if runtime.GOOS == "windows" { // C:/x is a path outside only there; on linux it is a relative name in the work folder
		cases["echo x > C:/Users/someone/outside-test.txt"] = true
	}
	for c, refused := range cases {
		if why := g.Command(c); (why != "") != refused {
			t.Errorf("%q: refused %q, want refused %v", c, why, refused)
		}
	}
}
