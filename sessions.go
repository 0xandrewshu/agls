package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
	// Live is whether a running agent has the session open, as far as agls can
	// tell: a Codex terminal can't always be matched to its session. It's nil if
	// the running agents, or a Codex agent's open files, couldn't be listed, or that
	// machine's agls is too old.
	Live *bool `json:"live,omitempty"`
}

type sessionsOutput struct {
	GeneratedAtMS int64          `json:"generated_at_ms"`
	Hosts         []hostStatus   `json:"hosts"`
	Sessions      []SavedSession `json:"sessions"`
}

const (
	// headBytes bounds the search for a transcript's working directory.
	headBytes = 4 << 20
	// sessionsCommand asks another machine for its own transcripts only, whatever
	// its config says. Releases without --all-hosts need to be told "local".
	sessionsCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; command -v agls >/dev/null || exit 127; ` +
		`case $(agls --help 2>&1) in *--all-hosts*) exec agls sessions --json --all-hosts=false;; *"agls sessions "*) exec agls sessions --json local;; ` +
		`*) echo "agls there is too old for sessions; update it" >&2; exit 1;; esac'`
	sessionsSyntax = "agls sessions [-a,--all-hosts | -H,--host HOST | -c,--current] [-r,--raw] [-j,--json]" +
		syntaxBreak + "[-s,--sort project|last_active|session_id] [-f,--filter-jq EXPR] [-t,--timeout 20s]"
	sessionsHelp = "Usage: " + sessionsSyntax + `

List every transcript on this machine, whether or not its agent is still running.

With "always_all_hosts = true" in the config file, -a is the default, except with -c; -a=false
asks only this machine.

In --json, "live" is whether a running agent has the session open. It's left out if that isn't
known, and the machine's "live_error" under "hosts" says why.

  -a, --all-hosts     also ask the other machines, over SSH
  -H, --host          ask only one machine: a name from the MACHINE column or an SSH
                      destination; "local" is this one. Not with -a
  -c, --current       keep only the live sessions (a running agent has them open) in the
                      current directory itself, not its subdirectories. Only on this
                      machine: not with -a or -H
  -s, --sort          sort each machine's sessions by project (the default; most recently
                      active first in each), last_active (most recent first) or session_id
  -r, --raw           show full paths, LAST ACTIVE in seconds and SIZE in bytes
  -j, --json          print JSON
  -f, --filter-jq     keep only the sessions for which this jq expression is true, such as
                      '.project_name == "agls"' (field names as in --json)
  -t, --timeout       with -a or -H, longest to wait for each machine (default 20s)`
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

// markLive sets Live on the sessions that a running agent has open. Unless
// codexKnown, running Codex agents may have no session ID, so Live stays nil on
// the Codex sessions that none is known to have open.
func markLive(sessions []SavedSession, running []Session, codexKnown bool) {
	type key struct{ cli, id string }
	open := map[key]bool{}
	for _, r := range running {
		open[key{r.AgentCLI, r.SessionID}] = true
	}
	for i, s := range sessions {
		live := open[key{s.AgentCLI, s.SessionID}]
		if live || codexKnown || s.AgentCLI != "codex" {
			sessions[i].Live = &live
		}
	}
}

// The values of --sort.
const (
	sortByProject    = "project"
	sortByLastActive = "last_active"
	sortByID         = "session_id"
)

// sortSessions groups by machine, then sorts by project and newest first within
// it, by newest first alone, or by session ID. The rest only makes the order
// stable.
func sortSessions(sessions []SavedSession, by string) {
	slices.SortStableFunc(sessions, func(a, b SavedSession) int {
		var project, newer int
		if by == sortByProject {
			project = compareKnown(a.CWD, b.CWD)
		}
		if by != sortByID {
			newer = cmp.Compare(b.ModifiedAtMS, a.ModifiedAtMS)
		}
		return cmp.Or(
			compareMachines(a.Host, b.Host),
			project,
			newer,
			compareKnown(a.SessionID, b.SessionID),
			cmp.Compare(a.AgentCLI, b.AgentCLI),
			cmp.Compare(a.Transcript, b.Transcript),
		)
	})
}

