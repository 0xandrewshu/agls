package trace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"agls/internal/remote"

	"agls/internal/agent"

	"agls/internal/cli"
)

// RemoteTraceCommand prints one transcript on another machine. The ID goes into
// a shell command there, so only a plain name is accepted. As with remoteCommand,
// that machine mustn't go on to ask others. An agls before "agls trace" calls it
// "agls traces", and one before --raw prints the file as it is without it.
//
// With a base filter's key, it prints that filter's records instead, which are a
// small part of the file, but the whole file still if that agls is from before -k.
func RemoteTraceCommand(id, key string) (string, error) {
	if !agent.IsPlainID(id) || strings.HasPrefix(id, "-") {
		return "", fmt.Errorf("not a session ID: %q", id)
	}
	format, old := "--raw", ""
	if key != "" {
		format = "-k " + key
		old = `*"agls traces "*--jq-output-filter-key*--all-hosts*|*"agls traces "*--all-hosts*--jq-output-filter-key*) ` +
			`exec agls traces ` + format + ` --all-hosts=false ` + id + `;; `
	}
	return `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; command -v agls >/dev/null || exit 127; ` +
		`case $(agls --help 2>&1) in *"agls trace "*) exec agls trace ` + format + ` --all-hosts=false ` + id + `;; ` + old +
		`*"agls traces "*--raw*) exec agls traces --raw --all-hosts=false ` + id + `;; ` +
		`*--all-hosts*) exec agls traces --all-hosts=false ` + id + `;; ` +
		`*"agls traces "*) exec agls traces ` + id + `;; ` +
		`*) echo "agls there is too old for trace; update it" >&2; exit 1;; esac'`, nil
}

// findHost returns the name of the other machine that has a session's transcript.
func findHost(id string, ssh remote.SSHRunner, stderr io.Writer) (string, error) {
	_, sessions, _, _ := remote.Gather(true, cli.LocalName, ssh, stderr, remote.Source[SavedSession]{
		Command: SessionsCommand,
		Local:   func() ([]SavedSession, []string, error) { return nil, nil, nil }, // already searched
		SetHost: func(s *SavedSession, host string) { s.Host = host },
	})
	return hostOf(id, sessions)
}

func hostOf(id string, sessions []SavedSession) (string, error) {
	var hosts []string
	for _, s := range sessions {
		if s.SessionID == id && !slices.Contains(hosts, s.Host) {
			hosts = append(hosts, s.Host)
		}
	}
	switch len(hosts) {
	case 0:
		return "", fmt.Errorf("no machine that answered has a trace file for session %s", id)
	case 1:
		return hosts[0], nil
	}
	return "", fmt.Errorf("several machines have session %s; pick one with --host: %s", id, cli.Dash(strings.Join(hosts, ", ")))
}

// copyRemoteTrace streams a transcript from the machine with the given name.
func copyRemoteTrace(host, id string, stdout, stderr io.Writer) error {
	if _, err := RemoteTraceCommand(id, ""); err != nil {
		return err // before looking for the machine
	}
	t, warnings := remote.NamedTarget(host)
	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "agls: warning:", cli.Dash(w))
	}
	return FetchTrace(context.Background(), t, id, "", 0, stdout)
}

// FetchTrace streams a transcript from another machine. Transcripts can be
// large, so there is no overall deadline: SSH gives up if the machine goes quiet.
// key is as for remoteTraceCommand. limit, if not 0, is a deadline after all, for a
// command that shouldn't wait for one slow machine.
func FetchTrace(parent context.Context, t remote.Target, id, key string, limit time.Duration, stdout io.Writer) error {
	command, err := RemoteTraceCommand(id, key)
	if err != nil {
		return err
	}
	if !remote.SafeDest(t.Dest) {
		return errors.New("bad SSH destination")
	}
	t.Opts = append(slices.Clone(t.Opts), "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3")
	ctx := parent
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "ssh", remote.SSHArgs(t, command, remote.ConnectTimeout)...) //nolint:gosec // G204: no local shell; destination and ID checked above
	problem := &cli.CappedBuffer{Max: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, problem
	cmd.WaitDelay = time.Second
	// Not ignoreWaitDelay: a transcript that was cut off must not look complete.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: the transcript took over %s", cli.Dash(t.Name), limit)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 127 {
			return fmt.Errorf("%s: agls isn't installed there", cli.Dash(t.Name))
		}
		if line := cli.LastLine(problem.String()); line != "" {
			return fmt.Errorf("%s: %s", cli.Dash(t.Name), cli.Dash(strings.TrimPrefix(line, "agls: ")))
		}
		return fmt.Errorf("%s: %w", cli.Dash(t.Name), err)
	}
	return nil
}
