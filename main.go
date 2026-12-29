// Command agls lists the Claude Code and Codex agents running on this machine
// and on others it reaches over SSH. It runs on macOS or Linux. Listing and
// tracing only read: ps, lsof, git, ssh to the other machines and the agents'
// own state directories. Only `update` writes, by replacing the agls binary,
// `init` and `config`, which create or change the config file, and `summary`, which keeps its summaries
// in agls's own cache folder, as `tui` does. Only `summary` and `tui` send
// conversations anywhere, through `claude`, if enable_ai is on.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"agls/internal/tui"

	"agls/internal/summary"

	"agls/internal/trace"

	"agls/internal/update"

	"agls/internal/config"

	"agls/internal/cli"
)

// version is set by the release build (utils/release/internal/release-build.sh).
var version = "dev"

var commands = map[string]func([]string, io.Writer, io.Writer) error{
	"agents": listAgents, "sessions": trace.ListSessions, "trace": trace.Run, "live": trace.Live, "summary": summary.Run, "tui": tui.Run, "init": initConfig, "config": configure, "doctor": doctor,
	"version": update.VersionCommand, "update": update.Run,
	"help": help, "jq": trace.JQRecipes,
	"traces": trace.RunOld,
}

// chooseCommand splits the arguments into a command's name and its own arguments.
// Without any, the name is default_command in the config, or "" if it isn't set.
func chooseCommand(args []string, stderr io.Writer) (string, []string) {
	if len(args) > 0 {
		return args[0], args[1:]
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return "", nil // no home folder, so no config either
	}
	c, err := config.LoadConfig(dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: config ignored:", cli.Dash(err.Error()))
	}
	return c.General.DefaultCommand, nil
}

func main() {
	update.Version = version
	name, args := chooseCommand(os.Args[1:], os.Stderr)
	command, ok := commands[name]
	switch {
	case ok:
	case name == "--help" || name == "-help" || name == "-h":
		fmt.Fprintln(os.Stderr, usage)
		return
	default:
		// No command, nor a default one. The error goes last, where an older agls
		// asking over SSH picks it up. Not exit 127: it reads that as "not
		// installed".
		fmt.Fprintln(os.Stderr, usage)
		if name == "" {
			fmt.Fprintln(os.Stderr, "\nagls: no command given")
		} else {
			fmt.Fprintf(os.Stderr, "\nagls: command not found: %s\n", cli.Dash(name))
		}
		os.Exit(2)
	}
	switch err := command(args, os.Stdout, os.Stderr); {
	case errors.Is(err, flag.ErrHelp):
	case err != nil:
		fmt.Fprintln(os.Stderr, "agls:", err)
		os.Exit(1)
	}
}
