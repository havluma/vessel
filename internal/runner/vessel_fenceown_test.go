package runner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fenceVessel is a folder of a vessel named v whose live.lock holds pid.
func fenceVessel(t *testing.T, pid int) string {
	t.Helper()
	dir := t.TempDir()
	err := os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"v\"\npurpose = \"p\"\n"), 0o644)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "run", LiveLock), []byte(fmt.Sprint(pid)), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// fenceFiles are the fence files of ta's oar home, by name.
func fenceFiles(t *testing.T, ta *testApp) map[string]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(ta.home, "fence.d", "*.json"))
	got := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		got[filepath.Base(f)] = string(b)
	}
	return got
}

// deadPid is the pid of a process that ended.
func deadPid(t *testing.T) int {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^$")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	return c.Process.Pid
}

// A second folder with the name of a live vessel writes a file of its own and says why.
func TestFenceSameNameWhileLive(t *testing.T) {
	ta := newApp(t, "")
	first, second := fenceVessel(t, os.Getpid()), fenceVessel(t, os.Getpid())
	ta.writeFence(first)
	was := fenceFiles(t, ta)["v.json"]
	ta.writeFence(second)
	got := fenceFiles(t, ta)
	if got["v.json"] != was {
		t.Errorf("the first's file was taken over:\n%s", got["v.json"])
	}
	if len(got) != 2 {
		t.Errorf("%d fence files, want 2", len(got))
	}
	if !strings.Contains(ta.out.String(), "is of the live vessel in") {
		t.Errorf("no line says why:\n%s", ta.out.String())
	}
}

// The file of a dead vessel is taken over, and the dead one's end then leaves it.
func TestFenceSameNameFirstDead(t *testing.T) {
	ta := newApp(t, "")
	first, second := fenceVessel(t, deadPid(t)), fenceVessel(t, os.Getpid())
	unfirst := ta.writeFence(first)
	was := fenceFiles(t, ta)["v.json"]
	ta.writeFence(second)
	got := fenceFiles(t, ta)
	if len(got) != 1 || got["v.json"] == was {
		t.Fatalf("not taken over: %q", got)
	}
	unfirst()
	if after := fenceFiles(t, ta); after["v.json"] != got["v.json"] {
		t.Errorf("the first's end took the second's file: %q", after)
	}
}

// The end of the second leaves the first's file.
func TestFenceSecondEnds(t *testing.T) {
	ta := newApp(t, "")
	first, second := fenceVessel(t, os.Getpid()), fenceVessel(t, os.Getpid())
	ta.writeFence(first)
	was := fenceFiles(t, ta)["v.json"]
	ta.writeFence(second)()
	if got := fenceFiles(t, ta); len(got) != 1 || was == "" || got["v.json"] != was {
		t.Errorf("after the second's end: %q, want the first's file only", got)
	}
}

// A vessel that takes <name>.json leaves no file of its earlier life beside it.
func TestFenceNoStaleOwnFile(t *testing.T) {
	ta := newApp(t, "")
	first, second := fenceVessel(t, os.Getpid()), fenceVessel(t, os.Getpid())
	ta.writeFence(first)
	ta.writeFence(second)
	if err := os.WriteFile(filepath.Join(first, "run", LiveLock), []byte(fmt.Sprint(deadPid(t))), 0o644); err != nil {
		t.Fatal(err)
	}
	ta.writeFence(second)
	if got := fenceFiles(t, ta); len(got) != 1 {
		t.Errorf("%d fence files, want v.json only: %q", len(got), got)
	}
}
