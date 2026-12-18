package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// SavedSession is one transcript on disk, whether or not its agent still runs.
type SavedSession struct {
	Host         string `json:"host,omitempty"`
	AgentCLI     string `json:"agent_cli"`
	SessionID    string `json:"session_id"`
	CWD          string `json:"cwd,omitempty"`
	ProjectName  string `json:"project_name,omitempty"`
	ModifiedAtMS int64  `json:"modified_at_ms"`
	SizeBytes    int64  `json:"size_bytes"`
	Transcript   string `json:"transcript_path"`
}

type sessionsOutput struct {
	GeneratedAtMS int64          `json:"generated_at_ms"`
	Hosts         []hostStatus   `json:"hosts"`
	Sessions      []SavedSession `json:"sessions"`
}

const (
	// headBytes bounds the search for a transcript's working directory.
	headBytes = 4 << 20
	// sessionsCommand asks another machine for its own transcripts only, which
	// releases without --all-hosts need to be told.
	sessionsCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; command -v agls >/dev/null || exit 127; ` +
		`case $(agls --help 2>&1) in *--all-hosts*) exec agls sessions --json;; *"agls sessions "*) exec agls sessions --json local;; ` +
		`*) echo "agls there is too old for sessions; update it" >&2; exit 1;; esac'`
	sessionsSyntax = "agls sessions [-a,--all-hosts] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]"
	sessionsHelp   = "Usage: " + sessionsSyntax + `

List every transcript on this machine, whether or not its agent is still running.

  -a, --all-hosts     also ask the other machines, over SSH
  -j, --json          print JSON
  -f, --filter-jq     keep only the sessions for which this jq expression is true,
                      such as '.project_name == "agls"' (field names as in --json)
  -t, --timeout       with -a, longest to wait for each machine (default 20s)`
)

// transcriptCWD reads the working directory a Claude Code transcript records,
// which its folder name can't be turned back into.
func transcriptCWD(path string) string {
	f, err := os.Open(path) //nolint:gosec // G304: the user's own transcripts
	if err != nil {
		return ""
	}
	defer f.Close() //nolint:errcheck // read-only file: nothing to lose
	lines := bufio.NewReader(io.LimitReader(f, headBytes))
	for {
		line, err := lines.ReadBytes('\n')
		var e struct {
			CWD string `json:"cwd"`
		}
		if json.Unmarshal(line, &e) == nil && e.CWD != "" {
			return e.CWD
		}
		if err != nil {
			return ""
		}
	}
}

// savedSessions reads both agents' transcript folders. Sub-agents' transcripts
// are left out: they belong to a session that is listed.
func savedSessions(claudeRoot, codexRoot string) ([]SavedSession, []string) {
	sessions := []SavedSession{}
	var warnings []string
	add := func(s SavedSession) {
		info, err := os.Stat(s.Transcript)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				warnings = append(warnings, err.Error())
			}
			return
		}
		s.ModifiedAtMS, s.SizeBytes = info.ModTime().UnixMilli(), info.Size()
		if s.CWD != "" {
			s.ProjectName = filepath.Base(s.CWD)
		}
		sessions = append(sessions, s)
	}
	claude, _ := filepath.Glob(filepath.Join(claudeRoot, "projects", "*", "*.jsonl"))
	for _, path := range claude {
		id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if isPlainID(id) {
			add(SavedSession{AgentCLI: "claude", SessionID: id, CWD: transcriptCWD(path), Transcript: path})
		}
	}
	codex, _ := filepath.Glob(filepath.Join(codexRoot, "sessions", "*", "*", "*", "rollout-*.jsonl"))
	for _, path := range codex {
		meta, ok := readCodexMeta(path)
		id := codexThread{meta: meta}.id()
		if ok && !meta.subagent() && isPlainID(id) {
			add(SavedSession{AgentCLI: "codex", SessionID: id, CWD: meta.CWD, Transcript: path})
		}
	}
	return sessions, warnings
}

// sortSessions groups by machine and project, newest first within a project.
func sortSessions(sessions []SavedSession) {
	slices.SortStableFunc(sessions, func(a, b SavedSession) int {
		return cmp.Or(
			cmp.Compare(boolRank(a.Host != localName), boolRank(b.Host != localName)),
			cmp.Compare(a.Host, b.Host),
			cmp.Compare(a.CWD, b.CWD),
			cmp.Compare(b.ModifiedAtMS, a.ModifiedAtMS),
		)
	})
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// listSessions is `agls sessions`.
func listSessions(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls sessions", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allHosts := allHostsFlag(flags)
	asJSON := boolFlag(flags, "json", "j", jsonHelp)
	expr := filterFlag(flags)
	timeout := timeoutFlag(flags)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, sessionsHelp) }
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	matching, err := newFilter(*expr)
	if err != nil {
		return err
	}

	statuses, sessions, answered := gather(*allHosts, newSSHRunner(*timeout), stderr, source[SavedSession]{
		command: sessionsCommand,
		local: func() ([]SavedSession, []string, error) {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, nil, err
			}
			found, warnings := savedSessions(
				envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")),
				envOr("CODEX_HOME", filepath.Join(home, ".codex")))
			return found, warnings, nil
		},
		setHost: func(s *SavedSession, host string) { s.Host = host },
	})
	if sessions, err = applyFilter(matching, sessions); err != nil {
		return err
	}
	sortSessions(sessions)

	switch {
	case *asJSON:
		err = writeJSON(stdout, sessionsOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: sessions})
	case len(sessions) > 0:
		err = printSessions(stdout, sessions, time.Now())
	case answered > 0 && matching != nil:
		_, err = fmt.Fprintln(stdout, "No sessions match the filter.")
	case answered > 0 && !*allHosts:
		_, err = fmt.Fprintln(stdout, "No transcripts on this machine. -a asks the others too.")
	case answered > 0:
		_, err = fmt.Fprintf(stdout, "No transcripts on %d machine(s).\n", answered)
	}
	if err == nil && answered == 0 {
		err = errors.New("no machine answered")
	}
	return err
}

func printSessions(w io.Writer, sessions []SavedSession, now time.Time) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// tabwriter buffers, so write errors surface from Flush.
	_, _ = fmt.Fprintln(tw, "MACHINE\tAGENT\tPROJECT\tSESSION ID\tLAST ACTIVE\tSIZE")
	for _, s := range sessions {
		ago := max(int64(now.Sub(time.UnixMilli(s.ModifiedAtMS)).Seconds()), 0)
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s ago\t%s\n",
			dash(s.Host), dash(s.AgentCLI), dash(s.CWD), dash(s.SessionID), uptime(ago), size(s.SizeBytes))
	}
	return tw.Flush()
}

func size(bytes int64) string {
	switch {
	case bytes < 1<<10:
		return fmt.Sprintf("%dB", bytes)
	case bytes < 1<<20:
		return fmt.Sprintf("%dK", bytes>>10)
	}
	return fmt.Sprintf("%.1fM", float64(bytes)/(1<<20))
}
