package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/havluma/vessel"
)

const (
	// GitConfigEnv is git's own variable for the global config file.
	GitConfigEnv = "GIT_CONFIG_GLOBAL"
)

// pathFirst returns env with PATH starting with dir (the directory of the running vessel, so a
// deckhand finds maren and vessel), the old PATH after it; not repeated when it is already first.
func pathFirst(env []string, dir string) []string {
	sep, out, done := string(os.PathListSeparator), make([]string, 0, len(env)+1), false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if done || !(k == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(k, "PATH")) {
			out = append(out, kv)
			continue
		}
		done = true
		if first, _, _ := strings.Cut(v, sep); v == "" || filepath.Clean(first) != filepath.Clean(dir) {
			kv = k + "=" + strings.Trim(dir+sep+v, sep)
		}
		out = append(out, kv)
	}
	if !done {
		out = append(out, "PATH="+dir)
	}
	return out
}

// deckhandEnviron is the environment a harbor's deckhand process runs in (dir: the harbor's run
// folder): the harbor's own without its [[mcp]] header env vars, plus
// GIT_CONFIG_GLOBAL pointing at a config (written in dir) that includes the user's ~/.gitconfig
// and then the harbor's [deckhand] git identity (git_name, git_email), only in clones whose
// remote URL starts with git_url_prefix when that is set. Per process: the global git config
// stays as it is. Without an identity in the harbor's vessel.toml, or when the config cannot be
// written, git's own config applies. Its PATH starts with the directory of the running vessel.
func (a *app) deckhandEnviron(dir string) []string {
	env := a.environ
	var ident vessel.DeckhandGit
	if m, err := vessel.Read(filepath.Dir(dir)); err == nil {
		ident = m.DeckhandGit
		if env != nil { // the parent's [[mcp]] header env is its MCP client's only
			env = withoutMCPEnv(env, m.MCP)
		}
	}
	if exe, err := os.Executable(); err == nil {
		env = pathFirst(env, filepath.Dir(exe))
	}
	if ident.Name == "" || ident.Email == "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || os.MkdirAll(dir, 0o755) != nil {
		return env
	}
	identFile, main := filepath.Join(dir, "deckhand-ident.gitconfig"), filepath.Join(dir, "deckhand.gitconfig")
	slash := filepath.ToSlash
	if os.WriteFile(identFile, []byte(fmt.Sprintf("[user]\n\tname = %s\n\temail = %s\n", ident.Name, ident.Email)), 0o644) != nil {
		return env
	}
	when := "[include]"
	if ident.URLPrefix != "" {
		when = fmt.Sprintf("[includeIf \"hasconfig:remote.*.url:%s**\"]", ident.URLPrefix)
	}
	text := fmt.Sprintf("[include]\n\tpath = %s\n%s\n\tpath = %s\n", slash(filepath.Join(home, ".gitconfig")), when, slash(identFile))
	if os.WriteFile(main, []byte(text), 0o644) != nil {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) < len(GitConfigEnv)+1 || kv[:len(GitConfigEnv)+1] != GitConfigEnv+"=" {
			out = append(out, kv)
		}
	}
	return append(out, GitConfigEnv+"="+slash(main))
}
