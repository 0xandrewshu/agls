package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	parallelHosts = 8
	maxReply      = 16 << 20
	// remoteCommand finds agls where the installer puts it: a non-interactive
	// shell often lacks ~/.local/bin on its PATH. It must ask for that machine
	// only ("local"), or each one would go on to ask others. Releases without
	// `ls` list locally with `--json`, so the help text picks the form.
	remoteCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; if agls --help 2>&1 | grep -q "agls ls "; then exec agls ls --json local; else exec agls --json; fi'`

	// usage must mention "agls ls ", which remoteCommand looks for.
	lsSyntax = "agls ls [-a,--all-columns] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s] [HOST...]"
	lsHelp   = "Usage: " + lsSyntax + `

List the agents on this machine and, over SSH, on others. Name machines to ask
only those; "local" is this one.

  -a, --all-columns   add the PID and MEM columns
  -j, --json          print JSON
  -f, --filter-jq     keep only the agents for which this jq expression is true,
                      such as '.status == "busy"' (field names as in --json)
  -t, --timeout       longest to wait for each machine (default 20s)`

	usage = "Usage: " + lsSyntax + `
       ` + sessionsSyntax + `
       ` + tracesSyntax + `
       agls version
       agls update
       agls jq-recipes
       agls help

List the Claude Code and Codex agents running on this machine and others.
"agls help" describes the flags.`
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
		cmd := exec.CommandContext(ctx, "ssh", sshArgs(t, command, timeout/2)...) //nolint:gosec // G204: no local shell; destination checked above
		stdout := &cappedBuffer{max: maxReply}
		stderr := &cappedBuffer{max: 64 << 10}
		cmd.Stdout, cmd.Stderr = stdout, stderr
		cmd.WaitDelay = time.Second // a ProxyJump child can hold the pipes open
		err := cmd.Run()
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

// gather collects from this machine and the others, or those named, and prints
// warnings. answered counts the machines that replied.
func gather[T any](names []string, ssh sshRunner, stderr io.Writer, from source[T]) (statuses []hostStatus, items []T, answered int) {
	items = []T{}
	var targets []target
	var failed []hostStatus
	var warnings []string
	// Asked only about this machine, don't go looking for others: that's what
	// another agls does to us over SSH.
	if len(names) == 0 || slices.ContainsFunc(names, func(n string) bool { return n != localName }) {
		var configErr error
		targets, failed, warnings, configErr = remoteTargets(ssh)
		others := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == localName })
		targets = selectTargets(targets, others)
		if len(names) > 0 {
			failed, warnings = nil, nil // about machines that weren't asked for
		}
		if configErr != nil {
			// Matters even for named hosts: the config may say how to reach them.
			warnings = append(warnings, "config ignored: "+configErr.Error())
		}
	}

	if len(names) == 0 || slices.Contains(names, localName) {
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
	}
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

// runningAgents is what `ls` gathers.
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

func timeoutFlag(flags *flag.FlagSet) *time.Duration {
	timeout := flags.Duration("timeout", 20*time.Second, "longest to wait for each machine")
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

// ls lists the agents on this machine and others: all of them, or those named.
// A machine or source that fails is a warning; it errors only if none answered.
func ls(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls ls", flag.ContinueOnError)
	flags.SetOutput(stderr)
	asJSON := boolFlag(flags, "json", "j", jsonHelp)
	full := boolFlag(flags, "all-columns", "a", fullHelp)
	expr := filterFlag(flags)
	timeout := timeoutFlag(flags)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, lsHelp) }
	names, err := parseInterleaved(flags, args)
	if err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}

	matching, err := newFilter(*expr)
	if err != nil {
		return err
	}

	statuses, sessions, answered := gather(names, newSSHRunner(*timeout), stderr, runningAgents)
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
func remoteTargets(ssh sshRunner) ([]target, []hostStatus, []string, error) {
	dir, err := configDir()
	if err != nil {
		return nil, nil, nil, err
	}
	c, err := loadConfig(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, nil, nil, err
	}
	var warnings []string
	if len(c.Incus) > 0 {
		// ssh needs the folder to exist to record VM host keys.
		if err := os.MkdirAll(dir, 0o700); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	targets, failed, notes := discover(c, dir, ssh)
	return targets, failed, append(warnings, notes...), nil
}
