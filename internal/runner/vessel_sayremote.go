package runner

// A say to a remote vessel: a name in maren's [remote_vessels] (maren config set
// vessel.<name>.url) that is not a vessel here. The maren beside this vessel sends it, as
// `maren say <name>` does (maren's remote say: POST <url>/say, the
// bearer token <name>-token from maren's keyring, the reply kept in the remote's voice.log).
// The vessel cannot import maren (maren imports the vessel) nor copy its keyring, so it asks
// maren; the remote answers in the same call, so its reply is the say's result.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

// marenBeside is the maren beside this vessel.
func marenBeside() string {
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "maren")
}

// marenRemote: is name a remote vessel in maren's config (tests replace it)?
var marenRemote = func(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, marenBeside(), "config", "get", "vessel."+name+".url").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// marenSay posts text of kind to the remote vessel name by maren and returns its reply
// (tests replace it). maren waits up to 120 s for the reply.
var marenSay = func(name, kind, text string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, marenBeside(), "say", name, "--as", kind, "--file", "-")
	c.Stdin = strings.NewReader(text)
	var errOut strings.Builder
	c.Stderr = &errOut
	out, err := c.Output()
	if err != nil {
		return strings.TrimSpace(string(out)), fmt.Errorf("%s: %w %s", name, err, strings.TrimSpace(errOut.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// sayRemoteVessel says text to the remote vessel to, a line in the own voice, and returns its reply.
func sayRemoteVessel(dir string, m vessel.Manifest, to string, k msg.Kind, text string) (string, error) {
	reply, err := marenSay(to, string(k), text)
	if err != nil {
		if reply != "" {
			err = fmt.Errorf("%w\n%s", err, reply)
		}
		return "", fmt.Errorf("%s (a remote vessel) is not reached: %w", to, err)
	}
	if err := msg.AppendVoice(m.VoiceFile(dir), time.Now(), msg.Message{Kind: k, From: m.Name, To: to, Text: text}); err != nil {
		return "", err
	}
	vessel.Poke(dir)
	return "delivered to " + to + " (a remote vessel; don't send again); it answered:\n" + reply, nil
}