// listSessions is `agls sessions`.
func listSessions(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls sessions", flag.ContinueOnError)
	flags.SetOutput(stderr)
	allHosts := allHostsFlag(flags)
	host := hostFlag(flags)
	current := currentFlag(flags)
	sortBy := flags.String("sort", sortByProject, "sort by project, last_active or session_id")
	flags.StringVar(sortBy, "s", sortByProject, "short for --sort")
	raw := boolFlag(flags, "raw", "r", rawHelp)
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
	if !slices.Contains([]string{sortByProject, sortByLastActive, sortByID}, *sortBy) {
		return fmt.Errorf("--sort must be %s, %s or %s, not %q", sortByProject, sortByLastActive, sortByID, *sortBy)
	}
	matching, err := newFilter(*expr)
	if err != nil {
		return err
	}

	var dirs []string
	if *current {
		if dirs, err = currentDirs(); err != nil {
			return err
		}
	}

	var liveError string // this machine's
	if err := chooseHosts(flags, allHosts, stderr); err != nil {
		return err
	}
	statuses, sessions, answered, _ := gather(*allHosts, *host, newSSHRunner(context.Background(), *timeout), stderr, source[SavedSession]{
		command: sessionsCommand,
		local: func() ([]SavedSession, []string, error) {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, nil, err
			}
			found, warnings := savedSessions(
				envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")),
				envOr("CODEX_HOME", filepath.Join(home, ".codex")))
			running, notes, codexErr, err := collectAgents(time.Now())
			if err == nil {
				markLive(found, running, codexErr == nil)
			}
			if err = cmp.Or(err, codexErr); err != nil {
				liveError = "can't tell which sessions are live: " + err.Error()
				if *current {
					return nil, nil, errors.New(liveError)
				}
				notes = append(notes, liveError)
			}
			return found, append(warnings, notes...), nil
		},
		setHost: func(s *SavedSession, host string) { s.Host = host },
	})
	if *host == localName {
		statuses[0].LiveError = liveError // gather puts this machine first
	}
	if *current {
		sessions = slices.DeleteFunc(sessions, func(s SavedSession) bool { return s.Live == nil || !*s.Live })
		sessions = inDirs(dirs, sessions, func(s SavedSession) string { return s.CWD })
	}
	if sessions, err = applyFilter(matching, sessions); err != nil {
		return err
	}
	sortSessions(sessions, *sortBy)

	switch {
	case *asJSON:
		err = writeJSON(stdout, sessionsOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: sessions})
	case len(sessions) > 0:
		err = printSessions(stdout, sessions, time.Now(), *raw)
	case answered > 0 && matching != nil:
		_, err = fmt.Fprintln(stdout, "No sessions match the filter.")
	case answered > 0 && *current:
		_, err = fmt.Fprintln(stdout, "No live sessions in the current directory.")
	case answered > 0 && *host != localName:
		_, err = fmt.Fprintf(stdout, "No transcripts on %s.\n", dash(*host))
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

func printSessions(w io.Writer, sessions []SavedSession, now time.Time, raw bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	active, bytes := "LAST ACTIVE", "SIZE"
	if raw {
		active, bytes = "LAST ACTIVE (s ago)", "SIZE (bytes)"
	}
	// tabwriter buffers, so write errors surface from Flush.
	_, _ = fmt.Fprintf(tw, "#\tMACHINE\tAGENT\tPROJECT\tSESSION ID\t%s\t%s\n", active, bytes)
	home := userHome()
	for i, s := range sessions {
		secs := max(int64(now.Sub(time.UnixMilli(s.ModifiedAtMS)).Seconds()), 0)
		project, active, bytes := tablePath(s.CWD, home), uptime(secs)+" ago", size(s.SizeBytes)
		if raw {
			project, active, bytes = s.CWD, strconv.FormatInt(secs, 10), strconv.FormatInt(s.SizeBytes, 10)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n",
			i+1, dash(s.Host), dash(s.AgentCLI), dash(project), dash(s.SessionID), active, bytes)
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
