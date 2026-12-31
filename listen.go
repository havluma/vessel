package vessel

// A vessel's ears ([listen] in vessel.toml): a small model reads what the other vessels of its
// sea said (their voice.log lines) and lifts into its inbox only what touches its purpose. The
// pass itself is `vessel hear <dir>` (the runner); this file is what every reader shares: the
// table, which voices it hears, and the poke a speaker leaves for its listening siblings.

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Listen is [listen]: Model hears ("" or "off": deaf), with Prompt (the ears' instruction) and
// About (extra words); kinds (or abouts) in Skip are never lifted; Voices names the vessels it
// hears (none: every sibling folder in its sea but itself and its children).
type Listen struct {
	Model, Prompt, About string
	Skip, Voices         []string
}

// Hears says whether the vessel has ears.
func (m Manifest) Hears() bool { return m.Listen.Model != "" && m.Listen.Model != "off" }

// HearPoke is the file in a listening vessel's run folder that says "a sibling spoke": its
// live process wakes on it and hears.
const HearPoke = "hear.poke"

// Voices are the voice files the vessel in dir hears, by speaker's folder name.
func Voices(dir string, m Manifest) map[string]string {
	dir, _ = filepath.Abs(dir)
	self := filepath.Base(dir)
	ents, _ := os.ReadDir(filepath.Dir(dir))
	out := map[string]string{}
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || !m.hearsFrom(self, n) {
			continue
		}
		d := filepath.Join(filepath.Dir(dir), n)
		if sm, err := Read(d); err == nil {
			if m.Hears() && sm.Kind == "deckhand" { // a keeper does not wake for a deckhand's chatter
				continue
			}
			out[n] = sm.VoiceFile(d)
		} else if _, err := os.Stat(filepath.Join(d, "voice.log")); err == nil {
			out[n] = filepath.Join(d, "voice.log")
		}
	}
	return out
}

// Poke leaves HearPoke in the run folder of every sibling of dir that hears dir's voice (one
// that has no run folder is not living: it hears when it starts).
func Poke(dir string) {
	dir, _ = filepath.Abs(dir)
	ents, _ := os.ReadDir(filepath.Dir(dir))
	if sp, err := Read(dir); err == nil && sp.Kind == "deckhand" {
		return // a deckhand's chatter wakes no keeper
	}
	for _, e := range ents {
		d := filepath.Join(filepath.Dir(dir), e.Name())
		if !e.IsDir() || d == dir {
			continue
		}
		if m, err := Read(d); err == nil && m.Hears() && m.hearsFrom(e.Name(), filepath.Base(dir)) {
			_ = os.WriteFile(filepath.Join(d, "run", HearPoke), nil, 0o644)
		}
	}
}

// hearsFrom says whether the vessel in the folder self hears the sibling folder n.
func (m Manifest) hearsFrom(self, n string) bool {
	if n == self || strings.HasPrefix(n, self+".") || strings.HasPrefix(n, ".") {
		return false
	}
	return len(m.Listen.Voices) == 0 || slices.Contains(m.Listen.Voices, n)
}

// unquote is the text of a TOML string: a """ string as written (without a first line break).
func unquote(q string) string {
	if s, ok := strings.CutPrefix(q, `"""`); ok {
		s = strings.TrimSuffix(s, `"""`)
		return strings.TrimPrefix(strings.TrimPrefix(s, "\r"), "\n")
	}
	u, _ := strconv.Unquote(q)
	return u
}
