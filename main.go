// Command agls lists the Claude Code and Codex agents running on this machine
// and on others it reaches over SSH. It runs on macOS or Linux. Listing and
// tracing only read: ps, lsof, git, ssh to the other machines and the agents'
// own state directories. Only `update` writes, by replacing the agls binary,
// `init`, which creates the config file, and `summary`, which keeps its summaries
// in agls's own cache folder, as `tui` does. Only `summary` and `tui` send
// conversations anywhere, through `claude`, if enable_ai is on.
package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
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
	// Background marks a session working with no terminal attached; the process
	// fields then describe the server hosting it.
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

// version is set by the release build (utils/release/internal/release-build.sh).
var version = "dev"

func main() {
	var name string
	if len(os.Args) > 1 {
		name = os.Args[1]
	}
	commands := map[string]func([]string, io.Writer, io.Writer) error{
		"agents": listAgents, "sessions": listSessions, "trace": trace, "live": liveTraces, "summary": summary, "tui": tui, "init": initConfig,
		"version": versionCommand, "update": update,
		"help": help, "jq": jqRecipes,
		"traces": oldTraces,
	}
	command, ok := commands[name]
	switch {
	case ok:
	case name == "--help" || name == "-help" || name == "-h":
		fmt.Fprintln(os.Stderr, usage)
		return
	default:
		// There is no default command. The error goes last, where an older agls
		// asking over SSH picks it up. Not exit 127: it reads that as "not
		// installed".
		fmt.Fprintln(os.Stderr, usage)
		if name == "" {
			fmt.Fprintln(os.Stderr, "\nagls: no command given")
		} else {
			fmt.Fprintf(os.Stderr, "\nagls: command not found: %s\n", dash(name))
		}
		os.Exit(2)
	}
	switch err := command(os.Args[2:], os.Stdout, os.Stderr); {
	case errors.Is(err, flag.ErrHelp):
	case err != nil:
		fmt.Fprintln(os.Stderr, "agls:", err)
		os.Exit(1)
	}
}

// collect finds agent processes and fills in what each one's state files say.
// Warnings report missing information that doesn't prevent listing the agents.
func collect(now time.Time) ([]Session, []string, error) {
	sessions, warnings, _, err := collectAgents(now)
	return sessions, warnings, err
}

// collectAgents is collect, and also returns why running Codex agents may have
// no session ID: only their open files say which session each one has.
func collectAgents(now time.Time) (sessions []Session, warnings []string, codexErr, err error) {
	procs, err := listProcs()
	if err != nil {
		return nil, nil, nil, err
	}
	agents := findAgents(procs)
	pids := make([]int, len(agents))
	for i, a := range agents {
		pids[i] = a.proc.PID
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
	claudeRoot := envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	sessions = make([]Session, 0, len(agents))
	var threads []codexThread
	hosts := map[int]Session{}
	for _, a := range agents {
		p := a.proc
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
			enrichClaude(&s, claudeRoot)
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
func addCodexServerSessions(sessions []Session, hosts map[int]Session, threads []codexThread) []Session {
	var terminals []*Session
	for i := range sessions {
		if sessions[i].AgentCLI == "codex" {
			terminals = append(terminals, &sessions[i])
		}
	}
	linked := linkCodex(terminals, threads)
	for _, t := range threads {
		if linked[t.id()] {
			continue
		}
		s := hosts[t.host]
		s.CWD, s.TTY, s.Background = t.meta.CWD, "", true
		applyThread(&s, t)
		if s.Status == "busy" {
			sessions = append(sessions, s)
		}
	}
	return sessions
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// localName is what this machine is called in listings.
const localName = "local"

const (
	fullHelp = "add the PID, UPTIME, MEM and MODEL columns to the table"
	rawHelp  = "show full paths, and times and sizes as plain numbers"
	jsonHelp = "print JSON instead of a table"
	noMatch  = "No agents match the filter."
)

// filterFlag defines --filter-jq and its shorthand.
func filterFlag(flags *flag.FlagSet) *string {
	expr := flags.String("filter-jq", "", filterHelp)
	flags.StringVar(expr, "f", "", "short for --filter-jq")
	return expr
}

// boolFlag defines a flag and its one-letter shorthand.
func boolFlag(flags *flag.FlagSet, long, short, help string) *bool {
	value := flags.Bool(long, false, help)
	flags.BoolVar(value, short, false, "short for --"+long)
	return value
}

// sortAgents groups by machine, then sorts by working directory. Agents in the
// same one are in order of session ID, then PID, so that the order is stable.
func sortAgents(sessions []Session) {
	slices.SortStableFunc(sessions, func(a, b Session) int {
		return cmp.Or(
			compareMachines(a.Host, b.Host),
			compareKnown(a.CWD, b.CWD),
			compareKnown(a.SessionID, b.SessionID),
			cmp.Compare(a.PID, b.PID),
		)
	})
}

func printTable(w io.Writer, sessions []Session, full, raw bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// tabwriter buffers, so write errors surface from Flush.
	_, _ = fmt.Fprintln(tw, strings.Join(tableHeader(full, raw), "\t"))
	home := userHome()
	for i, s := range sessions {
		_, _ = fmt.Fprintln(tw, strings.Join(tableRow(i+1, s, home, full, raw), "\t"))
	}
	return tw.Flush()
}

func tableHeader(full, raw bool) []string {
	up := "UPTIME"
	if raw {
		up = "UPTIME (s)"
	}
	return columns(full, "#", "MACHINE", "AGENT", "PID", "STATUS", up, "MEM", "MODEL", "SESSION ID", "BRANCH", "CWD")
}

func tableRow(number int, s Session, home string, full, raw bool) []string {
	up, cwd := uptime(s.ElapsedSecs), tablePath(s.CWD, home)
	if raw {
		up, cwd = strconv.FormatInt(s.ElapsedSecs, 10), s.CWD
	}
	machine := s.Host
	if machine == "" {
		machine = localName
	}
	return columns(full, strconv.Itoa(number), dash(machine), dash(s.AgentCLI), strconv.Itoa(s.PID), dash(s.Status),
		up, fmt.Sprintf("%dM", s.MemMB), dash(s.Model), dash(s.SessionID), dash(s.GitBranch), dash(cwd))
}

// columns takes every cell and, unless full, drops PID, UPTIME, MEM and MODEL.
func columns(full bool, number, machine, agent, pid, status, up, mem, model, id, branch, cwd string) []string {
	if full {
		return []string{number, machine, agent, pid, status, up, mem, model, id, branch, cwd}
	}
	return []string{number, machine, agent, status, id, branch, cwd}
}

// dash fills empty cells and strips control characters, so a hostile branch or
// directory name can't send escape sequences to the terminal.
func dash(s string) string {
	if s == "" {
		return "-"
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}

func uptime(secs int64) string {
	switch {
	case secs < 60:
		return strconv.FormatInt(secs, 10) + "s"
	case secs < 3600:
		return fmt.Sprintf("%dm", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh%02dm", secs/3600, secs%3600/60)
	}
	return fmt.Sprintf("%dd%02dh", secs/86400, secs%86400/3600)
}
