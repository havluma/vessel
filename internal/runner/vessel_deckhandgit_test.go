package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The deckhand's PATH starts with the vessel's own directory, once, the old PATH after it.
func TestPathFirst(t *testing.T) {
	sep, dir := string(os.PathListSeparator), filepath.Join(t.TempDir(), "bin")
	key := "PATH="
	got := pathFirst([]string{"A=1", key + "/usr/bin"}, dir)
	if want := key + dir + sep + "/usr/bin"; got[1] != want || got[0] != "A=1" || len(got) != 2 {
		t.Errorf("got %v, want PATH %q", got, want)
	}
	if again := pathFirst(got, dir); again[1] != got[1] {
		t.Errorf("dir twice: %v", again)
	}
	if none := pathFirst([]string{"A=1"}, dir); len(none) != 2 || none[1] != key+dir {
		t.Errorf("no PATH: %v", none)
	}
}

// A deckhand's process never gets the env vars its parent's [[mcp]] headers name: they are for
// the parent's MCP client only (a deckhand's own vessel.toml has no [[mcp]] to strip them).
func TestDeckhandEnvironNoMCPEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n\n[[mcp]]\nname = \"app\"\nurl = \"https://example.invalid/mcp\"\nheaders = { \"X-K\" = \"MCP_SECRET_T\" }\n"), 0o644)
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "MCP_SECRET_T=x", "UNRELATED_T=y")
	env := ta.deckhandEnviron(filepath.Join(dir, "run"))
	kept := false
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "MCP_SECRET_T") {
			t.Errorf("deckhand env holds the parent's [[mcp]] header env: %s", kv)
		}
		kept = kept || kv == "UNRELATED_T=y"
	}
	if !kept {
		t.Errorf("deckhand env lost UNRELATED_T: %d entries", len(env))
	}
}

// A vessel started from another's process (say, a child's end, revive) never gets the other's
// [[mcp]] header env, not even when its own [[mcp]] names the same var: it writes its own
// vessel.toml, so that would hand it the other's secret.
func TestEnvironFromNoMCPEnv(t *testing.T) {
	manifest := func(dir, key string) {
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n\n[[mcp]]\nname = \"app\"\nurl = \"https://example.invalid/mcp\"\nheaders = { \"X-K\" = \""+key+"\" }\n"), 0o644)
	}
	from, to := t.TempDir(), t.TempDir()
	manifest(from, "MCP_SECRET_T")
	manifest(to, "MCP_SECRET_T")
	ta := newApp(t, "")
	ta.app.environ = []string{"MCP_SECRET_T=x", "UNRELATED_T=y"}
	if got := strings.Join(ta.environFrom(from, to), ","); got != "UNRELATED_T=y" {
		t.Errorf("env from another vessel: %q", got)
	}
}

// A harbor with a [deckhand] git identity gives its deckhand GIT_CONFIG_GLOBAL: in a clone
// under git_url_prefix git says git_name, in any other repo the user's own identity stays.
func TestChoreDeckhandGitEnv(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_ = os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = Work Person\n\temail = work@example.com\n"), 0o644)
	harbor := t.TempDir()
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"h\"\npurpose = \"p\"\n\n[deckhand]\ngit_name = \"bot\"\ngit_email = \"bot@example.com\"\ngit_url_prefix = \"https://github.com/example-org/\"\n"), 0o644)
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "GIT_CONFIG_GLOBAL=old")
	env := ta.deckhandEnviron(filepath.Join(harbor, "run"))
	var cfg []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") {
			cfg = append(cfg, kv)
		}
	}
	if len(cfg) != 1 || cfg[0] == "GIT_CONFIG_GLOBAL=old" {
		t.Fatalf("the env has not the generated git config once: %v", cfg)
	}
	who := func(remote string) string {
		repo := t.TempDir()
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remote}} {
			c := exec.Command("git", args...)
			c.Dir, c.Env = repo, env
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		c := exec.Command("git", "config", "user.name")
		c.Dir, c.Env = repo, env
		out, _ := c.Output()
		c = exec.Command("git", "config", "user.email")
		c.Dir, c.Env = repo, env
		mail, _ := c.Output()
		return strings.TrimSpace(string(out)) + " <" + strings.TrimSpace(string(mail)) + ">"
	}
	if got := who("https://github.com/example-org/vessel"); got != "bot <bot@example.com>" {
		t.Errorf("a clone under the prefix commits as %q", got)
	}
	if got := who("https://github.com/other/thing"); got != "Work Person <work@example.com>" {
		t.Errorf("another clone commits as %q", got)
	}
}

// Without a [deckhand] git identity in the harbor's vessel.toml no identity is injected: the
// deckhand's GIT_CONFIG_GLOBAL stays as it was and no config is written.
func TestChoreDeckhandGitEnvUnset(t *testing.T) {
	harbor := t.TempDir()
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"h\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "GIT_CONFIG_GLOBAL=old")
	env := ta.deckhandEnviron(filepath.Join(harbor, "run"))
	var cfg []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") {
			cfg = append(cfg, kv)
		}
	}
	if len(cfg) != 1 || cfg[0] != "GIT_CONFIG_GLOBAL=old" {
		t.Errorf("an identity was injected without [deckhand] git_name/git_email: %v", cfg)
	}
	if _, err := os.Stat(filepath.Join(harbor, "run", "deckhand-ident.gitconfig")); err == nil {
		t.Errorf("an identity config was written without [deckhand] git_name/git_email")
	}
}
