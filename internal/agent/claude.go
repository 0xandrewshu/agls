package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// startSlackMS allows for ps reporting elapsed time in whole seconds.
const startSlackMS = 5000

// claudeRecord is the part of <config>/sessions/<pid>.json that we use. Claude
// Code keeps one per running process and rewrites it when the session changes.
type claudeRecord struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
	ProcStart string `json:"procStart"` // on Linux, what startTicks returns; a date on macOS
	Version   string `json:"version"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Kind      string `json:"kind"` // "bg" for a background session
}

// enrichClaude fills in what the process's record says. ticks is its startTicks.
func enrichClaude(s *Session, root, ticks string) {
	data, err := os.ReadFile(filepath.Join(root, "sessions", strconv.Itoa(s.PID)+".json")) //nolint:gosec // G304: the user's own config dir
	if err != nil {
		return
	}
	var r claudeRecord
	if json.Unmarshal(data, &r) != nil || !r.matches(s.PID, s.StartedAtMS, ticks) {
		return
	}
	// The record is this process's, so if ps puts the start later, ps is wrong.
	if late := s.StartedAtMS - r.StartedAt; r.StartedAt > 0 && late > startSlackMS {
		s.StartedAtMS -= late
		s.ElapsedSecs += late / 1000
	}
	s.SessionID, s.Name, s.Status, s.Version = r.SessionID, r.Name, r.Status, r.Version
	s.ConfigRoot = root
	if r.Kind == "bg" {
		s.Background, s.TTY = true, ""
	}
	if r.CWD != "" {
		s.CWD = r.CWD
	}
	// The ID becomes part of a glob, so reject anything but a plain name.
	if !IsPlainID(r.SessionID) {
		return
	}
	matches, _ := filepath.Glob(filepath.Join(root, "projects", "*", r.SessionID+".jsonl"))
	if len(matches) == 0 {
		return
	}
	s.Transcript = matches[0]
	s.Model = claudeModel(tailLines(s.Transcript))
}

// matches rejects a record left behind by an earlier process with the same PID.
// It goes by start ticks if both sides have them. The time ps gives is only a
// fallback: on Linux it's counted from boot by a clock that can stop while the
// machine sleeps, as under WSL, which makes a process look hours too young.
func (r claudeRecord) matches(pid int, procStartMS int64, ticks string) bool {
	if r.PID != pid {
		return false
	}
	if _, err := strconv.ParseUint(r.ProcStart, 10, 64); err == nil && ticks != "" {
		return r.ProcStart == ticks
	}
	return r.StartedAt >= procStartMS-startSlackMS
}

const plainIDChars = "-_0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

func IsPlainID(id string) bool {
	for _, c := range id {
		if !strings.ContainsRune(plainIDChars, c) {
			return false
		}
	}
	return id != ""
}

// claudeModel returns the model of the newest main-conversation reply.
func claudeModel(lines [][]byte) string {
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &e) != nil {
			continue
		}
		// "<synthetic>" marks messages Claude Code wrote itself, e.g. errors.
		if e.Type == "assistant" && !e.IsSidechain && e.Message.Model != "" && e.Message.Model != "<synthetic>" {
			return e.Message.Model
		}
	}
	return ""
}
