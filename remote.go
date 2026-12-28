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
	// only, or each one would go on to ask others: --all-hosts=false overrides
	// always_all_hosts in its config. Releases without --all-hosts call it `ls`
	// and ask everyone unless told "local", or have only `--json`, so the help
	// text picks the form.
	remoteCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; help=$(agls --help 2>&1); ` +
		`case $help in *--all-hosts*) exec agls agents --json --all-hosts=false;; *"agls ls "*) exec agls ls --json local;; *) exec agls --json;; esac'`

	// syntaxBreak goes where a command's syntax would pass 95 columns, the width
	// that all help is wrapped to.
	syntaxBreak = "\n        "

	// usage must mention "--all-hosts", "--current" and "agls traces ", which other
	// machines' agls look for.
	agentsSyntax = "agls agents [-a,--all-hosts | -H,--host HOST | -c,--current] [-l,--all-columns]" +
		syntaxBreak + "[-r,--raw] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]"
	agentsHelp = "Usage: " + agentsSyntax + `

List the agents running on this machine.

With "always_all_hosts = true" in the config file, -a is the default, except with -c; -a=false
asks only this machine.

  -a, --all-hosts     also ask the other machines, over SSH
  -H, --host          ask only one machine: a name from the MACHINE column or an SSH
                      destination; "local" is this one. Not with -a
  -c, --current       keep only the agents in the current directory itself, not its
                      subdirectories. Only on this machine: not with -a or -H
  -l, --all-columns   add the PID, UPTIME, MEM and MODEL columns
  -r, --raw           show full paths, and with -l, UPTIME in seconds
  -j, --json          print JSON
  -f, --filter-jq     keep only the agents for which this jq expression is true, such as
                      '.status == "busy"' (field names as in --json)
  -t, --timeout       with -a or -H, longest to wait for each machine (default 20s)`

	// helpTip ends both help texts.
	helpTip = "Tip: prompt an agent with\n" +
		"  Run `agls live -k full_agents,last_5` to summarize what we've been working on."

	usage = `List Claude Code and Codex agents on this machine and others, and print their transcripts.

Usage:
  ` + agentsSyntax + `
      list running agents

  ` + sessionsSyntax + `
      list every transcript, running or ended

  ` + tracesSyntax + `
      print a transcript; without an ID, that of the agent in the current directory, or if
      there are several, a list to pick an INDEX from. Default format:
      -k ` + tracesFilter + ` (colored text)

  ` + liveSyntax + `
      print what each running agent has been doing, as JSON. Default format:
      -k ` + liveFilter + ` (the last 10 turns)

  ` + summarySyntax + `
      print a few lines on what each running agent is doing and what it needs from you

Other:
  agls traces    the old name of agls trace
  agls init      create the config file, after a few questions
  agls version   print this version and whether there is a newer one
  agls update    install the latest release, if newer
  agls jq        list the ready-made filters for -k
  agls help      read for a more detailed reference than this message

` + helpTip
)

type hostStatus struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	// LiveError is for `agls sessions`: why the machine can't say which of its
	// sessions are live. Its list of them is still good.
	LiveError string `json:"live_error,omitempty"`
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

