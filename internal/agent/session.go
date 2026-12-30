// Package agent finds the running agents and reads what their state files say.
package agent

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"time"

	"agls/internal/cli"
)

// Session is one running agent process. Unknown values are omitted.
type Session struct {
	Host        string  `json:"host,omitempty"` // the machine, set by listAgents
	AgentCLI    string  `json:"agent_cli"`
	PID         int     `json:"pid"`
	PPID        int     `json:"ppid"`
	TTY         string  `json:"tty,omitempty"`
	Command     string  `json:"command"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemMB       int     `json:"mem_mb"`
	StartedAtMS int64   `json:"started_at_ms"`
	ElapsedSecs int64   `json:"elapsed_secs"`
	CWD         string  `json:"cwd,omitempty"`
	ProjectName string  `json:"project_name,omitempty"`
	GitBranch   string  `json:"git_branch,omitempty"`
	SessionID   string  `json:"session_id,omitempty"`
	// SessionMatch is "inferred" when the session was matched to the process by
	// directory and start time rather than recorded by the agent.
	SessionMatch string `json:"session_match,omitempty"`
	// Background marks a session with no terminal of its own: a Claude Code
	// background session, or a busy Codex one, whose process fields then describe
	// the server hosting it.
	Background bool    `json:"background,omitempty"`
	Name       string  `json:"name,omitempty"`
	Status     string  `json:"status,omitempty"`
	Model      string  `json:"model,omitempty"`
	Version    string  `json:"version,omitempty"`
	ConfigRoot string  `json:"config_root,omitempty"`
	Transcript string  `json:"transcript_path,omitempty"`
	Children   []Child `json:"children"`
}

// Child is a descendant process of an agent, such as a shell or MCP server.
type Child struct {
	PID     int    `json:"pid"`
	Command string `json:"command"`
	MemKB   int    `json:"mem_kb"`
}

// Collect finds agent processes and fills in what each one's state files say.
// Warnings report missing information that doesn't prevent listing the agents.
func Collect(now time.Time) ([]Session, []string, error) {
	sessions, warnings, _, err := CollectAgents(now)
	return sessions, warnings, err
}

// CollectAgents is collect, and also returns why running Codex agents may have
// no session ID: only their open files say which session each one has.
func CollectAgents(now time.Time) (sessions []Session, warnings []string, codexErr, err error) {
	procs, err := listProcs()
	if err != nil {
		return nil, nil, nil, err
	}
	agents := FindAgents(procs)
	pids := make([]int, len(agents))
	for i, a := range agents {
		pids[i] = a.Proc.PID
	}

	files, err := openFiles(pids)
	if err != nil {
		warnings = append(warnings, "working directories and Codex sessions unavailable: "+err.Error())
		if slices.ContainsFunc(agents, func(a agent) bool { return a.cli == "codex" }) {
			codexErr = err
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		warnings = append(warnings, err.Error())
	}
	claudeRoot := cli.EnvOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	sessions = make([]Session, 0, len(agents))
	var threads []CodexThread
	hosts := map[int]Session{}
	for _, a := range agents {
		p := a.Proc
		s := Session{
			AgentCLI:    a.cli,
			PID:         p.PID,
			PPID:        p.PPID,
			TTY:         p.TTY,
			Command:     p.Command,
			CPUPercent:  p.CPUPercent,
			MemMB:       p.RSSKB / 1024,
			StartedAtMS: now.Add(-p.Elapsed).UnixMilli(),
			ElapsedSecs: int64(p.Elapsed.Seconds()),
			CWD:         files[p.PID].cwd,
			Children:    descendants(procs, p.PID),
		}
		if a.cli == "codex" && isAppServer(p.Command) {
			threads = append(threads, openThreads(p.PID, files[p.PID].paths)...)
			hosts[p.PID] = s
			continue
		}
		switch a.cli {
		case "claude":
			enrichClaude(&s, claudeRoot, startTicks(p.PID))
			if isUnusedSpare(s) {
				continue
			}
		case "codex":
			enrichCodex(&s, files[p.PID].paths)
		}
		sessions = append(sessions, s)
	}
	sessions = addCodexServerSessions(sessions, hosts, threads)
	addProjects(sessions)
	return sessions, warnings, codexErr, nil
}

// addCodexServerSessions attaches server-held sessions to their terminals and
// lists any others that are busy. Idle ones are left out: the server keeps a
// session loaded after its terminal closes.
func addCodexServerSessions(sessions []Session, hosts map[int]Session, threads []CodexThread) []Session {
	var terminals []*Session
	for i := range sessions {
		if sessions[i].AgentCLI == "codex" {
			terminals = append(terminals, &sessions[i])
		}
	}
	linked := linkCodex(terminals, threads)
	for _, t := range threads {
		if linked[t.Id()] {
			continue
		}
		s := hosts[t.host]
		s.CWD, s.TTY, s.Background = t.Meta.CWD, "", true
		applyThread(&s, t)
		if s.Status == "busy" {
			sessions = append(sessions, s)
		}
	}
	return sessions
}

// SortAgents groups by machine, then sorts by working directory. Agents in the
// same one are in order of session ID, then PID, so that the order is stable.
func SortAgents(sessions []Session) {
	slices.SortStableFunc(sessions, func(a, b Session) int {
		return cmp.Or(
			cli.CompareMachines(a.Host, b.Host),
			cli.CompareKnown(a.CWD, b.CWD),
			cli.CompareKnown(a.SessionID, b.SessionID),
			cmp.Compare(a.PID, b.PID),
		)
	})
}
