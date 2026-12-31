package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A live harbor writes its fence policy once at start, fence.d/<name>.json in the oar home: its
// own turns' root and its deckhands' (<sea>/*/work), resolved, each protecting its *.toml and
// fence.d; at stop the file goes.
func TestLiveWritesFence(t *testing.T) {
	dir, _ := selfUp(t)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"v\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	fenced := filepath.Join(ta.home, "fence.d")
	file := filepath.Join(fenced, "v.json")
	waitFile(t, file, "no fence file")
	b, err := os.ReadFile(file)
	var got struct {
		Vessels []struct {
			Root    string
			Protect []string
			Write   []string
		}
	}
	if err == nil {
		err = json.Unmarshal(b, &got)
	}
	_ = os.WriteFile(filepath.Join(dir, "run", LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if err != nil {
		t.Fatal(err)
	}
	own, _ := filepath.EvalSymlinks(dir)
	home, _ := filepath.EvalSymlinks(ta.home)
	hands, _ := filepath.Abs(filepath.Join(filepath.Dir(dir), "vessels", "*", "work"))
	toml := filepath.Join(own, "vessel.toml")
	var roots []string
	for _, v := range got.Vessels {
		roots = append(roots, v.Root)
		if !slices.Contains(v.Protect, toml) || !slices.Contains(v.Protect, filepath.Join(home, "fence.d")) || !slices.Contains(v.Protect, home) {
			t.Errorf("%s protects %q, want %s, the oar home and its fence.d", v.Root, v.Protect, toml)
		}
	}
	if !slices.Contains(roots, own) || !slices.Contains(roots, hands) {
		t.Errorf("roots %q, want %s and %s", roots, own, hands)
	}
	if len(got.Vessels) > 0 && got.Vessels[0].Root == own && !slices.Contains(got.Vessels[0].Write, own) {
		t.Errorf("own write %q lacks %s", got.Vessels[0].Write, own)
	}
	if exists(file) {
		t.Error("the fence file stays after stop")
	}
}
