// Package remote finds the other machines and asks them over SSH.
package remote

import (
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
	"sync"
	"time"

	"agls/internal/agent"

	"agls/internal/config"

	"agls/internal/cli"
)

const (
	parallelHosts = 32
	// connectTimeout is how long to wait for SSH to connect, so that a machine
	// that's off doesn't hold up the listing.
	ConnectTimeout = 5 * time.Second
	// defaultTimeout is how long to wait for each machine's listing.
	DefaultTimeout = 20 * time.Second
	// remoteCommand finds agls where the installer puts it: a non-interactive
	// shell often lacks ~/.local/bin on its PATH. It must ask for that machine
	// only, or each one would go on to ask others: --all-hosts=false overrides
	// always_all_hosts in its config. Releases without --all-hosts call it `ls`
	// and ask everyone unless told "local", or have only `--json`, so the help
	// text picks the form.
	RemoteCommand = `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; help=$(agls --help 2>&1); ` +
		`case $help in *--all-hosts*) exec agls agents --json --all-hosts=false;; *"agls ls "*) exec agls ls --json local;; *) exec agls --json;; esac'`

	// usage must mention "--all-hosts", "--current" and "agls traces ", which other
	// machines' agls look for.
	AgentsSyntax = "agls agents [-a,--all-hosts | -H,--host HOST | -c,--current] [-l,--all-columns]" +
		cli.SyntaxBreak + "[-r,--raw] [-j,--json] [-f,--filter-jq EXPR] [-t,--timeout 20s]"
	AgentsHelp = "Usage: " + AgentsSyntax + `

List the agents running on this machine.

With "always_all_hosts = true" under [general] in the config file, -a is the default, except
with -c; -a=false asks only this machine.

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
)

type HostStatus struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
	// LiveError is for `agls sessions`: why the machine can't say which of its
	// sessions are live. Its list of them is still good.
	LiveError string `json:"live_error,omitempty"`
}

type RemoteOutput struct {
	GeneratedAtMS int64           `json:"generated_at_ms"`
	Hosts         []HostStatus    `json:"hosts"`
	Sessions      []agent.Session `json:"sessions"`
}

// SSHRunner runs a command on a target and returns its stdout.
type SSHRunner func(t Target, command string) ([]byte, error)

func SSHArgs(t Target, command string, connect time.Duration) []string {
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

// NewSSHRunner runs commands over SSH, each for at most the timeout, and none
// past the end of parent.
func NewSSHRunner(parent context.Context, timeout time.Duration) SSHRunner {
	return func(t Target, command string) ([]byte, error) {
		if !SafeDest(t.Dest) {
			return nil, errors.New("bad SSH destination")
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", SSHArgs(t, command, min(timeout/2, ConnectTimeout))...) //nolint:gosec // G204: no local shell; destination checked above
		stdout := &cli.CappedBuffer{Max: cli.MaxReply}
		stderr := &cli.CappedBuffer{Max: 64 << 10}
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
			if line := cli.LastLine(stderr.String()); line != "" {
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

// Source is what one listing command gathers from each machine.
type Source[T any] struct {
	Command string                        // run on other machines
	Local   func() ([]T, []string, error) // items and warnings from this one
	SetHost func(*T, string)
	// asking and answered, if set, say how far it is: which machines are asked, and
	// each one's reply as it comes, from several goroutines.
	Asking   func(names []string)
	Answered func(HostStatus, []T)
}

// QueryHosts asks every target at once. A failure is recorded against its host
// and doesn't stop the others.
func QueryHosts[T any](targets []Target, ssh SSHRunner, from Source[T]) ([]HostStatus, []T) {
	statuses := make([]HostStatus, len(targets))
	results := make([][]T, len(targets))
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelHosts)
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			statuses[i] = HostStatus{Name: t.Name, Source: t.Source}
			data, err := ssh(t, from.Command)
			var reply struct {
				Hosts    []HostStatus `json:"hosts"`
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
					from.SetHost(&reply.Sessions[j], t.Name)
				}
				results[i] = reply.Sessions
			}
			if from.Answered != nil {
				from.Answered(statuses[i], results[i])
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

// Gather collects from this machine and, if allHosts, the others, or from the one
// named by host, and prints warnings. answered counts the machines that replied,
// and targets are the other machines it asked.
func Gather[T any](allHosts bool, host string, ssh SSHRunner, stderr io.Writer, from Source[T]) (statuses []HostStatus, items []T, answered int, targets []Target) {
	items = []T{}
	var failed []HostStatus
	var warnings []string
	// Not asked about other machines, don't go looking for them: that's how
	// another agls asks us over SSH.
	switch {
	case host != cli.LocalName:
		var t Target
		t, warnings = NamedTarget(host)
		targets = []Target{t}
	case allHosts:
		var configErr error
		targets, failed, warnings, configErr = remoteTargets()
		if configErr != nil {
			warnings = append(warnings, "config ignored: "+configErr.Error())
		}
	}
	if from.Asking != nil {
		var names []string
		if host == cli.LocalName {
			names = append(names, cli.LocalName)
		}
		for _, t := range targets {
			names = append(names, t.Name)
		}
		from.Asking(names)
	}
	if host == cli.LocalName {
		status := HostStatus{Name: cli.LocalName, Source: cli.LocalName, OK: true}
		found, notes, err := from.Local()
		if err != nil {
			status.OK, status.Error = false, err.Error()
		}
		for i := range found {
			from.SetHost(&found[i], cli.LocalName)
		}
		statuses, items = append(statuses, status), append(items, found...)
		warnings = append(warnings, notes...)
		if from.Answered != nil {
			from.Answered(status, found)
		}
	}
	remoteStatuses, remoteItems := QueryHosts(targets, ssh, from)
	statuses = append(append(statuses, remoteStatuses...), failed...)
	items = append(items, remoteItems...)

	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "agls: warning:", cli.Dash(w))
	}
	for _, s := range statuses {
		if s.OK {
			answered++
		} else {
			_, _ = fmt.Fprintf(stderr, "agls: warning: %s: %s\n", cli.Dash(s.Name), cli.Dash(s.Error))
		}
	}
	return statuses, items, answered, targets
}

// RunningAgents is what `agls agents` gathers.
var RunningAgents = Source[agent.Session]{
	Command: RemoteCommand,
	Local: func() ([]agent.Session, []string, error) {
		return agent.Collect(time.Now())
	},
	SetHost: func(s *agent.Session, host string) { s.Host = host },
}

// HostFlag defines --host and its shorthand.
func HostFlag(flags *flag.FlagSet) *string {
	host := flags.String("host", cli.LocalName, "the only machine to ask")
	flags.StringVar(host, "H", cli.LocalName, "short for --host")
	return host
}

// ChooseHosts settles which machines to list, from the parsed flags and the
// config. A named host wins over always_all_hosts, but can't go with -a. --current
// is about a directory here, so it never goes to other machines.
func ChooseHosts(flags *flag.FlagSet, allHosts *bool, stderr io.Writer) error {
	hostGiven := cli.FlagGiven(flags, "host", "H")
	if f := flags.Lookup("current"); f != nil && f.Value.String() == "true" {
		if *allHosts || hostGiven {
			return errors.New("--current is this machine's current directory, so it can't go with --all-hosts or --host")
		}
		return nil
	}
	if hostGiven {
		if *allHosts {
			return ErrBothHosts
		}
		return nil
	}
	ApplyAlwaysAllHosts(flags, allHosts, stderr)
	return nil
}

var ErrBothHosts = errors.New("use --all-hosts or --host, not both")

func AllHostsFlag(flags *flag.FlagSet) *bool {
	return cli.BoolFlag(flags, "all-hosts", "a", "ask the other machines too")
}

// ApplyAlwaysAllHosts sets allHosts from always_all_hosts in the config, unless
// the parsed flags say it or an older agls is asking. If the config can't be
// read, it warns and leaves this machine only.
func ApplyAlwaysAllHosts(flags *flag.FlagSet, allHosts *bool, stderr io.Writer) {
	// Not reading the config then also keeps another agls's request, which has
	// --all-hosts=false, independent of it.
	if cli.FlagGiven(flags, "all-hosts", "a") {
		return
	}
	dir, err := config.ConfigDir()
	if err == nil {
		var c config.Config
		c, err = config.LoadConfig(dir)
		*allHosts = c.General.AlwaysAllHosts
	}
	if *allHosts && fromOlderAgls(flags) {
		*allHosts = false
		_, _ = fmt.Fprintln(stderr, "agls: warning: always_all_hosts ignored, as this looks like a request from an older agls; -a asks every machine")
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: config ignored:", cli.Dash(err.Error()))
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
		return flags.NFlag() == 1 && cli.FlagGiven(flags, "json")
	case OldTracesName: // the caller checks that there's an ID
		return flags.NFlag() == 0
	}
	return false
}

func TimeoutFlag(flags *flag.FlagSet) *time.Duration {
	timeout := flags.Duration("timeout", DefaultTimeout, "longest to wait for each machine")
	flags.DurationVar(timeout, "t", *timeout, "short for --timeout")
	return timeout
}

// argumentSource is the source of a target that only the command line names.
const argumentSource = "argument"

// SelectTargets narrows to the named machines. A name no source knows is used
// as an SSH destination, so any host can be asked directly.
func SelectTargets(targets []Target, names []string) []Target {
	if len(names) == 0 {
		return targets
	}
	var out []Target
	for _, name := range names {
		i := slices.IndexFunc(targets, func(t Target) bool { return t.Name == name })
		if i >= 0 {
			out = append(out, targets[i])
		} else {
			out = append(out, Target{Name: name, Source: argumentSource, Dest: name})
		}
	}
	return dedupe(out)
}

// NamedTarget finds the machine that --host names, with what to warn about. If a
// source couldn't be read, a name taken as an SSH destination may be one that it
// has for another machine, so that's a warning. Other machines' problems aren't.
func NamedTarget(host string) (Target, []string) {
	targets, failed, _, configErr := remoteTargets()
	t := SelectTargets(targets, []string{host})[0]
	return t, namedTargetWarnings(t, failed, configErr)
}

func namedTargetWarnings(t Target, failed []HostStatus, configErr error) []string {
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

// remoteTargets finds the other machines. A broken config is an error and yields
// none: guessing at defaults could contact machines it had turned off.
func remoteTargets() ([]Target, []HostStatus, []string, error) {
	dir, err := config.ConfigDir()
	if err != nil {
		return nil, nil, nil, err
	}
	c, err := config.LoadConfig(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	targets, failed, warnings := discover(c)
	for _, name := range c.Removed {
		warnings = append(warnings, name+" in config.toml no longer does anything; remove it")
	}
	return targets, failed, warnings, nil
}

// OldTracesName is what `agls trace` was called. Other machines' agls still use
// it to ask for a transcript.
const OldTracesName = "agls traces"
