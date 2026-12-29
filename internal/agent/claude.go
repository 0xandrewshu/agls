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
	Version   string `json:"version"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Kind      string `json:"kind"` // "bg" for a background session
}

func enrichClaude(s *Session, root string) {
	data, err := os.ReadFile(filepath.Join(root, "sessions", strconv.Itoa(s.PID)+".json")) //nolint:gosec // G304: the user's own config dir
	if err != nil {
		return
	}
	var r claudeRecord
	if json.Unmarshal(data, &r) != nil || !r.matches(s.PID, s.StartedAtMS) {
		return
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
func (r claudeRecord) matches(pid int, procStartMS int64) bool {
	return r.PID == pid && r.StartedAt >= procStartMS-startSlackMS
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
