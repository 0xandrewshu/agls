package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"agls/internal/remote"

	"agls/internal/agent"

	"github.com/itchyny/gojq"

	"agls/internal/cli"
)

const (
	// liveFilter answers "what has each agent been doing?" without any flags. -k
	// replaces its turns or all of it; see fillChain.
	LiveFilter = DefaultBase + ",last_10"

	// parallelTraces bounds how many transcripts are read at once. It's low as
	// they can all be on one machine, whose sshd refuses logins beyond about 10.
	parallelTraces = 8

	LiveSyntax = "agls live [-a,--all-hosts | -H,--host HOST] [-f,--filter-jq EXPR] [-t,--timeout 20s]" +
		cli.SyntaxBreak + formatSyntax
	LiveHelp = "Usage: " + LiveSyntax + `

Print one JSON document with what each running agent on this machine has been doing: by
default, the user's prompts and the agent's replies in the last 10 turns. -k and -o
reformat each agent's "trace"; the document around it stays JSON.

With "always_all_hosts = true" under [general] in the config file, -a is the default; -a=false
asks only this machine.

  -a, --all-hosts
      also include agents on the other machines, over SSH
  -H, --host
      ask only one machine: a name from the MACHINE column of "agls agents" or an SSH
      destination; "local" is this one. Not with -a
  -f, --filter-jq
      include only the agents for which this jq expression is true, such as '.status == "busy"'
      (field names as in "agls agents --json")
  -t, --timeout
      with -a or -H, longest to wait for each machine's list of agents (default 20s)
  -k, --jq-output-filter-key
      what to show of each transcript, with the same keys as "agls trace".
      Default: ` + LiveFilter + `.
      Without a base filter, it keeps the default one: last_20 means full_agents,last_20. With
      one, such as user, it shows every turn unless you add a limit, as in user,last_20
  -o, --trace-output-jq
      the same, with your own jq expression, and no limit on turns`
)

// LiveTrace is a running agent and the filtered part of its transcript. It
// leaves out the processes' command lines, which can hold secrets.
type LiveTrace struct {
	Host         string `json:"host"`
	AgentCLI     string `json:"agent_cli"`
	SessionID    string `json:"session_id,omitempty"`
	SessionMatch string `json:"session_match,omitempty"`
	Background   bool   `json:"background,omitempty"`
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
	GeneratedAtMS int64               `json:"generated_at_ms"`
	Hosts         []remote.HostStatus `json:"hosts"`
	Sessions      []LiveTrace         `json:"sessions"`
}

// Live is `agls live`. An agent whose transcript can't be read is
// still listed, with an error; the command fails only if that is all of them.
func Live(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls live", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(flags.Output(), LiveHelp) }
	allHosts := remote.AllHostsFlag(flags)
	host := remote.HostFlag(flags)
	expr := cli.FilterFlag(flags)
	timeout := remote.TimeoutFlag(flags)
	output := traceFormatFlags(flags)
	rest, err := parseTraceFlags(flags, args, stderr)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q (for one session, use -f '.session_id == \"ID\"')", rest[0])
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	format, err := output.compile(LiveFilter, LiveFilter)
	if err != nil {
		return err
	}
	matching, err := cli.NewFilter(*expr)
	if err != nil {
		return err
	}

	if err := remote.ChooseHosts(flags, allHosts, stderr); err != nil {
		return err
	}
	ssh := remote.NewSSHRunner(context.Background(), *timeout)
	statuses, sessions, answered, targets := remote.Gather(*allHosts, *host, ssh, stderr, remote.RunningAgents)
	if answered == 0 {
		return errors.New("no machine answered")
	}
	if sessions, err = cli.ApplyFilter(matching, sessions); err != nil {
		return err
	}

	traces := ReadTraces(sessions, format, TranscriptReader(context.Background(), targets, "", 0), func(int, LiveTrace) {})

	failed := 0
	for _, t := range traces {
		if t.Error != "" {
			failed++
			_, _ = fmt.Fprintf(stderr, "agls: warning: %s, %s in %s: %s\n", cli.Dash(t.Host), cli.Dash(t.AgentCLI), cli.Dash(t.CWD), cli.Dash(t.Error))
		}
	}
	var doc bytes.Buffer
	if err := cli.WriteJSON(&doc, liveOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: traces}); err != nil {
		return err
	}
	if _, err := io.WriteString(stdout, cli.EscapeC1(doc.String())); err != nil {
		return err
	}
	if failed > 0 && failed == len(traces) {
		return errors.New("no agent's transcript could be read")
	}
	return nil
}

// TranscriptReader returns how to read a session's transcript, here or on the
// machine among targets that listed it. With a base filter's key, the other machine
// applies that if its agls can; see remoteTraceCommand. limit is as for fetchTrace.
func TranscriptReader(ctx context.Context, targets []remote.Target, key string, limit time.Duration) func(agent.Session) (io.Reader, error) {
	return func(s agent.Session) (io.Reader, error) {
		if s.Host == cli.LocalName {
			data, err := os.ReadFile(s.Transcript)
			return bytes.NewReader(data), err
		}
		var data bytes.Buffer
		// From the very machine that listed it, not one looked up again by name.
		err := FetchTrace(ctx, remote.SelectTargets(targets, []string{s.Host})[0], s.SessionID, key, limit, &data)
		return &data, err
	}
}

// ReadTraces reads and filters every session's transcript, several at a time,
// and returns them in the same order. It calls done after each one.
func ReadTraces(sessions []agent.Session, format *gojq.Code, read func(agent.Session) (io.Reader, error), done func(int, LiveTrace)) []LiveTrace {
	traces := make([]LiveTrace, len(sessions))
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelTraces)
	for i, s := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			defer func() { done(i, traces[i]) }()
			traces[i] = LiveTrace{
				Host: s.Host, AgentCLI: s.AgentCLI, SessionID: s.SessionID, SessionMatch: s.SessionMatch,
				Background: s.Background,
				Name:       s.Name, Status: s.Status, Model: s.Model, PID: s.PID, ElapsedSecs: s.ElapsedSecs,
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

func readTrace(t *LiveTrace, s agent.Session, format *gojq.Code, read func(agent.Session) (io.Reader, error)) error {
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