// newSSHRunner runs commands over SSH, each for at most the timeout, and none
// past the end of parent.
func newSSHRunner(parent context.Context, timeout time.Duration) sshRunner {
	return func(t target, command string) ([]byte, error) {
		if !safeDest(t.Dest) {
			return nil, errors.New("bad SSH destination")
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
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
// left behind, such as a connection that the user's own SSH
// configuration keeps open, still holds its output open. Only for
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
	// asking and answered, if set, say how far it is: which machines are asked, and
	// each one's reply as it comes, from several goroutines.
	asking   func(names []string)
	answered func(hostStatus, []T)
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
				Hosts    []hostStatus `json:"hosts"`
				Sessions []T          `json:"sessions"`
			}
			var liveError string
			if err == nil {
				if jerr := json.Unmarshal(data, &reply); jerr != nil {
					err = fmt.Errorf("unreadable reply: %w", jerr)
				} else {
					// It was asked only about itself. An agls before LiveError has none.
					if len(reply.Hosts) == 1 {
						liveError = reply.Hosts[0].LiveError
					}
				}
			}
			switch {
			case errors.Is(err, errNotFound):
				statuses[i].Error = "agls isn't installed there (see the README, \"Install\")"
			case err != nil:
				statuses[i].Error = err.Error()
			default:
				statuses[i].OK, statuses[i].LiveError = true, liveError
				for j := range reply.Sessions {
					from.setHost(&reply.Sessions[j], t.Name)
				}
				results[i] = reply.Sessions
			}
			if from.answered != nil {
				from.answered(statuses[i], results[i])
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

// gather collects from this machine and, if allHosts, the others, or from the one
// named by host, and prints warnings. answered counts the machines that replied,
// and targets are the other machines it asked.
func gather[T any](allHosts bool, host string, ssh sshRunner, stderr io.Writer, from source[T]) (statuses []hostStatus, items []T, answered int, targets []target) {
	items = []T{}
	var failed []hostStatus
	var warnings []string
	// Not asked about other machines, don't go looking for them: that's how
	// another agls asks us over SSH.
	switch {
	case host != localName:
		var t target
		t, warnings = namedTarget(host)
		targets = []target{t}
	case allHosts:
		var configErr error
		targets, failed, warnings, configErr = remoteTargets()
		if configErr != nil {
			warnings = append(warnings, "config ignored: "+configErr.Error())
		}
	}
	if from.asking != nil {
		var names []string
		if host == localName {
			names = append(names, localName)
		}
		for _, t := range targets {
			names = append(names, t.Name)
		}
		from.asking(names)
	}
	if host == localName {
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
		if from.answered != nil {
			from.answered(status, found)
		}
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
	return statuses, items, answered, targets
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
		return fmt.Errorf("unexpected argument %q (to list other machines, use -a, or -H HOST for one)", flags.Arg(0))
	}
	return nil
}

// hostFlag defines --host and its shorthand.
func hostFlag(flags *flag.FlagSet) *string {
	host := flags.String("host", localName, "the only machine to ask")
	flags.StringVar(host, "H", localName, "short for --host")
	return host
}

// chooseHosts settles which machines to list, from the parsed flags and the
// config. A named host wins over always_all_hosts, but can't go with -a. --current
// is about a directory here, so it never goes to other machines.
func chooseHosts(flags *flag.FlagSet, allHosts *bool, stderr io.Writer) error {
	hostGiven := flagGiven(flags, "host", "H")
	if f := flags.Lookup("current"); f != nil && f.Value.String() == "true" {
		if *allHosts || hostGiven {
			return errors.New("--current is this machine's current directory, so it can't go with --all-hosts or --host")
		}
		return nil
	}
	if hostGiven {
		if *allHosts {
			return errBothHosts
		}
		return nil
	}
	applyAlwaysAllHosts(flags, allHosts, stderr)
	return nil
}

var errBothHosts = errors.New("use --all-hosts or --host, not both")

func allHostsFlag(flags *flag.FlagSet) *bool {
	return boolFlag(flags, "all-hosts", "a", "ask the other machines too")
}

// flagGiven says whether any of the names was on the command line.
func flagGiven(flags *flag.FlagSet, names ...string) bool {
	given := false
	flags.Visit(func(f *flag.Flag) { given = given || slices.Contains(names, f.Name) })
	return given
}

// applyAlwaysAllHosts sets allHosts from always_all_hosts in the config, unless
// the parsed flags say it or an older agls is asking. If the config can't be
// read, it warns and leaves this machine only.
func applyAlwaysAllHosts(flags *flag.FlagSet, allHosts *bool, stderr io.Writer) {
	// Not reading the config then also keeps another agls's request, which has
	// --all-hosts=false, independent of it.
	if flagGiven(flags, "all-hosts", "a") {
		return
	}
	dir, err := configDir()
	if err == nil {
		var c config
		c, err = loadConfig(dir)
		*allHosts = c.AlwaysAllHosts
	}
	if *allHosts && fromOlderAgls(flags) {
		*allHosts = false
		_, _ = fmt.Fprintln(stderr, "agls: warning: always_all_hosts ignored, as this looks like a request from an older agls; -a asks every machine")
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: config ignored:", dash(err.Error()))
	}
}

// fromOlderAgls guesses whether another machine's agls from before
// --all-hosts=false is asking. That one wants this machine only but can't say
// so: it runs exactly "agents --json", "sessions --json" or "traces ID", over SSH
// without a terminal. sshd sets SSH_TTY only for a session that has one.
func fromOlderAgls(flags *flag.FlagSet) bool {
	if os.Getenv("SSH_CONNECTION") == "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	switch flags.Name() {
	case "agls agents", "agls sessions":
		return flags.NFlag() == 1 && flagGiven(flags, "json")
	case oldTracesName: // the caller checks that there's an ID
		return flags.NFlag() == 0
	}
	return false
}

func timeoutFlag(flags *flag.FlagSet) *time.Duration {
	timeout := flags.Duration("timeout", defaultTimeout, "longest to wait for each machine")
	flags.DurationVar(timeout, "t", *timeout, "short for --timeout")
	return timeout
}

// argumentSource is the source of a target that only the command line names.
const argumentSource = "argument"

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
			out = append(out, target{Name: name, Source: argumentSource, Dest: name})
		}
	}
	return dedupe(out)
}

