package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"agls/internal/remote"

	"agls/internal/config"

	"agls/internal/cli"
)

const doctorHelp = `Check the config file, ~/.config/agls/config.toml, and list everything wrong with it.

An error makes agls ignore the whole file: broken TOML, an unknown or misplaced setting, or a
value agls can't use. A warning is something extra, which the rest of the file works without: a
setting that no longer does anything, a machine listed twice, or a leftover config.json.

It changes nothing and contacts no machine. It exits non-zero if there is an error.`

// doctor is `agls doctor`.
func doctor(args []string, stdout, stderr io.Writer) error {
	if err := noArgs("doctor", doctorHelp, args, stderr); err != nil {
		return err
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return err
	}
	return checkConfig(dir, stdout)
}

func checkConfig(dir string, stdout io.Writer) error {
	file := filepath.Join(dir, "config.toml")
	shown := cli.Dash(cli.ShortPath(file, cli.UserHome()))
	c, problems := config.Check(dir)
	problems = append(problems, hostProblems(c)...)
	if len(problems) == 0 {
		text := shown + ": no problems found."
		if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
			text = "There is no " + shown + ", so agls uses the defaults. \"agls init\" creates it."
		}
		_, err := fmt.Fprintln(stdout, text)
		return err
	}

	_, _ = fmt.Fprintln(stdout, shown+":")
	fatal := false
	for _, p := range problems {
		kind := "warning"
		if p.Fatal {
			kind, fatal = "error", true
		}
		if _, err := fmt.Fprintf(stdout, "  %s: %s\n", kind, cli.Dash(p.Text)); err != nil {
			return err
		}
	}
	if fatal {
		return errors.New("agls ignores the whole config file until its errors are fixed")
	}
	return nil
}

// hostProblems are the [[hosts]] that agls can't ask, or never does as another
// one has the same name or destination.
func hostProblems(c config.Config) []config.Problem {
	var problems []config.Problem
	add := func(format string, args ...any) {
		problems = append(problems, config.Problem{Text: fmt.Sprintf(format, args...)})
	}
	names, dests := map[string]bool{}, map[string]bool{}
	for i, h := range c.Hosts {
		dest := h.SSH
		if dest == "" {
			dest = h.Name
		}
		switch {
		case h.Name == "":
			add("[[hosts]] number %d has no name", i+1)
		case !remote.SafeDest(dest):
			add("[[hosts]] %q can't be asked: %q isn't an SSH destination", h.Name, dest)
		case names[h.Name]:
			add("[[hosts]] %q is listed more than once; only the first is asked", h.Name)
		case dests[dest]:
			add("[[hosts]] %q has the same SSH destination as an earlier one, %q; only the first is asked", h.Name, dest)
		}
		names[h.Name], dests[dest] = true, true
	}
	return problems
}
