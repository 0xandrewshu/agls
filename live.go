package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/itchyny/gojq"
)

const (
	// liveFilter answers "what has each agent been doing?" without any flags.
	liveFilter = "full_agents,last_10"

	// parallelTraces bounds how many transcripts are read at once. It's low as
	// they can all be on one machine, whose sshd refuses logins beyond about 10.
	parallelTraces = 8

	liveSyntax = "agls live-traces [-a,--all-hosts] [-f,--filter-jq EXPR] [-t,--timeout 20s] " + formatSyntax + " [SESSION-ID...]"
	liveHelp   = "Usage: " + liveSyntax + `

Print one JSON document with what each running agent on this machine has been
doing: by default, the user's prompts and the agent's replies in the last 10
turns. Name sessions to include only those.

  -a, --all-hosts
      also include agents on the other machines, over SSH
  -f, --filter-jq
      include only the agents for which this jq expression is true, such as
      '.status == "busy"' (field names as in "agls agents --json")
  -t, --timeout
      with -a, longest to wait for each machine's list of agents (default 20s)
  -k, --jq-output-filter-key
      what to show of each transcript, as for "agls traces" (default
      ` + liveFilter + `)
  -o, --trace-output-jq
      the same, with your own jq expression`
)

// LiveTrace is a running agent and the filtered part of its transcript. It
// leaves out the processes' command lines, which can hold secrets.
type LiveTrace struct {
	Host         string `json:"host"`
	AgentCLI     string `json:"agent_cli"`
	SessionID    string `json:"session_id,omitempty"`
	SessionMatch string `json:"session_match,omitempty"`
	Name         string `json:"name,omitempty"`
	Status       string `json:"status,omitempty"`
	Model        string `json:"model,omitempty"`
	PID          int    `json:"pid"`
	ElapsedSecs  int64  `json:"elapsed_secs"`
	CWD          string `json:"cwd,omitempty"`
	ProjectName  string `json:"project_name,omitempty"`
	GitBranch    string `json:"git_branch,omitempty"`
	Transcript   string `json:"transcript_path,omitempty"`
	// Error says why Trace is empty or incomplete.
	Error string            `json:"error,omitempty"`
	Trace []json.RawMessage `json:"trace"`
}

type liveOutput struct {
	GeneratedAtMS int64        `json:"generated_at_ms"`
	Hosts         []hostStatus `json:"hosts"`
	Sessions      []LiveTrace  `json:"sessions"`
}

// liveTraces is `agls live-traces`. An agent whose transcript can't be read is
// still listed, with an error; the command fails only if that is all of them.
func liveTraces(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls live-traces", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, liveHelp) }
	allHosts := allHostsFlag(flags)
	expr := filterFlag(flags)
	timeout := timeoutFlag(flags)
	output := traceFormatFlags(flags)
	ids, err := parseInterleaved(flags, args)
	if err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	format, err := output.compile(liveFilter)
	if err != nil {
		return err
	}
	matching, err := newFilter(*expr)
	if err != nil {
		return err
	}

	ssh := newSSHRunner(*timeout)
	statuses, sessions, answered := gather(*allHosts, ssh, stderr, runningAgents)
	if answered == 0 {
		return errors.New("no machine answered")
	}
	if sessions, err = withIDs(sessions, ids); err != nil {
		if !*allHosts {
			err = fmt.Errorf("%w; -a looks on the other machines too", err)
		}
		return err
	}
	if sessions, err = applyFilter(matching, sessions); err != nil {
		return err
	}

	var targets []target
	if slices.ContainsFunc(sessions, func(s Session) bool { return s.Host != localName }) {
		// A broken config was already reported by gather.
		targets, _, _, _ = remoteTargets()
	}
	traces := readTraces(sessions, format, func(s Session) (io.Reader, error) {
		if s.Host == localName {
			data, err := os.ReadFile(s.Transcript)
			return bytes.NewReader(data), err
		}
		var data bytes.Buffer
		err := fetchTrace(selectTargets(targets, []string{s.Host})[0], s.SessionID, &data)
		return &data, err
	})

	failed := 0
	for _, t := range traces {
		if t.Error != "" {
			failed++
			_, _ = fmt.Fprintf(stderr, "agls: warning: %s, %s in %s: %s\n", dash(t.Host), dash(t.AgentCLI), dash(t.CWD), dash(t.Error))
		}
	}
	var doc bytes.Buffer
	if err := writeJSON(&doc, liveOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: traces}); err != nil {
		return err
	}
	if _, err := io.WriteString(stdout, escapeC1(doc.String())); err != nil {
		return err
	}
	if failed > 0 && failed == len(traces) {
		return errors.New("no agent's transcript could be read")
	}
	return nil
}

// withIDs keeps the sessions with the given IDs, or all of them if none are
// given. An ID that no running agent has is an error.
func withIDs(sessions []Session, ids []string) ([]Session, error) {
	if len(ids) == 0 {
		return sessions, nil
	}
	var missing []string
	for _, id := range ids {
		if !slices.ContainsFunc(sessions, func(s Session) bool { return id != "" && s.SessionID == id }) {
			missing = append(missing, fmt.Sprintf("%q", id))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no running agent has session %s (\"agls traces\" prints ended ones)", strings.Join(missing, ", "))
	}
	return slices.DeleteFunc(sessions, func(s Session) bool { return !slices.Contains(ids, s.SessionID) }), nil
}

// readTraces reads and filters every session's transcript, several at a time,
// and returns them in the same order.
func readTraces(sessions []Session, format *gojq.Code, read func(Session) (io.Reader, error)) []LiveTrace {
	traces := make([]LiveTrace, len(sessions))
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelTraces)
	for i, s := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			traces[i] = LiveTrace{
				Host: s.Host, AgentCLI: s.AgentCLI, SessionID: s.SessionID, SessionMatch: s.SessionMatch,
				Name: s.Name, Status: s.Status, Model: s.Model, PID: s.PID, ElapsedSecs: s.ElapsedSecs,
				CWD: s.CWD, ProjectName: s.ProjectName, GitBranch: s.GitBranch, Transcript: s.Transcript,
				Trace: []json.RawMessage{},
			}
			if err := readTrace(&traces[i], s, format, read); err != nil {
				traces[i].Error = err.Error()
			}
		}()
	}
	wg.Wait()
	return traces
}

func readTrace(t *LiveTrace, s Session, format *gojq.Code, read func(Session) (io.Reader, error)) error {
	if s.Transcript == "" || s.SessionID == "" {
		return errors.New("no transcript found; the agent may not have had a message yet")
	}
	data, err := read(s)
	if err != nil {
		return err
	}
	unreadable, err := evalTrace(data, format, func(v any) error {
		value, err := gojq.Marshal(v)
		t.Trace = append(t.Trace, value)
		return err
	})
	if err == nil && unreadable > 0 {
		err = fmt.Errorf("skipped %d unreadable line(s)", unreadable)
	}
	return err
}
