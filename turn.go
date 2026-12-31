package vessel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/havluma/oar"
)

// A turn is one turn of a vessel that carries a whole conversation, run as a process of its
// own: `vessel run --turn <folder> <vessel dir>` (havluma/vessel's command). An orchestrator
// that runs a long conversation turn by turn writes the turn's folder: turn.json (Turn) and,
// while it runs, add.jsonl (messages added to the running turn, one Added per line) and stop
// (its presence asks the turn to stop). The turn writes events.jsonl (one TurnLine per line,
// as they come) and, at the end, result.json (TurnResult).

// The files of a turn's folder.
const (
	TurnFile   = "turn.json"
	AddFile    = "add.jsonl"
	StopFile   = "stop"
	EventsFile = "events.jsonl"
	ResultFile = "result.json"
)

// Turn is what one turn works with: its prompt, its folders and lines (as oar.Config has
// them), its conversation file, and the runner's own tools as commands.
type Turn struct {
	Prompt string
	// Dir is the working folder; the rest are oar.Config's fields of the same names.
	Dir                                                         string
	WriteDirs, ReadDirs, Protect, Allow, Secrets, Look, Trusted []string
	// Program is the caller's command (oar.Config.Program), named in refusals.
	Program string
	// Env are more variables for the commands (never a model key: they are dropped).
	Env []string
	// Model is the turn's model; empty: its vessel.toml's ([needs] model, vessel.ModelOf).
	Model, Thinking, Intro, Guide string
	// Providers name the provider of a "provider/model" Model by protocol (oar.Provider):
	// they add to or override the runner's settings for this turn. A key is never here: the
	// process gets it in its environment, under the provider's KeyEnv.
	Providers                map[string]oar.Provider `json:",omitempty"`
	Skills, ToolDirs         []string
	Checkpoint, Search, Keep bool
	// ReadOnly gives the turn only tools that look (oar.Config.ReadOnly).
	ReadOnly bool `json:",omitempty"`
	// Conversation is the conversation file (its history, compacted in place); Anchors
	// and Marks as in oar.Config.
	Conversation, Anchors, Marks string
	MaxTokens                    int
	// Jobs: calls that take long go on away (oar.Jobs).
	Jobs *TurnJobs `json:",omitempty"`
	// Tools are the runner's tools: each runs Argv with the call's input (JSON) on its
	// standard input; what it prints is the result, a failing exit an error.
	Tools []TurnTool
	// Serial holds changes one at a time across turns that run at once (Config.Serial).
	Serial *TurnSerial `json:",omitempty"`
	// Limit is the most the turn may take (0: no time limit).
	Limit time.Duration
	// CacheTTL is how long the model keeps the cached prompt (oar.Config.CacheTTL):
	// "" the API's default (5 minutes), "1h" an hour.
	CacheTTL string `json:",omitempty"`
	// Inbox is a folder of messages (*.md, oldest first by name) that reach the turn while
	// it runs, between its steps; a message the turn took is removed, one it did not waits.
	Inbox string `json:",omitempty"`
	// Words is the About of the turn's words in the voice (msg.Words); "": its folder's name.
	Words string `json:",omitempty"`
}

// TurnJobs are oar.Jobs as a turn file has them.
type TurnJobs struct {
	Dir    string
	After  time.Duration
	Runner []string
}

// TurnTool is one of the runner's tools. Act is the act it serves (FORMAT.md, [allowed]
// acts): the runner offers it only when the vessel's manifest allows that act, and refuses
// it otherwise. A tool without an act is the orchestrator's own and is offered as it is.
type TurnTool struct {
	Name, Description string
	InputSchema       json.RawMessage
	Argv              []string
	Act               string `json:",omitempty"`
}

// TurnSerial is the lock that holds a call that changes something: a file (its holder's
// pid and start time in it, "<pid> <unix nanoseconds>"; a holder that is gone leaves it
// to the next). Free tools never take it; a bash call takes it only when its command
// matches Acts (a regular expression; "" or invalid: every bash call). Wait is the most a
// call waits for it.
type TurnSerial struct {
	Lock string
	Free []string
	Acts string
	Wait time.Duration
}

// TurnLine is one line of events.jsonl: an oar.Event or an oar.Trace (a step: a request,
// a tool, its usage), as JSON.
type TurnLine struct {
	Event json.RawMessage `json:",omitempty"`
	Trace json.RawMessage `json:",omitempty"`
}

// Added is a message added to the running turn (ID is the runner's, given back).
type Added struct {
	ID, Text string
}

// TurnResult is how a turn ended: its answer, or why not (NotStarted: it never reached
// the model, e.g. no credentials).
type TurnResult struct {
	Final      string
	Error      string `json:",omitempty"`
	NotStarted bool   `json:",omitempty"`
	// Limit: the turn stopped cleanly at its limit (oar.ErrLimit); Final says what is
	// done and what is left.
	Limit bool `json:",omitempty"`
}

// WriteTurn writes t as the turn file of folder (made when missing).
func WriteTurn(folder string, t Turn) error {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	return writeJSON(filepath.Join(folder, TurnFile), t)
}

// ReadTurn reads the turn file of folder.
func ReadTurn(folder string) (Turn, error) {
	var t Turn
	b, err := os.ReadFile(filepath.Join(folder, TurnFile))
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(b, &t)
}

// WriteResult writes how the turn in folder ended (at once, never half).
func WriteResult(folder string, r TurnResult) error {
	return writeJSON(filepath.Join(folder, ResultFile), r)
}

// ReadResult reads how the turn in folder ended (an error while it has not).
func ReadResult(folder string) (TurnResult, error) {
	var r TurnResult
	b, err := os.ReadFile(filepath.Join(folder, ResultFile))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

// AddToTurn adds a message to the turn running in folder.
func AddToTurn(folder string, a Added) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(folder, AddFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// StopTurn asks the turn running in folder to stop.
func StopTurn(folder string) error {
	return os.WriteFile(filepath.Join(folder, StopFile), nil, 0o600)
}

func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}
