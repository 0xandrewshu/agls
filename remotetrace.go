package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// remoteTraceCommand prints one transcript on another machine. The ID goes into
// a shell command there, so only a plain name is accepted.
func remoteTraceCommand(id string) (string, error) {
	if !isPlainID(id) || strings.HasPrefix(id, "-") {
		return "", fmt.Errorf("not a session ID: %q", id)
	}
	return `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; command -v agls >/dev/null || exit 127; ` +
		`agls --help 2>&1 | grep -q "agls traces " || { echo "agls there is too old for traces; update it" >&2; exit 1; }; ` +
		`exec agls traces ` + id + `'`, nil
}

// findHost returns the name of the other machine that has a session's transcript.
func findHost(id string, ssh sshRunner, stderr io.Writer) (string, error) {
	_, sessions, _ := gather(true, ssh, stderr, source[SavedSession]{
		command: sessionsCommand,
		local:   func() ([]SavedSession, []string, error) { return nil, nil, nil }, // already searched
		setHost: func(s *SavedSession, host string) { s.Host = host },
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
	return "", fmt.Errorf("several machines have session %s; pick one with --host: %s", id, dash(strings.Join(hosts, ", ")))
}

// copyRemoteTrace streams a transcript from the machine with the given name.
func copyRemoteTrace(host, id string, stdout, stderr io.Writer) error {
	if _, err := remoteTraceCommand(id); err != nil {
		return err // before looking for the machine
	}
	targets, _, _, configErr := remoteTargets()
	if configErr != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: config ignored:", dash(configErr.Error()))
	}
	return fetchTrace(selectTargets(targets, []string{host})[0], id, stdout)
}

// fetchTrace streams a transcript from another machine. Transcripts can be
// large, so there is no overall deadline: SSH gives up if the machine goes quiet.
func fetchTrace(t target, id string, stdout io.Writer) error {
	command, err := remoteTraceCommand(id)
	if err != nil {
		return err
	}
	if !safeDest(t.Dest) {
		return errors.New("bad SSH destination")
	}
	// Last, as ssh takes the first value it's given: a kept connection has its own.
	t.Opts = append(slices.Clone(t.Opts), "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3")
	cmd := exec.Command("ssh", sshArgs(t, command, connectTimeout)...) //nolint:gosec // G204: no local shell; destination and ID checked above
	problem := &cappedBuffer{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, problem
	cmd.WaitDelay = time.Second
	// Not ignoreWaitDelay: a transcript that was cut off must not look complete.
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 127 {
			return fmt.Errorf("%s: agls isn't installed there", dash(t.Name))
		}
		if line := lastLine(problem.String()); line != "" {
			return fmt.Errorf("%s: %s", dash(t.Name), dash(strings.TrimPrefix(line, "agls: ")))
		}
		return fmt.Errorf("%s: %w", dash(t.Name), err)
	}
	return nil
}
