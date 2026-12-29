package agent

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type codexMeta struct {
	ID         string          `json:"id"`
	SessionID  string          `json:"session_id"`
	CWD        string          `json:"cwd"`
	Timestamp  time.Time       `json:"timestamp"`
	CLIVersion string          `json:"cli_version"`
	Source     json.RawMessage `json:"source"`
}

// Subagent reports whether the thread was spawned by another: its source is an
// object such as {"subagent": ...} instead of a string such as "cli".
func (m codexMeta) Subagent() bool {
	return strings.HasPrefix(strings.TrimSpace(string(m.Source)), "{")
}

type codexEvent struct {
	Type    string `json:"type"`
	Payload struct {
		Type  string `json:"type"`
		Model string `json:"model"`
	} `json:"payload"`
}

// CodexThread is a session whose rollout (transcript) file a process holds open.
type CodexThread struct {
	path    string
	Meta    codexMeta
	written time.Time
	host    int // PID holding the file
}

func (t CodexThread) Id() string {
	if t.Meta.ID != "" {
		return t.Meta.ID
	}
	return t.Meta.SessionID
}

// openThreads reads the user-started sessions among a process's open files.
func openThreads(host int, open []string) []CodexThread {
	var threads []CodexThread
	for _, path := range open {
		if !isRollout(path) {
			continue
		}
		meta, ok := ReadCodexMeta(path)
		info, err := os.Stat(path)
		if ok && err == nil && !meta.Subagent() {
			threads = append(threads, CodexThread{path: path, Meta: meta, written: info.ModTime(), host: host})
		}
	}
	return threads
}

// enrichCodex handles a Codex that runs its own session and so holds the
// rollout file itself (older releases, or --no-daemon).
func enrichCodex(s *Session, open []string) {
	var newest CodexThread
	for _, t := range openThreads(s.PID, open) {
		if newest.path == "" || t.written.After(newest.written) {
			newest = t
		}
	}
	if newest.path != "" {
		applyThread(s, newest)
	}
}

func applyThread(s *Session, t CodexThread) {
	s.SessionID, s.Transcript, s.Version = t.Id(), t.path, t.Meta.CLIVersion
	if s.CWD == "" {
		s.CWD = t.Meta.CWD
	}
	// <root>/sessions/<year>/<month>/<day>/rollout-*.jsonl
	s.ConfigRoot = filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(t.path)))))
	lines := tailLines(t.path)
	s.Model, s.Status = codexState(lines)
	// A turn long enough to push its start marker out of the tail is running.
	if info, err := os.Stat(t.path); s.Status == "" && err == nil && info.Size() > tailBytes {
		s.Status = "busy"
	}
}

// isAppServer reports whether a Codex process is a server that hosts sessions
// for other programs (terminals, IDEs) or one of its helpers.
func isAppServer(command string) bool {
	argv := strings.Fields(command)
	for i := 1; i < len(argv) && i <= 2; i++ {
		if argv[i] == "app-server" {
			return true
		}
	}
	return false
}

// A server creates a terminal's session just after the terminal starts. The
// early margin covers ps reporting elapsed time in whole seconds.
const (
	linkBefore = 5 * time.Second
	linkAfter  = 60 * time.Second
)

// linkCodex matches terminals to server-held sessions and returns the IDs it
// used. Codex records no terminal PID, so apart from `resume <id>` this is
// inferred from directory and start time, and skipped when ambiguous.
func linkCodex(terminals []*Session, threads []CodexThread) map[string]bool {
	matches := make([][]CodexThread, len(terminals))
	claims := map[string]int{}
	used := map[string]bool{}
	for i, s := range terminals {
		if s.SessionID != "" {
			continue
		}
		args := strings.Fields(s.Command)
		start := time.UnixMilli(s.StartedAtMS)
		for _, t := range threads {
			if slices.Contains(args, "resume") && slices.Contains(args, t.Id()) {
				applyThread(s, t)
				used[t.Id()] = true
				matches[i] = nil // exact; no inference needed
				break
			}
			created := t.Meta.Timestamp
			if s.CWD != "" && t.Meta.CWD == s.CWD &&
				!created.Before(start.Add(-linkBefore)) && !created.After(start.Add(linkAfter)) {
				matches[i] = append(matches[i], t)
			}
		}
		for _, t := range matches[i] {
			claims[t.Id()]++
		}
	}
	for id := range claims {
		used[id] = true
	}
	for i, s := range terminals {
		if len(matches[i]) != 1 || claims[matches[i][0].Id()] != 1 {
			continue
		}
		match := matches[i][0]
		// A later session in this directory that no terminal accounts for
		// may be where this one moved to (/new), so don't guess.
		moved := slices.ContainsFunc(threads, func(t CodexThread) bool {
			return t.Meta.CWD == s.CWD && t.Meta.Timestamp.After(match.Meta.Timestamp) && !used[t.Id()]
		})
		if !moved {
			applyThread(s, match)
			s.SessionMatch = "inferred"
		}
	}
	linked := map[string]bool{}
	for _, s := range terminals {
		if s.SessionID != "" {
			linked[s.SessionID] = true
		}
	}
	return linked
}

func isRollout(path string) bool {
	base := filepath.Base(path)
	return strings.HasPrefix(base, "rollout-") && strings.HasSuffix(base, ".jsonl")
}

// ReadCodexMeta reads the session_meta record on a rollout's first line, which
// embeds the system prompt and so can be long.
func ReadCodexMeta(path string) (codexMeta, bool) {
	f, err := os.Open(path) //nolint:gosec // G304: a session file the agent process holds open
	if err != nil {
		return codexMeta{}, false
	}
	defer f.Close() //nolint:errcheck // read-only file: nothing to lose
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil {
		return codexMeta{}, false
	}
	var e struct {
		Type    string    `json:"type"`
		Payload codexMeta `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil || e.Type != "session_meta" {
		return codexMeta{}, false
	}
	return e.Payload, true
}

// codexState finds the newest model and whether a turn is in progress. Either
// is empty if the lines don't say.
func codexState(lines [][]byte) (model, status string) {
	for i := len(lines) - 1; i >= 0 && (model == "" || status == ""); i-- {
		var e codexEvent
		if json.Unmarshal(lines[i], &e) != nil {
			continue
		}
		if e.Type == "turn_context" && model == "" {
			model = e.Payload.Model
		}
		if e.Type == "event_msg" && status == "" {
			switch e.Payload.Type {
			case "task_started":
				status = "busy"
			case "task_complete", "turn_aborted":
				status = "idle"
			}
		}
	}
	return model, status
}
