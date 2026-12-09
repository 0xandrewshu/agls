package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// remoteTraceCommand prints one transcript on another machine. The ID goes into
// a shell command there, so only a plain name is accepted.
func remoteTraceCommand(id string) (string, error) {
	if !isPlainID(id) || strings.HasPrefix(id, "-") {
		return "", fmt.Errorf("not a session ID: %q", id)
	}
	return `sh -c 'PATH="$HOME/.local/bin:$PATH"; export PATH; command -v aggz >/dev/null || exit 127; ` +
		`aggz --help 2>&1 | grep -q "aggz traces " || { echo "aggz there is too old for traces; update it" >&2; exit 1; }; ` +
		`exec aggz traces ` + id + `'`, nil
}

// copyRemoteTrace streams a transcript from another machine. Transcripts can be
// large, so there is no overall deadline: SSH gives up if the machine goes quiet.
func copyRemoteTrace(host, id string, stdout, stderr io.Writer) error {
	command, err := remoteTraceCommand(id)
	if err != nil {
		return err
	}
	const connect = 10 * time.Second
	targets, _, _, configErr := remoteTargets(newSSHRunner(2 * connect))
	if configErr != nil {
		_, _ = fmt.Fprintln(stderr, "aggz: warning: config ignored:", dash(configErr.Error()))
	}
	t := selectTargets(targets, []string{host})[0]
	if !safeDest(t.Dest) {
		return errors.New("bad SSH destination")
	}
	args := append([]string{"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}, sshArgs(t, command, connect)...)
	cmd := exec.Command("ssh", args...) //nolint:gosec // G204: no local shell; destination and ID checked above
	problem := &cappedBuffer{max: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, problem
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 127 {
			return fmt.Errorf("%s: aggz isn't installed there", dash(host))
		}
		if line := lastLine(problem.String()); line != "" {
			return fmt.Errorf("%s: %s", dash(host), dash(strings.TrimPrefix(line, "aggz: ")))
		}
		return fmt.Errorf("%s: %w", dash(host), err)
	}
	return nil
}