// namedTarget finds the machine that --host names, with what to warn about. If a
// source couldn't be read, a name taken as an SSH destination may be one that it
// has for another machine, so that's a warning. Other machines' problems aren't.
func namedTarget(host string) (target, []string) {
	targets, failed, _, configErr := remoteTargets()
	t := selectTargets(targets, []string{host})[0]
	return t, namedTargetWarnings(t, failed, configErr)
}

func namedTargetWarnings(t target, failed []hostStatus, configErr error) []string {
	var warnings []string
	if configErr != nil {
		warnings = append(warnings, "config ignored: "+configErr.Error())
	}
	if t.Source == argumentSource {
		for _, f := range failed {
			warnings = append(warnings, fmt.Sprintf("%s: %s; using %s as an SSH destination", f.Name, f.Error, t.Name))
		}
	}
	return warnings
}

// listAgents is `agls agents`: the agents on this machine or on all of them. A
// machine or source that fails is a warning; it errors only if none answered.
func listAgents(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls agents", flag.ContinueOnError)
	flags.SetOutput(stderr)
	asJSON := boolFlag(flags, "json", "j", jsonHelp)
	allHosts := allHostsFlag(flags)
	host := hostFlag(flags)
	current := currentFlag(flags)
	full := boolFlag(flags, "all-columns", "l", fullHelp)
	raw := boolFlag(flags, "raw", "r", rawHelp)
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

	var dirs []string
	if *current {
		if dirs, err = currentDirs(); err != nil {
			return err
		}
	}

	if err := chooseHosts(flags, allHosts, stderr); err != nil {
		return err
	}
	statuses, sessions, answered, _ := gather(*allHosts, *host, newSSHRunner(context.Background(), *timeout), stderr, runningAgents)
	if *current {
		sessions = inDirs(dirs, sessions, func(s Session) string { return s.CWD })
	}
	if sessions, err = applyFilter(matching, sessions); err != nil {
		return err
	}
	sortAgents(sessions)

	switch {
	case *asJSON:
		err = writeJSON(stdout, remoteOutput{GeneratedAtMS: time.Now().UnixMilli(), Hosts: statuses, Sessions: sessions})
	case len(sessions) > 0:
		err = printTable(stdout, sessions, *full, *raw)
	case answered > 0 && matching != nil:
		_, err = fmt.Fprintln(stdout, noMatch)
	case answered > 0 && *current:
		_, err = fmt.Fprintln(stdout, "No agents in the current directory.")
	case answered > 0 && *host != localName:
		_, err = fmt.Fprintf(stdout, "No running Claude or Codex agents on %s.\n", dash(*host))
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
	targets, failed, warnings := discover(c)
	for _, name := range c.removed {
		warnings = append(warnings, name+" in config.toml no longer does anything; remove it")
	}
	return targets, failed, warnings, nil
}
