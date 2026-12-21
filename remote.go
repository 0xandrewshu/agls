package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	parallelHosts = 32
	maxReply      = 16 << 20
	// connectTimeout is how long to wait for SSH to connect, so that a machine
	// that's off doesn't hold up the listing.
	connectTimeout = 5 * time.Second
	// defaultTimeout is how long to wait for each machine's listing.
	defaultTimeout = 20 * time.Second
	// remoteCommand finds agls where the installer puts it: a non-interactive
	// shell often lacks ~/.local/bin on its PATH. It must ask for that machine
	// only, or each one would go on to ask others. Releases without --all-hosts
	// call it `ls` and ask everyone unless told "local", or have only `--json`,
	// so the help text picks the form.
	remoteCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; help=$(agls --help 2>&1); ` +
		`case $help in *--all-hosts*) exec agls agents --json;; *"agls ls "*) exec agls ls --json local;; *) exec agls --json;; esac'`

	// usage must mention "--all-hosts", which remoteCommand looks for.
	agentsSyntax = "agls agents [-a,--all-hosts] [-l,--all-columns] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]"
	agentsHelp   = "Usage: " + agentsSyntax + `

List the agents running on this machine.

  -a, --all-hosts     also ask the other machines, over SSH
  -l, --all-columns   add the PID and MEM columns
  -j, --json          print JSON
  -f, --filter-jq     keep only the agents for which this jq expression is true,
                      such as '.status == "busy"' (field names as in --json)
  -t, --timeout       with -a, longest to wait for each machine (default 20s)`

	// helpTip ends both help texts.
	helpTip = "Tip: prompt an agent with\n" +
		"  Run `agls live-traces -k full_agents,last_5` to summarize what we've been working on."

	usage = `List the Claude Code and Codex agents running on this machine and others, and
print their transcripts.

Usage:
  ` + agentsSyntax + `
      list the agents running on this machine, or with -a on all machines

  ` + sessionsSyntax + `
      list every transcript, running or ended, on this machine, or with -a on all

  ` + tracesSyntax + `
      print a session's transcript, with -a from whichever machine has it; without
      an ID, that of the agent running in the current directory

  ` + liveSyntax + `
      print what each running agent did in its last 10 turns, as one JSON document

Other:
  agls version   print this version and whether there is a newer one
  agls update    install the latest release, if newer
  agls jq        list ready-made filters for "agls traces -k"
  agls help      describe every command and flag

` + helpTip
)

type hostStatus struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

type remoteOutput struct {
	GeneratedAtMS int64        `json:"generated_at_ms"`
	Hosts         []hostStatus `json:"hosts"`
	Sessions      []Session    `json:"sessions"`
}

// sshRunner runs a command on a target and returns its stdout.
type sshRunner func(t target, command string) ([]byte, error)

func sshArgs(t target, command string, connect time.Duration) []string {
	args := []string{
		"-T",
		"-o", "BatchMode=yes", // never stop to ask for a password
		"-o", "ConnectTimeout=" + strconv.Itoa(max(int(connect.Seconds()), 1)),
		"-o", "ClearAllForwardings=yes",
		// Not covered by the line above. agls needs neither, and a forwarded
		// agent lets the other machine's root use the user's keys.
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
	}
	args = append(args, t.Opts...)
	return append(args, "--", t.Dest, command)
}

// cappedBuffer keeps at most max bytes, so a broken host can't exhaust memory.
type cappedBuffer struct {
	bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.max {
		return 0, errors.New("reply too large")
	}
	return b.Buffer.Write(p)
}

func newSSHRunner(timeout time.Duration) sshRunner {
	return func(t target, command string) ([]byte, error) {
		if !safeDest(t.Dest) {
			return nil, errors.New("bad SSH destination")
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", sshArgs(t, command, min(timeout/2, connectTimeout))...) //nolint:gosec // G204: no local shell; destination checked above
		stdout := &cappedBuffer{max: maxReply}
		stderr := &cappedBuffer{max: 64 << 10}
		cmd.Stdout, cmd.Stderr = stdout, stderr
		cmd.WaitDelay = time.Second // a ProxyJump child can hold the pipes open
		err := ignoreWaitDelay(cmd.Run())
		if ctx.Err() != nil {
			return nil, fmt.Errorf("no answer within %s", timeout)
		}
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 127 {
				return nil, errNotFound
			}
			if line := lastLine(stderr.String()); line != "" {
				return nil, errors.New(line)
			}
			return nil, err
		}
		return stdout.Bytes(), nil
	}
}

// ignoreWaitDelay drops the error for ssh having succeeded while something it
// left behind, such as a kept connection, still holds its output open. Only for
// replies in JSON, where one that was cut off doesn't parse.
func ignoreWaitDelay(err error) error {
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

var errNotFound = errors.New("command not found on the remote machine")

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// source is what one listing command gathers from each machine.
type source[T any] struct {
	command string                        // run on other machines
	local   func() ([]T, []string, error) // items and warnings from this one
	setHost func(*T, string)
}

// queryHosts asks every target at once. A failure is recorded against its host
// and doesn't stop the others.
func queryHosts[T any](targets []target, ssh sshRunner, from source[T]) ([]hostStatus, []T) {
	statuses := make([]hostStatus, len(targets))
	results := make([][]T, len(targets))
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelHosts)
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			statuses[i] = hostStatus{Name: t.Name, Source: t.Source}
			data, err := ssh(t, from.command)
			var reply struct {
				Sessions []T `json:"sessions"`
			}
			if err == nil {
				if jerr := json.Unmarshal(data, &reply); jerr != nil {
					err = fmt.Errorf("unreadable reply: %w", jerr)
				}
			}
			switch {
			case errors.Is(err, errNotFound):
				statuses[i].Error = "agls isn't installed there (see the README, \"Install\")"
			case err != nil:
				statuses[i].Error = err.Error()
			default:
				statuses[i].OK = true
				for j := range reply.Sessions {
					from.setHost(&reply.Sessions[j], t.Name)
				}
				results[i] = reply.Sessions
			}
		}()
	}
	wg.Wait()
	items := []T{}
	for _, r := range results {
		items = append(items, r...)
	}
	return statuses, items
}

