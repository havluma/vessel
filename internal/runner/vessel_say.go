package runner

// vessel say: one vessel's message to another, under the common rule (a child speaks to its
// parent only, but a deckhand also its own children and keepers; a keeper to keepers, its own children and the harbor; only the harbor to the captain).

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

const (
	HarborEnv = "VESSEL_HARBOR" // the harbor's folder: a say to harbor goes to its run/inbox
	HopEnv    = "VESSEL_HOP"    // set in a turn that heard lifted lines (hop 1): its says are hop 2
)

// sayCmd is `vessel say <to> [--as kind] <text>`, said by $VESSEL_NAME of $VESSEL_SEA.
func (a *app) sayCmd(args []string) error {
	fs := a.flags("say")
	as := fs.String("as", "tell", "the message's kind: ask, tell, ripple, done or unsure")
	var words []string
	for len(args) > 0 { // flags before, between or after the words
		if err := parse(fs, args); err != nil {
			return err
		}
		if args = fs.Args(); len(args) > 0 {
			words, args = append(words, args[0]), args[1:]
		}
	}
	from, sea := a.env(NameEnv), a.env(SeaEnv)
	if len(words) < 2 {
		return usageError{"vessel say <to> [--as kind] <text>"}
	}
	if from == "" || sea == "" {
		return fmt.Errorf("vessel say is a vessel's act: $%s and $%s name who says it", NameEnv, SeaEnv)
	}
	out, err := a.say(filepath.Join(sea, from), words[0], *as, strings.Join(words[1:], " "))
	if err == nil {
		fmt.Fprintln(a.out, out)
	}
	return err
}

// say gives text from the vessel in dir to the vessel to: in its run/inbox, a line in the own
// voice (said to it: its ears skip it, listeners are poked), and it lives (vessel up). A say of
// kind done, once delivered, drops the sayer's own waits (not those for its children); a harbor keeps them.
func (a *app) say(dir, to, kind, text string) (out string, err error) {
	k, ok := vessel.KindOf(kind)
	text = strings.TrimSpace(text)
	if !ok || text == "" {
		return "", fmt.Errorf("say needs a text and a kind of: ask, tell, ripple, done, unsure (not %q)", kind)
	}
	dir, _ = filepath.Abs(dir)
	m, err := vessel.Read(dir)
	if err != nil {
		return "", err
	}
	defer func() {
		if err == nil && k == msg.Done && m.Kind != HarborKind {
			dropOwnWaits(dir)
		}
	}()
	from, to := filepath.Base(dir), strings.TrimSpace(to)
	sea := filepath.Dir(dir)
	if m.Kind == HarborKind { // the harbor's folder is beside the sea, not in it
		sea = cmp.Or(a.env(SeaEnv), sea)
	}
	parent, tdir := parentOf(dir), filepath.Join(sea, to)
	re := a.thread // the thread it descends from, in its head ("" none)
	for _, s := range siblings(m) {
		if sameName(s.name, to) {
			return sayRemote(dir, m, m.Name, s, k, text, re)
		}
	}
	if rest, ok := strings.CutPrefix(to, m.Name+"-"); ok && m.Kind == HarborKind && !exists(tdir) { // a voice line writes "·" as "-": a sibling harbor's name
		to = m.Name + "·" + rest
	}
	if m.Kind == HarborKind && strings.Contains(to, "·") && !exists(tdir) { // a sibling harbor follows this voice (it opens the link)
		return "delivered to " + to + " in your voice (don't send again): it follows it and answers in a turn of its own", msg.AppendVoice(m.VoiceFile(dir), time.Now(), msg.Message{Kind: k, From: m.Name, To: to, About: re, Text: text})
	}
	if hdir := a.env(HarborEnv); m.Kind == DeckhandKind && parent == "harbor" && hdir != "" && !exists(tdir) { // a deckhand's say to a sibling harbor goes as its parent harbor's own: over the link to one it lists, else in its voice
		if hm, err := vessel.Read(hdir); err == nil && hm.Kind == HarborKind {
			if rest, ok := strings.CutPrefix(to, hm.Name+"-"); ok {
				to = hm.Name + "·" + rest
			}
			sibs := siblings(hm)
			i := slices.IndexFunc(sibs, func(s sibling) bool { return sameName(s.name, to) })
			if i >= 0 || strings.Contains(to, "·") {
				if a.env(HopEnv) != "" {
					return "", fmt.Errorf("refused: this turn heard lines on the sea (hop 1); a say now is hop 2 and is not delivered")
				}
				if i >= 0 {
					return sayRemote(hdir, hm, m.Name, sibs[i], k, text, re)
				}
				return "delivered to " + to + " in your voice (don't send again): it follows it and answers in a turn of its own", msg.AppendVoice(hm.VoiceFile(hdir), time.Now(), msg.Message{Kind: k, From: m.Name, To: to, About: re, Text: text})
			}
		}
	}
	_, terr := vessel.Read(tdir)
	refuse, far := "", false
	switch {
	case isPerson(to):
		refuse = "only the harbor speaks to the captain"
	case parent != "" && to != parent && m.Kind != DeckhandKind: // a deckhand may say beside its parent (its own children, keepers)
		refuse = "a child speaks to its parent only (" + parent + ")"
	case to == "harbor":
		if tdir = a.env(HarborEnv); tdir == "" {
			return "", fmt.Errorf("no harbor here ($%s)", HarborEnv)
		}
	case to == from || filepath.Base(tdir) != to || terr != nil:
		if far = to != from && !strings.ContainsAny(to, `/\`) && marenRemote(to); !far { // a local vessel of the name goes first
			return "", fmt.Errorf("no vessel %q beside %s", to, from)
		}
	case parentOf(tdir) != "" && parentOf(tdir) != from && to != parent:
		refuse = to + " is a child of " + parentOf(tdir) + ": speak to its parent"
	}
	if refuse == "" && a.env(HopEnv) != "" {
		refuse = "this turn heard lines on the sea (hop 1); a say now is hop 2 and is not delivered: say it in your own voice; your answer already reaches whoever asked this turn, so don't mention this refusal"
	}
	if refuse != "" {
		return "", fmt.Errorf("refused: %s", refuse)
	}
	if far {
		return sayRemoteVessel(dir, m, to, k, text)
	}
	if err := addInbox(filepath.Join(tdir, "run", "inbox"), msg.Message{Kind: k, From: from, About: re, Text: text}.String()); err != nil {
		return "", err
	}
	if err := msg.AppendVoice(m.VoiceFile(dir), time.Now(), msg.Message{Kind: k, From: m.Name, To: to, About: re, Text: text}); err != nil {
		return "", err
	}
	vessel.Poke(dir)
	if to != "harbor" { // the harbor's own process lives by its window
		if _, err := a.upFrom(dir, tdir); err != nil {
			return "", fmt.Errorf("in %s's inbox, but it does not live: %w", to, err)
		}
	}
	return "delivered to " + to + " (don't send again): it answers in a turn of its own", nil
}