// gather collects from this machine and, if allHosts, the others, and prints
// warnings. answered counts the machines that replied.
func gather[T any](allHosts bool, ssh sshRunner, stderr io.Writer, from source[T]) (statuses []hostStatus, items []T, answered int) {
	items = []T{}
	var targets []target
	var failed []hostStatus
	var warnings []string
	// Not asked about other machines, don't go looking for them: that's how
	// another agls asks us over SSH.
	if allHosts {
		var configErr error
		targets, failed, warnings, configErr = remoteTargets()
		if configErr != nil {
			warnings = append(warnings, "config ignored: "+configErr.Error())
		}
	}

	status := hostStatus{Name: localName, Source: localName, OK: true}
	found, notes, err := from.local()
	if err != nil {
		status.OK, status.Error = false, err.Error()
	}
	for i := range found {
		from.setHost(&found[i], localName)
	}
	statuses, items = append(statuses, status), append(items, found...)
	warnings = append(warnings, notes...)
	remoteStatuses, remoteItems := queryHosts(targets, ssh, from)
	statuses = append(append(statuses, remoteStatuses...), failed...)
	items = append(items, remoteItems...)

	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "agls: warning:", dash(w))
	}
	for _, s := range statuses {
		if s.OK {
			answered++
		} else {
			_, _ = fmt.Fprintf(stderr, "agls: warning: %s: %s\n", dash(s.Name), dash(s.Error))
		}
	}
	return statuses, items, answered
}

// runningAgents is what `agls agents` gathers.
var runningAgents = source[Session]{
	command: remoteCommand,
	local: func() ([]Session, []string, error) {
		return collect(time.Now())
	},
	setHost: func(s *Session, host string) { s.Host = host },
}

// parseInterleaved parses flags that may come before or after other arguments,
// and returns the others.
func parseInterleaved(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

// parseFlags parses flags for a command that takes nothing else.
func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (to list other machines, use -a)", flags.Arg(0))
	}
	return nil
}

func allHostsFlag(flags *flag.FlagSet) *bool {
	return boolFlag(flags, "all-hosts", "a", "ask the other machines too")
}

func timeoutFlag(flags *flag.FlagSet) *time.Duration {
	timeout := flags.Duration("timeout", defaultTimeout, "longest to wait for each machine")
	flags.DurationVar(timeout, "t", *timeout, "short for --timeout")
	return timeout
}

// selectTargets narrows to the named machines. A name no source knows is used
// as an SSH destination, so any host can be asked directly.
func selectTargets(targets []target, names []string) []target {
	if len(names) == 0 {
		return targets
	}
	var out []target
	for _, name := range names {
		i := slices.IndexFunc(targets, func(t target) bool { return t.Name == name })
		if i >= 0 {
			out = append(out, targets[i])
		} else {
			out = append(out, target{Name: name, Source: "argument", Dest: name})
		}
	}
	return dedupe(out)
}

// listAgents is `agls agents`: the agents on this machine or on all of them. A
// machine or source that fails is a warning; it errors only if none answered.
func listAgents(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls agents", flag.ContinueOnError)
	flags.SetOutput(stderr)
	asJSON := boolFlag(flags, "json", "j", jsonHelp)
	allHosts := allHostsFlag(flags)
	full := boolFlag(flags, "all-columns", "l", fullHelp)
	expr := filterFlag(flags)
	timeout := timeoutFlag(flags)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, agentsHelp) }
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

	statuses, sessions, answered := gather(*allHosts, newSSHRunner(*timeout), stderr, runningAgents)
	if sessions, err = applyFilter(matching, sessions); err != nil {
		return err
	}

	switch {
	case *asJSON:
		err = writeJSON(stdout, remoteOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: sessions})
	case len(sessions) > 0:
		err = printTable(stdout, sessions, *full)
	case answered > 0 && matching != nil:
		_, err = fmt.Fprintln(stdout, noMatch)
	case answered > 0 && !*allHosts:
		_, err = fmt.Fprintln(stdout, "No running Claude or Codex agents on this machine. -a asks the others too.")
	case answered > 0:
		_, err = fmt.Fprintf(stdout, "No running Claude or Codex agents on %d machine(s).\n", answered)
	}
	if err == nil && answered == 0 {
		err = errors.New("no machine answered")
	}
	return err
}

// remoteTargets finds the other machines. A broken config is an error and yields
// none: guessing at defaults could contact machines it had turned off.
func remoteTargets() ([]target, []hostStatus, []string, error) {
	dir, err := configDir()
	if err != nil {
		return nil, nil, nil, err
	}
	c, err := loadConfig(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	var warnings []string
	targets, failed, notes := discover(c)
	if c.Network.ReuseConnections {
		sockets, err := socketFolder(dir)
		if err != nil {
			warnings = append(warnings, "not reusing connections: "+err.Error())
		} else {
			for i, t := range targets {
				targets[i] = reuseConnection(t, sockets, c.Network.ReuseSeconds)
			}
		}
	}
	return targets, failed, append(warnings, notes...), nil
}
